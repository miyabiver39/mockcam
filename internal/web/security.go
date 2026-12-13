package web

import (
	"crypto/rand"
	"crypto/sha256"
	"crypto/subtle"
	"encoding/hex"
	"net"
	"net/http"
	"net/url"
	"strings"
	"sync"
	"time"

	"mockcam/internal/auth"
	"mockcam/internal/config"
	"mockcam/internal/logger"
)

// The management surface (dashboard, REST API, WebSocket, MCP, snapshots) is
// protected by the same credentials as RTSP and ONVIF. Browsers sign in once
// and get a session cookie; API and MCP clients send Basic or Digest.

const (
	sessionCookie = "mockcam_session"
	sessionTTL    = 12 * time.Hour
	// uiHeader marks requests made by the dashboard, which must not receive a
	// WWW-Authenticate challenge (it would open the browser's own dialog).
	uiHeader = "X-MockCam-UI"

	maxLoginFailures = 8
	lockoutPeriod    = time.Minute
)

// publicPaths need no credentials: the sign-in page with its assets and the
// liveness probe. ONVIF services authenticate per action themselves.
var publicPaths = map[string]bool{
	"/healthz": true, "/login": true, "/api/login": true, "/api/logout": true,
	"/login.js": true, "/app.css": true, "/i18n.js": true, "/favicon.png": true, "/favicon.ico": true,
}

type session struct {
	expires     time.Time
	fingerprint [sha256.Size]byte
}

type failureRecord struct {
	count int
	until time.Time
}

// guard authenticates requests and blocks cross-origin writes.
type guard struct {
	cfgMgr *config.Manager
	auth   *auth.Authenticator
	now    func() time.Time

	mu       sync.Mutex
	sessions map[string]session
	failures map[string]*failureRecord
}

func newGuard(cfgMgr *config.Manager, authenticator *auth.Authenticator) *guard {
	return &guard{
		cfgMgr:   cfgMgr,
		auth:     authenticator,
		now:      time.Now,
		sessions: make(map[string]session),
		failures: make(map[string]*failureRecord),
	}
}

// fingerprint ties sessions to the credentials they were created with, so a
// password change signs every other browser out.
func (g *guard) fingerprint() [sha256.Size]byte {
	s := g.cfgMgr.Get().Server
	return sha256.Sum256([]byte(s.AuthType + "\x00" + s.AuthUser + "\x00" + s.AuthPass))
}

func clientIP(r *http.Request) string {
	host, _, err := net.SplitHostPort(r.RemoteAddr)
	if err != nil {
		return r.RemoteAddr
	}
	return host
}

func safeMethod(m string) bool {
	return m == http.MethodGet || m == http.MethodHead || m == http.MethodOptions
}

// sameOrigin reports whether a browser request comes from this server's own
// pages. Requests without an Origin header are not from a cross-origin script.
func sameOrigin(r *http.Request) bool {
	origin := r.Header.Get("Origin")
	if origin == "" {
		return true
	}
	u, err := url.Parse(origin)
	return err == nil && strings.EqualFold(u.Host, r.Host)
}

func (g *guard) locked(ip string) bool {
	g.mu.Lock()
	defer g.mu.Unlock()
	f := g.failures[ip]
	return f != nil && f.count >= maxLoginFailures && g.now().Before(f.until)
}

func (g *guard) recordFailure(ip string) {
	g.mu.Lock()
	defer g.mu.Unlock()
	now := g.now()
	f := g.failures[ip]
	if f == nil || now.After(f.until) {
		f = &failureRecord{}
		g.failures[ip] = f
	}
	f.count++
	f.until = now.Add(lockoutPeriod)
	if f.count == maxLoginFailures {
		logger.Warnf("web", "Too many failed sign-ins from %s; blocked for %s", ip, lockoutPeriod)
	}
}

func (g *guard) clearFailures(ip string) {
	g.mu.Lock()
	defer g.mu.Unlock()
	delete(g.failures, ip)
}

// startSession issues a new session cookie.
func (g *guard) startSession(w http.ResponseWriter, r *http.Request) error {
	buf := make([]byte, 32)
	if _, err := rand.Read(buf); err != nil {
		return err
	}
	token := hex.EncodeToString(buf)
	fp := g.fingerprint()

	g.mu.Lock()
	now := g.now()
	for k, s := range g.sessions {
		if now.After(s.expires) {
			delete(g.sessions, k)
		}
	}
	g.sessions[token] = session{expires: now.Add(sessionTTL), fingerprint: fp}
	g.mu.Unlock()

	http.SetCookie(w, &http.Cookie{
		Name: sessionCookie, Value: token, Path: "/", MaxAge: int(sessionTTL.Seconds()),
		HttpOnly: true, SameSite: http.SameSiteStrictMode, Secure: r.TLS != nil,
	})
	return nil
}

func (g *guard) hasSession(r *http.Request) bool {
	c, err := r.Cookie(sessionCookie)
	if err != nil {
		return false
	}
	fp := g.fingerprint()
	g.mu.Lock()
	defer g.mu.Unlock()
	s, ok := g.sessions[c.Value]
	return ok && g.now().Before(s.expires) && s.fingerprint == fp
}

func (g *guard) endSession(w http.ResponseWriter, r *http.Request) {
	if c, err := r.Cookie(sessionCookie); err == nil {
		g.mu.Lock()
		delete(g.sessions, c.Value)
		g.mu.Unlock()
	}
	http.SetCookie(w, &http.Cookie{Name: sessionCookie, Path: "/", MaxAge: -1, HttpOnly: true, SameSite: http.SameSiteStrictMode})
}

// permits reports whether an authenticated account may make this request.
// ONVIF Operator and User accounts are for the camera protocols; on the
// management surface they may only fetch the snapshot that GetSnapshotUri
// points at.
func (g *guard) permits(r *http.Request) bool {
	cfg := g.cfgMgr.Get()
	level, _, ok := cfg.UserLevel(auth.RequestUser(r))
	if !ok {
		return false
	}
	if level == config.LevelAdministrator {
		return true
	}
	return (r.Method == http.MethodGet || r.Method == http.MethodHead) && strings.HasPrefix(r.URL.Path, "/api/snapshot/")
}

// wrap applies the access rules to every request.
func (g *guard) wrap(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		h := w.Header()
		h.Set("X-Content-Type-Options", "nosniff")
		h.Set("X-Frame-Options", "DENY")
		h.Set("Referrer-Policy", "no-referrer")

		if (!safeMethod(r.Method) || r.URL.Path == "/ws") && !sameOrigin(r) {
			writeError(w, http.StatusForbidden, "Cross-origin request rejected")
			return
		}

		path := r.URL.Path
		switch {
		case publicPaths[path], strings.HasPrefix(path, "/onvif/"):
		case path == "/api/audio/timesignal" && net.ParseIP(clientIP(r)).IsLoopback():
			// Read by the local FFmpeg workers.
		case !auth.IsAuthEnabled(g.cfgMgr.Get().Server.AuthType):
		case g.hasSession(r):
		case r.Header.Get("Authorization") != "":
			ip := clientIP(r)
			if g.locked(ip) {
				writeError(w, http.StatusTooManyRequests, "Too many failed sign-ins; try again in a minute")
				return
			}
			if !g.auth.CheckHTTP(w, r) {
				g.recordFailure(ip)
				return
			}
			if !g.permits(r) {
				writeError(w, http.StatusForbidden, "Administrator account required")
				return
			}
		case r.Method == http.MethodGet && (path == "/" || path == "/index.html"):
			http.Redirect(w, r, "/login", http.StatusSeeOther)
			return
		case r.Header.Get(uiHeader) != "" || r.Header.Get("Sec-Fetch-Dest") != "" && path != "/mcp":
			writeError(w, http.StatusUnauthorized, "Sign-in required")
			return
		default:
			g.auth.CheckHTTP(w, r) // sends the Basic/Digest challenge
			return
		}
		next.ServeHTTP(w, r)
	})
}

// handleLogin serves POST /api/login.
func (g *guard) handleLogin(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		methodNotAllowed(w)
		return
	}
	ip := clientIP(r)
	if g.locked(ip) {
		writeError(w, http.StatusTooManyRequests, "Too many failed sign-ins; try again in a minute")
		return
	}
	var req struct {
		User     string `json:"user"`
		Password string `json:"password"`
	}
	if err := readJSON(r, &req); err != nil {
		writeError(w, http.StatusBadRequest, "Invalid JSON: "+err.Error())
		return
	}
	s := g.cfgMgr.Get().Server
	userOK := subtle.ConstantTimeCompare([]byte(req.User), []byte(s.AuthUser))
	passOK := subtle.ConstantTimeCompare([]byte(req.Password), []byte(s.AuthPass))
	if auth.IsAuthEnabled(s.AuthType) && userOK&passOK != 1 {
		g.recordFailure(ip)
		writeError(w, http.StatusUnauthorized, "Wrong user name or password")
		return
	}
	g.clearFailures(ip)
	if err := g.startSession(w, r); err != nil {
		writeError(w, http.StatusInternalServerError, "Could not create a session")
		return
	}
	writeJSON(w, http.StatusOK, map[string]string{"status": "ok"})
}

// handleLogout serves POST /api/logout.
func (g *guard) handleLogout(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		methodNotAllowed(w)
		return
	}
	g.endSession(w, r)
	writeJSON(w, http.StatusOK, map[string]string{"status": "ok"})
}
