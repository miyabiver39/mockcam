package rtsp

import (
	"encoding/binary"
	"fmt"
	"math/rand/v2"
	"net"
	"sort"
	"strings"
	"time"

	"github.com/bluenviron/gortsplib/v5"
	"github.com/bluenviron/gortsplib/v5/pkg/description"
	"github.com/bluenviron/gortsplib/v5/pkg/format"
	"github.com/pion/rtp"

	"mockcam/internal/logger"
)

// source is the active publisher of one stream profile.
type source struct {
	session *gortsplib.ServerSession
	desc    *description.Session
	order   uint64 // announce order of session
}

// composition describes what one media profile streams.
type composition struct {
	video    string // stream profile providing video ("" = none)
	audio    string // stream profile providing audio ("" = none)
	metadata bool
}

// track is one output media of a view. Its sequence numbers and timestamps are
// rewritten so that they stay continuous when the publisher is replaced.
type track struct {
	media   *description.Media
	srcType description.MediaType
	source  string // stream profile token; "" for the metadata track

	owner      *gortsplib.ServerSession
	started    bool
	seqOffset  uint16
	tsOffset   uint32
	lastSeq    uint16
	lastTS     uint32
	lastAt     time.Time
	clockRate  int
	pushTarget *net.UDPAddr
}

// view is the stream served at /live/<media profile token>.
type view struct {
	signature string
	stream    *gortsplib.ServerStream
	tracks    []*track
	push      *net.UDPConn // explicit multicast (StartMulticastStreaming)
}

func (v *view) close() {
	v.stream.Close()
	if v.push != nil {
		_ = v.push.Close()
		v.push = nil
	}
}

// compositions returns what every media profile should stream. Publishers that
// are not part of the configuration are exposed unchanged.
func (s *Server) compositions() map[string]composition {
	cfg := s.cfgMgr.Get()
	out := make(map[string]composition)
	for _, m := range cfg.MediaProfiles() {
		out[m.Token] = composition{
			video:    strings.TrimPrefix(m.VideoEncoder, "VEC_"),
			audio:    strings.TrimPrefix(m.AudioEncoder, "AEC_"),
			metadata: m.Metadata != "",
		}
	}
	for token := range s.sources {
		if _, ok := out[token]; !ok {
			if _, configured := cfg.StreamProfile(token); !configured {
				out[token] = composition{video: token, audio: token}
			}
		}
	}
	return out
}

func metadataFormat() *format.Generic {
	f := &format.Generic{PayloadTyp: metadataPayloadType, RTPMa: "vnd.onvif.metadata/90000"}
	_ = f.Init()
	return f
}

func signatureOf(token string, medi *description.Media) string {
	var b strings.Builder
	b.WriteString(token + "/" + string(medi.Type))
	for _, f := range medi.Formats {
		fmtp := f.FMTP()
		keys := make([]string, 0, len(fmtp))
		for k := range fmtp {
			keys = append(keys, k)
		}
		sort.Strings(keys)
		fmt.Fprintf(&b, ";%d %s", f.PayloadType(), f.RTPMap())
		for _, k := range keys {
			b.WriteString(";" + k + "=" + fmtp[k])
		}
	}
	return b.String()
}

// rebuildLocked brings the views in line with the configuration and the active
// publishers. Views whose content is unchanged keep their readers.
func (s *Server) rebuildLocked() {
	wanted := s.compositions()

	for token, v := range s.streams {
		if _, ok := wanted[token]; !ok {
			v.close()
			delete(s.streams, token)
		}
	}

	for token, c := range wanted {
		var tracks []*track
		var sigs []string
		add := func(srcToken string, mediaType description.MediaType) {
			src := s.sources[srcToken]
			if src == nil {
				return
			}
			for _, medi := range src.desc.Medias {
				if medi.Type != mediaType {
					continue
				}
				out := &description.Media{Type: medi.Type, Formats: medi.Formats}
				tracks = append(tracks, &track{media: out, srcType: medi.Type, source: srcToken, clockRate: medi.Formats[0].ClockRate()})
				sigs = append(sigs, signatureOf(srcToken, medi))
				return
			}
		}
		if c.video != "" {
			add(c.video, description.MediaTypeVideo)
		}
		if c.audio != "" {
			add(c.audio, description.MediaTypeAudio)
		}
		// A profile whose video has not been published yet is not ready.
		ready := c.video == "" || s.sources[c.video] != nil
		if c.metadata && ready {
			f := metadataFormat()
			medi := &description.Media{Type: description.MediaTypeApplication, Formats: []format.Format{f}}
			tracks = append(tracks, &track{media: medi, clockRate: 90000, seqOffset: uint16(rand.Uint32())})
			sigs = append(sigs, "metadata")
		}

		signature := strings.Join(sigs, "|")
		old := s.streams[token]
		if ready && old != nil && old.signature == signature {
			continue
		}
		if old != nil {
			old.close()
			delete(s.streams, token)
		}
		if !ready || len(tracks) == 0 || s.rtspServer == nil {
			continue
		}

		desc := &description.Session{}
		for _, t := range tracks {
			desc.Medias = append(desc.Medias, t.media)
		}
		stream := &gortsplib.ServerStream{Server: s.rtspServer, Desc: desc}
		if err := stream.Initialize(); err != nil {
			logger.Errorf("rtsp", "Failed to initialize stream for token='%s': %v", token, err)
			continue
		}
		v := &view{signature: signature, stream: stream, tracks: tracks}
		if target, ok := s.pushTargets[token]; ok {
			s.openPush(v, target)
		}
		s.streams[token] = v
	}
}

// Refresh re-reads the profile composition after a configuration change.
func (s *Server) Refresh() {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.rebuildLocked()
}

// rewrite returns pkt with the sequence numbers and timestamps of the track, so
// that readers see one continuous RTP stream when the publisher is replaced.
func (t *track) rewrite(session *gortsplib.ServerSession, pkt *rtp.Packet, now time.Time) rtp.Packet {
	if t.owner != session {
		if t.started {
			// Continue where the previous publisher stopped.
			elapsed := uint32(now.Sub(t.lastAt).Seconds() * float64(t.clockRate))
			t.seqOffset = t.lastSeq + 1 - pkt.SequenceNumber
			t.tsOffset = t.lastTS + max(elapsed, 1) - pkt.Timestamp
		}
		t.owner = session
	}
	out := *pkt
	out.SequenceNumber += t.seqOffset
	out.Timestamp += t.tsOffset
	t.started, t.lastSeq, t.lastTS, t.lastAt = true, out.SequenceNumber, out.Timestamp, now
	return out
}

// forward writes one publisher packet to every view that carries it. It runs
// with the read lock held; each track has exactly one writing goroutine.
func (s *Server) forward(token string, session *gortsplib.ServerSession, mediaType description.MediaType, pkt *rtp.Packet) {
	for _, v := range s.streams {
		for i, t := range v.tracks {
			if t.source != token || t.srcType != mediaType {
				continue
			}
			s.write(v, i, t, session, pkt)
		}
	}
}

func (s *Server) write(v *view, index int, t *track, session *gortsplib.ServerSession, pkt *rtp.Packet) {
	out := t.rewrite(session, pkt, s.now())

	if v.push != nil && t.pushTarget != nil {
		if raw, err := out.Marshal(); err == nil {
			_, _ = v.push.WriteToUDP(raw, t.pushTarget)
		}
	}
	_ = v.stream.WritePacketRTP(v.stream.Desc.Medias[index], &out)
}

const (
	metadataPayloadType = 107
	metadataMTU         = 1400
)

// WriteMetadata sends one tt:MetadataStream document to every profile that
// includes a metadata configuration. Documents larger than one packet are
// fragmented; the marker bit flags the last fragment.
func (s *Server) WriteMetadata(doc []byte) {
	s.metaMu.Lock()
	defer s.metaMu.Unlock()
	s.mu.RLock()
	defer s.mu.RUnlock()

	ts := uint32(uint64(s.now().Sub(s.epoch).Seconds() * 90000))
	for _, v := range s.streams {
		for i, t := range v.tracks {
			if t.source != "" {
				continue
			}
			for off := 0; off < len(doc); off += metadataMTU {
				end := min(off+metadataMTU, len(doc))
				t.seqOffset++
				pkt := &rtp.Packet{
					Header: rtp.Header{
						Version:        2,
						PayloadType:    metadataPayloadType,
						SequenceNumber: t.seqOffset,
						Timestamp:      ts,
						SSRC:           binary.BigEndian.Uint32([]byte("meta")),
						Marker:         end == len(doc),
					},
					Payload: doc[off:end],
				}
				if v.push != nil && t.pushTarget != nil {
					if raw, err := pkt.Marshal(); err == nil {
						_, _ = v.push.WriteToUDP(raw, t.pushTarget)
					}
				}
				_ = v.stream.WritePacketRTP(v.stream.Desc.Medias[i], pkt)
			}
		}
	}
}

// openPush connects a view to an explicit multicast destination. Media i is
// sent to port+2*i.
func (s *Server) openPush(v *view, target *net.UDPAddr) {
	conn, err := net.ListenUDP("udp4", nil)
	if err != nil {
		logger.Errorf("rtsp", "Cannot open multicast socket: %v", err)
		return
	}
	v.push = conn
	for i, t := range v.tracks {
		t.pushTarget = &net.UDPAddr{IP: target.IP, Port: target.Port + 2*i}
	}
}

// SetMulticast starts (ip != "") or stops multicast streaming of a media
// profile independently of any RTSP session.
func (s *Server) SetMulticast(token, ip string, port int) error {
	var target *net.UDPAddr
	if ip != "" {
		parsed := net.ParseIP(ip)
		if parsed == nil || !parsed.IsMulticast() || port < 1 || port > 65528 {
			return fmt.Errorf("invalid multicast destination %s:%d", ip, port)
		}
		target = &net.UDPAddr{IP: parsed, Port: port}
	}

	s.mu.Lock()
	defer s.mu.Unlock()
	v := s.streams[token]
	if v != nil && v.push != nil {
		_ = v.push.Close()
		v.push = nil
	}
	if target == nil {
		delete(s.pushTargets, token)
		return nil
	}
	s.pushTargets[token] = target
	if v != nil {
		s.openPush(v, target)
	}
	return nil
}
