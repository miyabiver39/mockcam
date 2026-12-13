// Package rtsp implements the RTSP server that receives streams published by
// the internal FFmpeg workers and fans them out to any number of readers.
package rtsp

import (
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

func transportName(session *gortsplib.ServerSession) string {
	if session != nil {
		if t := session.Transport(); t != nil {
			switch t.Protocol {
			case gortsplib.ProtocolUDP:
				return "UDP/RTP"
			case gortsplib.ProtocolUDPMulticast:
				return "UDP multicast"
			}
		}
	}
	return "TCP/RTP"
}

// publisher is an announced publish session.
type publisher struct {
	token string
	order uint64 // later announcements have a higher number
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
	publishers  map[*gortsplib.ServerSession]publisher
	announced   uint64 // publish sessions announced so far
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
		publishers:  make(map[*gortsplib.ServerSession]publisher),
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

	// Sender reports are generated per reader so that players can keep audio
	// and video in sync.
	s.rtspServer = &gortsplib.Server{
		Handler:        s,
		RTSPAddress:    s.rtspAddress,
		WriteQueueSize: s.writeQueue,
	}

	log.Printf("[rtsp] Starting RTSP server on %s...", s.rtspAddress)

	// Besides RTP over TCP and RTSP-over-HTTP tunnelling (same TCP port), offer
	// RTP over UDP unicast and multicast unless it is disabled.
	if rtpPort := config.RTPPort(cfg.Server); rtpPort > 0 {
		s.rtspServer.UDPRTPAddress = fmt.Sprintf(":%d", rtpPort)
		s.rtspServer.UDPRTCPAddress = fmt.Sprintf(":%d", rtpPort+1)
		s.rtspServer.MulticastIPRange = "239.0.64.0/24"
		s.rtspServer.MulticastRTPPort = rtpPort + 2
		s.rtspServer.MulticastRTCPPort = rtpPort + 3
		err := s.rtspServer.Start()
		if err == nil {
			log.Printf("[rtsp] UDP transport on ports %d-%d", rtpPort, rtpPort+3)
			return nil
		}
		log.Printf("[rtsp] UDP transport unavailable (%v); serving TCP only", err)
		s.rtspServer = &gortsplib.Server{Handler: s, RTSPAddress: s.rtspAddress, WriteQueueSize: s.writeQueue}
	}
	return s.rtspServer.Start()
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

	if pub, ok := s.publishers[ctx.Session]; ok {
		token := pub.token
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
	order := s.publishers[session].order
	if src := s.sources[token]; src != nil {
		// A replaced encoder may still have packets in flight; letting it
		// take the stream back would disconnect its successor.
		if src.session == session || src.order > order {
			return nil
		}
		old = src.session
	}
	s.sources[token] = &source{session: session, desc: desc, order: order}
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
		// A first request without credentials is the normal start of the
		// challenge; only rejected credentials are worth a warning.
		if len(ctx.Request.Header["Authorization"]) > 0 {
			logger.Warnf("rtsp", "Rejected credentials on DESCRIBE from %s for path '%s'", remoteAddr, ctx.Path)
		}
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
	s.announced++
	s.publishers[ctx.Session] = publisher{token: token, order: s.announced}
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
		transport: transportName(ctx.Session),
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
	pub, ok := s.publishers[ctx.Session]
	s.mu.RUnlock()
	token := pub.token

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
		superseded := src != nil && src.order > pub.order
		s.mu.RUnlock()
		if superseded {
			return
		}
		// A waiting publisher takes over at its first video packet, which a
		// freshly started encoder always sends as a key frame.
		if medi.Type == description.MediaTypeVideo {
			if old := s.promote(token, session, desc); old != nil {
				old.Close()
			}
			s.mu.RLock()
			// A newer publisher may have taken over in the meantime.
			if src := s.sources[token]; src != nil && src.session == session {
				s.forward(token, session, medi.Type, pkt)
			}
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
			Transport: rec.transport,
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
