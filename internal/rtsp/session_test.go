package rtsp

// These tests run real RTSP publish and play sessions over in-memory
// connections; no port is opened.

import (
	"context"
	"net"
	"path/filepath"
	"slices"
	"testing"
	"time"

	"github.com/bluenviron/gortsplib/v5"
	"github.com/bluenviron/gortsplib/v5/pkg/base"
	"github.com/bluenviron/gortsplib/v5/pkg/description"
	"github.com/bluenviron/gortsplib/v5/pkg/format"
	"github.com/pion/rtp"

	"mockcam/internal/auth"
	"mockcam/internal/config"
)

// loopbackConn makes a pipe look like a loopback TCP connection, which the
// publisher exemption and gortsplib both expect.
type loopbackConn struct{ net.Conn }

var loopback = &net.TCPAddr{IP: net.IPv4(127, 0, 0, 1), Port: 40000}

func (loopbackConn) LocalAddr() net.Addr  { return loopback }
func (loopbackConn) RemoteAddr() net.Addr { return loopback }

type pipeListener struct {
	conns chan net.Conn
	done  chan struct{}
}

func (l *pipeListener) Accept() (net.Conn, error) {
	select {
	case c := <-l.conns:
		return c, nil
	case <-l.done:
		return nil, net.ErrClosed
	}
}

func (l *pipeListener) Close() error {
	close(l.done)
	return nil
}

func (l *pipeListener) Addr() net.Addr { return loopback }

func (l *pipeListener) dial(context.Context, string, string) (net.Conn, error) {
	client, server := net.Pipe()
	l.conns <- loopbackConn{server}
	return loopbackConn{client}, nil
}

func startInMemory(t *testing.T) (*Server, *pipeListener, *config.Manager) {
	t.Helper()
	cfg, err := config.NewManager(filepath.Join(t.TempDir(), "settings.json"))
	if err != nil {
		t.Fatal(err)
	}
	s := NewServer(cfg, auth.NewAuthenticator(cfg))
	l := &pipeListener{conns: make(chan net.Conn, 8), done: make(chan struct{})}
	s.rtspServer = &gortsplib.Server{
		Handler:        s,
		RTSPAddress:    "127.0.0.1:8554",
		WriteQueueSize: 512,
		Listen:         func(string, string) (net.Listener, error) { return l, nil },
	}
	if err := s.rtspServer.Start(); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(s.Close)
	return s, l, cfg
}

func publish(t *testing.T, l *pipeListener, token string) (*gortsplib.Client, *description.Session) {
	t.Helper()
	video := &format.H264{PayloadTyp: 96, PacketizationMode: 1,
		SPS: []byte{0x67, 0x42, 0xc0, 0x28, 0xd9, 0x00, 0x78, 0x02, 0x27, 0xe5, 0x84, 0x00, 0x00, 0x03, 0x00, 0x04, 0x00, 0x00, 0x03, 0x00, 0xf0, 0x3c, 0x60, 0xc9, 0x20},
		PPS: []byte{0x08, 0x06, 0x07, 0x08}}
	desc := &description.Session{Medias: []*description.Media{
		{Type: description.MediaTypeVideo, Formats: []format.Format{video}},
		{Type: description.MediaTypeAudio, Formats: []format.Format{&format.G711{PayloadTyp: 8, SampleRate: 8000, ChannelCount: 1}}},
	}}
	protocol := gortsplib.ProtocolTCP
	c := &gortsplib.Client{DialContext: l.dial, Protocol: &protocol}
	if err := c.StartRecording("rtsp://127.0.0.1:8554/live/"+token, desc); err != nil {
		t.Fatalf("publish: %v", err)
	}
	t.Cleanup(c.Close)
	return c, desc
}

// play reads every track of a profile and returns the received packets by
// media type.
func play(t *testing.T, l *pipeListener, token string) map[description.MediaType]chan *rtp.Packet {
	t.Helper()
	protocol := gortsplib.ProtocolTCP
	c := &gortsplib.Client{DialContext: l.dial, Protocol: &protocol, Scheme: "rtsp", Host: "127.0.0.1:8554"}
	if err := c.Start(); err != nil {
		t.Fatalf("start reader: %v", err)
	}
	t.Cleanup(c.Close)
	u, err := base.ParseURL("rtsp://admin:admin1234@127.0.0.1:8554/live/" + token)
	if err != nil {
		t.Fatal(err)
	}
	desc, _, err := c.Describe(u)
	if err != nil {
		t.Fatalf("describe: %v", err)
	}
	if err := c.SetupAll(desc.BaseURL, desc.Medias); err != nil {
		t.Fatalf("setup: %v", err)
	}
	out := map[description.MediaType]chan *rtp.Packet{}
	for _, m := range desc.Medias {
		out[m.Type] = make(chan *rtp.Packet, 64)
	}
	c.OnPacketRTPAny(func(m *description.Media, _ format.Format, pkt *rtp.Packet) {
		select {
		case out[m.Type] <- pkt.Clone():
		default:
		}
	})
	if _, err := c.Play(nil); err != nil {
		t.Fatalf("play: %v", err)
	}
	return out
}

func send(t *testing.T, c *gortsplib.Client, media *description.Media, seq uint16, ts uint32) {
	t.Helper()
	pkt := &rtp.Packet{
		Header:  rtp.Header{Version: 2, PayloadType: media.Formats[0].PayloadType(), SequenceNumber: seq, Timestamp: ts, Marker: true},
		Payload: []byte{0x65, 1, 2, 3},
	}
	if err := c.WritePacketRTP(media, pkt); err != nil {
		t.Fatalf("send: %v", err)
	}
}

func receive(t *testing.T, ch chan *rtp.Packet) *rtp.Packet {
	t.Helper()
	select {
	case pkt := <-ch:
		return pkt
	case <-time.After(5 * time.Second):
		t.Fatal("no packet received")
		return nil
	}
}

func TestPublishPlayAndPublisherHandover(t *testing.T) {
	s, l, _ := startInMemory(t)
	first, desc := publish(t, l, "Profile_1")
	got := play(t, l, "Profile_1")
	video := got[description.MediaTypeVideo]

	send(t, first, desc.Medias[0], 100, 9000)
	before := receive(t, video)
	send(t, first, desc.Medias[1], 1, 160)
	receive(t, got[description.MediaTypeAudio])

	// A second publisher takes over with its first video packet; the reader
	// keeps its session and sees consecutive sequence numbers.
	second, desc2 := publish(t, l, "Profile_1")
	send(t, second, desc2.Medias[0], 5000, 1)
	after := receive(t, video)
	if after.SequenceNumber != before.SequenceNumber+1 || after.Timestamp <= before.Timestamp {
		t.Fatalf("handover: %d/%d -> %d/%d", before.SequenceNumber, before.Timestamp, after.SequenceNumber, after.Timestamp)
	}

	if len(s.GetClients()) != 1 || s.GetClientCount() == 0 {
		t.Errorf("clients = %+v", s.GetClients())
	}
	if s.GetStats().PacketsSent == 0 {
		t.Error("no throughput recorded")
	}
	if !slices.Contains(s.StreamTokens(), "Profile_1") {
		t.Errorf("tokens = %v", s.StreamTokens())
	}
	s.CloseStream("Profile_1")
	if _, ok := s.lookup("/live/Profile_1"); ok {
		t.Error("stream still served after CloseStream")
	}
}

func TestMediaProfileViewsAndMetadata(t *testing.T) {
	s, l, cfg := startInMemory(t)
	publisher, desc := publish(t, l, "Profile_1")

	// A client profile that reuses the video of Profile_1 and adds metadata.
	err := cfg.SetMediaProfile(config.MediaProfile{Token: "meta", Name: "meta", VideoEncoder: "VEC_Profile_1", Metadata: config.MetadataConfigToken})
	if err != nil {
		t.Fatal(err)
	}
	s.Refresh()

	got := play(t, l, "meta")
	if _, audio := got[description.MediaTypeAudio]; audio || got[description.MediaTypeApplication] == nil {
		t.Fatalf("tracks = %v", got)
	}
	send(t, publisher, desc.Medias[0], 1, 1)
	receive(t, got[description.MediaTypeVideo])

	// Documents larger than one packet are fragmented; the marker ends them.
	doc := make([]byte, metadataMTU+10)
	s.WriteMetadata(doc)
	head, tail := receive(t, got[description.MediaTypeApplication]), receive(t, got[description.MediaTypeApplication])
	if head.Marker || !tail.Marker || len(head.Payload)+len(tail.Payload) != len(doc) || tail.SequenceNumber != head.SequenceNumber+1 {
		t.Fatalf("fragments: %v %d, %v %d", head.Marker, len(head.Payload), tail.Marker, len(tail.Payload))
	}

	// A publisher that goes away takes its views with it.
	publisher.Close()
	deadline := time.Now().Add(5 * time.Second)
	for {
		if _, ok := s.lookup("live/meta"); !ok {
			break
		}
		if time.Now().After(deadline) {
			t.Fatal("views survived their publisher")
		}
		time.Sleep(10 * time.Millisecond)
	}
}

func TestUnknownPathAndSetMulticast(t *testing.T) {
	s, l, _ := startInMemory(t)
	protocol := gortsplib.ProtocolTCP
	c := &gortsplib.Client{DialContext: l.dial, Protocol: &protocol, Scheme: "rtsp", Host: "127.0.0.1:8554"}
	if err := c.Start(); err != nil {
		t.Fatal(err)
	}
	defer c.Close()
	u, _ := base.ParseURL("rtsp://admin:admin1234@127.0.0.1:8554/live/nothing")
	if _, _, err := c.Describe(u); err == nil {
		t.Error("an unknown path was described")
	}

	for _, bad := range []struct {
		ip   string
		port int
	}{{"not-an-ip", 5000}, {"10.0.0.1", 5000}, {"239.0.0.1", 0}, {"239.0.0.1", 65535}} {
		if err := s.SetMulticast("Profile_1", bad.ip, bad.port); err == nil {
			t.Errorf("SetMulticast(%q, %d) succeeded", bad.ip, bad.port)
		}
	}
	// Without a running stream the destination is only remembered.
	if err := s.SetMulticast("Profile_1", "239.0.0.1", 5000); err != nil || s.pushTargets["Profile_1"] == nil {
		t.Fatalf("target not stored: %v", err)
	}
	if err := s.SetMulticast("Profile_1", "", 0); err != nil || len(s.pushTargets) != 0 {
		t.Fatalf("target not removed: %v", err)
	}
}

// An encoder that was started before the current publisher must never take the
// stream back: its late packets would disconnect the successor.
func TestOlderPublisherCannotReclaimTheStream(t *testing.T) {
	_, l, _ := startInMemory(t)
	first, desc := publish(t, l, "Profile_1")
	video := play(t, l, "Profile_1")[description.MediaTypeVideo]
	send(t, first, desc.Medias[0], 1, 3000)
	receive(t, video)

	older, olderDesc := publish(t, l, "Profile_1")
	newer, newerDesc := publish(t, l, "Profile_1")
	send(t, newer, newerDesc.Medias[0], 500, 1)
	before := receive(t, video)

	send(t, older, olderDesc.Medias[0], 900, 1)
	select {
	case pkt := <-video:
		t.Fatalf("packet of a superseded publisher was forwarded: %d", pkt.SequenceNumber)
	case <-time.After(300 * time.Millisecond):
	}
	send(t, newer, newerDesc.Medias[0], 501, 3001)
	if after := receive(t, video); after.SequenceNumber != before.SequenceNumber+1 {
		t.Fatalf("stream moved: %d -> %d", before.SequenceNumber, after.SequenceNumber)
	}
}
