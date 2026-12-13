// Package rtsp implements the RTSP server that receives streams published by
// the internal FFmpeg workers and fans them out to any number of readers.
package rtsp

import (
	"cmp"
	"fmt"
	"log"
	"net"
	"strings"
	"sync"
	"time"

	"github.com/bluenviron/gortsplib/v5"
	"github.com/bluenviron/gortsplib/v5/pkg/base"
	"github.com/bluenviron/gortsplib/v5/pkg/description"
	"github.com/bluenviron/gortsplib/v5/pkg/format"
	"github.com/pion/rtp"

	"mockcam/internal/config"
	"mockcam/internal/logger"
)

// pathPrefix is the URL prefix under which every profile stream is exposed.
const pathPrefix = "live/"

type clientSessionRecord struct {
	id        string
	remoteIP  string
	path      string
	startTime time.Time
	transport string
}

// Server handles RTSP streaming and fanout.
type Server struct {
	cfgMgr     *config.Manager
	auth       CredentialValidator
	rtspServer *gortsplib.Server
	meter      *throughputMeter
	now        func() time.Time

	metaMu      sync.Mutex // serialises metadata writers
	mu          sync.RWMutex
	streams     map[string]*view   // served streams, by media profile token
	sources     map[string]*source // active publishers, by stream profile token
	pushTargets map[string]*net.UDPAddr
	epoch       time.Time
	publishers  map[*gortsplib.ServerSession]string
	readers     map[*gortsplib.ServerSession]*clientSessionRecord
	connCount   int64
	readerSeq   int64
	writeQueue  int
	rtspAddress string
}

// NewServer creates a new RTSP server.
func NewServer(cfgMgr *config.Manager, authenticator CredentialValidator) *Server {
	now := time.Now
	return &Server{
		cfgMgr:      cfgMgr,
		auth:        authenticator,
		meter:       newThroughputMeter(now()),
		now:         now,
		streams:     make(map[string]*view),
		sources:     make(map[string]*source),
		pushTargets: make(map[string]*net.UDPAddr),
		epoch:       now(),
		publishers:  make(map[*gortsplib.ServerSession]string),
		readers:     make(map[*gortsplib.ServerSession]*clientSessionRecord),
		writeQueue:  8192,
	}
}

// Start launches the RTSP server on the configured port.
func (s *Server) Start() error {
	cfg := s.cfgMgr.Get()
	port := cfg.Server.RTSPPort
	if port <= 0 {
		port = 8554
	}
	s.rtspAddress = fmt.Sprintf(":%d", port)

	rtpPort := cfg.Server.RTPPort
	if rtpPort <= 0 {
		rtpPort = 8000
	}
	// Besides RTP over TCP and RTSP-over-HTTP tunnelling (same TCP port), offer
	// RTP over UDP unicast and multicast.
	s.rtspServer = &gortsplib.Server{
		Handler:           s,
		RTSPAddress:       s.rtspAddress,
		WriteQueueSize:    s.writeQueue,
		UDPRTPAddress:     fmt.Sprintf(":%d", rtpPort),
		UDPRTCPAddress:    fmt.Sprintf(":%d", rtpPort+1),
		MulticastIPRange:  "239.0.64.0/24",
		MulticastRTPPort:  rtpPort + 2,
		MulticastRTCPPort: rtpPort + 3,
	}

	log.Printf("[rtsp] Starting RTSP server on %s (UDP %d-%d)...", s.rtspAddress, rtpPort, rtpPort+3)
	err := s.rtspServer.Start()
	if err != nil {
		log.Printf("[rtsp] Warning: UDP transport unavailable (%v); serving RTP over TCP only", err)
		s.rtspServer = &gortsplib.Server{Handler: s, RTSPAddress: s.rtspAddress, WriteQueueSize: s.writeQueue}
		err = s.rtspServer.Start()
	}
	return err
}

// Close gracefully closes the RTSP server and all streams.
func (s *Server) Close() {
	s.mu.Lock()
	for _, v := range s.streams {
		v.close()
	}
	s.streams = make(map[string]*view)
	s.sources = make(map[string]*source)
	s.mu.Unlock()

	if s.rtspServer != nil {
		s.rtspServer.Close()
	}
	log.Println("[rtsp] RTSP server closed")
}

// GetClientCount returns the number of open RTSP TCP connections.
func (s *Server) GetClientCount() int64 {
	s.mu.RLock()
	defer s.mu.RUnlock()
	return s.connCount
}

// StreamTokens returns the tokens that currently have an active publisher.
func (s *Server) StreamTokens() []string {
	s.mu.RLock()
	defer s.mu.RUnlock()
	tokens := make([]string, 0, len(s.streams))
	for t := range s.streams {
		tokens = append(tokens, t)
	}
	return tokens
}

// normalizePath maps an RTSP request path ("/live/Profile_1") to a profile token.
func normalizePath(p string) string {
	return strings.TrimPrefix(strings.TrimPrefix(p, "/"), pathPrefix)
}

// isLoopback reports whether the remote address belongs to a loopback interface.
func isLoopback(remoteAddr string) bool {
	host, _, err := net.SplitHostPort(remoteAddr)
	if err != nil {
		host = remoteAddr
	}
	ip := net.ParseIP(host)
	return ip != nil && ip.IsLoopback()
}

func remoteAddrOf(conn *gortsplib.ServerConn) string {
	if conn == nil || conn.NetConn() == nil {
		return ""
	}
	return conn.NetConn().RemoteAddr().String()
}

func remoteHostOf(addr string) string {
	if host, _, err := net.SplitHostPort(addr); err == nil {
		return host
	}
	return addr
}

func (s *Server) checkAuth(req *base.Request, isPublish bool, remoteAddr string) *base.Response {
	cfg := s.cfgMgr.Get()
	return authorizeRequest(req, isPublish, remoteAddr, cfg.Server.AuthType, cfg.Server.AuthUser, cfg.Server.AuthPass, s.auth)
}

// OnConnOpen is called when a client TCP connection is opened.
func (s *Server) OnConnOpen(ctx *gortsplib.ServerHandlerOnConnOpenCtx) {
	s.mu.Lock()
	s.connCount++
	s.mu.Unlock()
}

// OnConnClose is called when a client TCP connection is closed.
func (s *Server) OnConnClose(ctx *gortsplib.ServerHandlerOnConnCloseCtx) {
	s.mu.Lock()
	s.connCount--
	s.mu.Unlock()
}

// OnSessionOpen is called when a session is opened.
func (s *Server) OnSessionOpen(ctx *gortsplib.ServerHandlerOnSessionOpenCtx) {}

// OnSessionClose is called when a session is closed. Reader sessions are
// removed from the client list; when a publisher disappears its stream is
// closed so that readers reconnect instead of waiting on a dead stream.
func (s *Server) OnSessionClose(ctx *gortsplib.ServerHandlerOnSessionCloseCtx) {
	s.mu.Lock()
	defer s.mu.Unlock()

	if rec, ok := s.readers[ctx.Session]; ok {
		logger.Infof("rtsp", "Client disconnected: %s from %s (viewed %s for %ds)",
			rec.id, rec.remoteIP, rec.path, int64(s.now().Sub(rec.startTime).Seconds()))
		delete(s.readers, ctx.Session)
	}

	if token, ok := s.publishers[ctx.Session]; ok {
		delete(s.publishers, ctx.Session)
		// A replaced publisher going away changes nothing.
		if src := s.sources[token]; src != nil && src.session == ctx.Session {
			delete(s.sources, token)
			s.rebuildLocked()
			logger.Warnf("rtsp", "Publisher disconnected, stream closed: token='%s'", token)
		}
	}
}

// promote makes a publisher the active source of its token and returns the
// session it replaces.
func (s *Server) promote(token string, session *gortsplib.ServerSession, desc *description.Session) *gortsplib.ServerSession {
	s.mu.Lock()
	defer s.mu.Unlock()
	var old *gortsplib.ServerSession
	if src := s.sources[token]; src != nil {
		if src.session == session {
			return nil
		}
		old = src.session
	}
	s.sources[token] = &source{session: session, desc: desc}
	s.rebuildLocked()
	return old
}

// lookup returns the served stream of a path.
func (s *Server) lookup(path string) (*gortsplib.ServerStream, bool) {
	s.mu.RLock()
	defer s.mu.RUnlock()
	if v, ok := s.streams[normalizePath(path)]; ok {
		return v.stream, true
	}
	return nil, false
}

// OnDescribe is called when receiving a DESCRIBE request.
func (s *Server) OnDescribe(ctx *gortsplib.ServerHandlerOnDescribeCtx) (*base.Response, *gortsplib.ServerStream, error) {
	remoteAddr := remoteAddrOf(ctx.Conn)
	if resp := s.checkAuth(ctx.Request, false, remoteAddr); resp != nil {
		logger.Warnf("rtsp", "Unauthorized DESCRIBE from %s for path '%s'", remoteAddr, ctx.Path)
		return resp, nil, nil
	}

	stream, exists := s.lookup(ctx.Path)
	if !exists {
		return &base.Response{StatusCode: base.StatusNotFound}, nil, nil
	}
	return &base.Response{StatusCode: base.StatusOK}, stream, nil
}

// OnAnnounce is called when a publisher announces a stream. A second publisher
// for a live token waits and takes over with its first video packet.
func (s *Server) OnAnnounce(ctx *gortsplib.ServerHandlerOnAnnounceCtx) (*base.Response, error) {
	if resp := s.checkAuth(ctx.Request, true, remoteAddrOf(ctx.Conn)); resp != nil {
		return resp, nil
	}

	token := normalizePath(ctx.Path)
	s.mu.Lock()
	s.publishers[ctx.Session] = token
	_, live := s.sources[token]
	s.mu.Unlock()

	if !live {
		s.promote(token, ctx.Session, ctx.Description)
	}

	logger.Infof("rtsp", "Stream announced: token='%s'", token)
	return &base.Response{StatusCode: base.StatusOK}, nil
}

// OnSetup is called when a client sets up a track.
func (s *Server) OnSetup(ctx *gortsplib.ServerHandlerOnSetupCtx) (*base.Response, *gortsplib.ServerStream, error) {
	// Publishers SETUP their own tracks; no stream is attached on that side.
	if ctx.Session.State() == gortsplib.ServerSessionStatePreRecord {
		return &base.Response{StatusCode: base.StatusOK}, nil, nil
	}
	if resp := s.checkAuth(ctx.Request, false, remoteAddrOf(ctx.Conn)); resp != nil {
		return resp, nil, nil
	}

	stream, exists := s.lookup(ctx.Path)
	if !exists {
		return &base.Response{StatusCode: base.StatusNotFound}, nil, nil
	}
	return &base.Response{StatusCode: base.StatusOK}, stream, nil
}

// OnPlay is called when a reader starts playing.
func (s *Server) OnPlay(ctx *gortsplib.ServerHandlerOnPlayCtx) (*base.Response, error) {
	token := normalizePath(ctx.Path)
	remoteIP := remoteHostOf(remoteAddrOf(ctx.Conn))

	s.mu.Lock()
	s.readerSeq++
	rec := &clientSessionRecord{
		id:        fmt.Sprintf("sess-%d", s.readerSeq),
		remoteIP:  remoteIP,
		path:      token,
		startTime: s.now(),
	}
	if ctx.Session != nil {
		if tr := ctx.Session.Transport(); tr != nil {
			rec.transport = tr.Protocol.String() + "/RTP"
		}
	}
	s.readers[ctx.Session] = rec
	active := len(s.readers)
	s.mu.Unlock()

	logger.Infof("rtsp", "Client started PLAY: stream='%s' from %s (Active readers: %d)", token, remoteIP, active)
	return &base.Response{StatusCode: base.StatusOK}, nil
}

// OnRecord is called when a publisher starts publishing.
func (s *Server) OnRecord(ctx *gortsplib.ServerHandlerOnRecordCtx) (*base.Response, error) {
	s.mu.RLock()
	token, ok := s.publishers[ctx.Session]
	s.mu.RUnlock()

	if !ok {
		return &base.Response{StatusCode: base.StatusBadRequest}, nil
	}

	session := ctx.Session
	desc := session.AnnouncedDescription()
	session.OnPacketRTPAny(func(medi *description.Media, _ format.Format, pkt *rtp.Packet) {
		s.mu.RLock()
		src := s.sources[token]
		if src != nil && src.session == session {
			s.meter.Record(len(pkt.Payload))
			s.forward(token, session, medi.Type, pkt)
			s.mu.RUnlock()
			return
		}
		s.mu.RUnlock()
		// A waiting publisher takes over at its first video packet, which a
		// freshly started encoder always sends as a key frame.
		if medi.Type == description.MediaTypeVideo {
			if old := s.promote(token, session, desc); old != nil {
				old.Close()
			}
			s.mu.RLock()
			s.forward(token, session, medi.Type, pkt)
			s.mu.RUnlock()
		}
	})

	logger.Infof("rtsp", "Publishing started for token='%s'", token)
	return &base.Response{StatusCode: base.StatusOK}, nil
}

// CloseStream closes a specific stream so that readers reconnect and receive
// a fresh SDP (used after a profile hot-reload).
func (s *Server) CloseStream(token string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	delete(s.sources, token)
	if v, ok := s.streams[token]; ok {
		v.close()
		delete(s.streams, token)
		logger.Infof("rtsp", "Stream closed: token='%s'", token)
	}
	s.rebuildLocked()
}

// GetClients returns the list of connected RTSP reader sessions.
func (s *Server) GetClients() []ClientInfo {
	s.mu.RLock()
	defer s.mu.RUnlock()

	now := s.now()
	clients := make([]ClientInfo, 0, len(s.readers))
	for _, rec := range s.readers {
		clients = append(clients, ClientInfo{
			ID:        rec.id,
			RemoteIP:  rec.remoteIP,
			Path:      rec.path,
			Transport: cmp.Or(rec.transport, "TCP/RTP"),
			Duration:  int64(now.Sub(rec.startTime).Seconds()),
		})
	}
	return clients
}

// GetStats returns current streaming metrics.
func (s *Server) GetStats() StreamStats {
	packets, bytes, kbps := s.meter.Snapshot(s.now())

	s.mu.RLock()
	readers := len(s.readers)
	s.mu.RUnlock()

	return StreamStats{
		PacketsSent:   packets,
		BytesSent:     bytes,
		BitrateKbps:   kbps,
		ActiveReaders: readers,
	}
}
