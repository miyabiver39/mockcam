// Package web serves the embedded dashboard, the REST/WebSocket API and
// hosts the ONVIF SOAP routes on the same HTTP port.
package web

import (
	"context"
	"embed"
	"errors"
	"fmt"
	"io/fs"
	"log"
	"net/http"
	"time"

	"mockcam/internal/auth"
	"mockcam/internal/camera"
	"mockcam/internal/config"
	"mockcam/internal/onvif"
	"mockcam/internal/timesignal"
)

//go:embed static/*
var staticFiles embed.FS

// Server is the HTTP web dashboard and API server.
type Server struct {
	cfgMgr     *config.Manager
	auth       *auth.Authenticator
	apiHandler *APIHandler
	onvifSrv   *onvif.Server
	httpServer *http.Server
	mounts     map[string]http.Handler
	guard      *guard
}

// NewServer creates a new Web server. superv, rtspSrv and frameSrc may be nil.
func NewServer(
	cfgMgr *config.Manager,
	authenticator *auth.Authenticator,
	superv StreamSupervisor,
	rtspSrv StreamServer,
	ptzCtrl PTZ,
	frameSrc FrameSource,
	onvifSrv *onvif.Server,
) *Server {
	return NewServerWith(camera.New(cfgMgr, superv, rtspSrv, ptzCtrl, frameSrc, nil), authenticator, onvifSrv, timesignal.NewService())
}

// NewServerWith creates a Web server around an existing controller so that
// other transports (MCP) share the same core.
func NewServerWith(core *camera.Controller, authenticator *auth.Authenticator, onvifSrv *onvif.Server, ts *timesignal.Service) *Server {
	return &Server{
		cfgMgr:     core.Config(),
		auth:       authenticator,
		apiHandler: NewAPIHandlerWith(core, ts),
		onvifSrv:   onvifSrv,
		mounts:     make(map[string]http.Handler),
		guard:      newGuard(core.Config(), authenticator),
	}
}

// Core returns the shared controller.
func (s *Server) Core() *camera.Controller { return s.apiHandler.Core() }

// Mount attaches an additional handler (e.g. the MCP endpoint) at pattern.
// It must be called before Start.
func (s *Server) Mount(pattern string, h http.Handler) {
	s.mounts[pattern] = h
}

// Handler builds the complete HTTP mux (ONVIF SOAP, REST API, WebSocket,
// embedded static UI). It is exposed so tests can drive the full router
// without opening a network port.
func (s *Server) Handler() (http.Handler, error) {
	mux := http.NewServeMux()

	if s.onvifSrv != nil {
		s.onvifSrv.RegisterRoutes(mux)
	}
	// Changing credentials invalidates sessions; keep the caller signed in.
	s.apiHandler.onCredentialsChanged = func(w http.ResponseWriter, r *http.Request) {
		if _, err := r.Cookie(sessionCookie); err == nil {
			_ = s.guard.startSession(w, r)
		}
	}
	s.apiHandler.RegisterRoutes(mux)
	mux.HandleFunc("/api/login", s.guard.handleLogin)
	mux.HandleFunc("/api/logout", s.guard.handleLogout)
	mux.HandleFunc("/healthz", func(w http.ResponseWriter, _ *http.Request) {
		_, _ = w.Write([]byte("ok\n"))
	})
	for pattern, h := range s.mounts {
		mux.Handle(pattern, h)
	}

	staticFS, err := fs.Sub(staticFiles, "static")
	if err != nil {
		return nil, fmt.Errorf("failed to load embedded static filesystem: %w", err)
	}
	files := http.FileServer(http.FS(staticFS))
	mux.Handle("/", noCache(files))
	mux.HandleFunc("/login", func(w http.ResponseWriter, r *http.Request) {
		page, err := fs.ReadFile(staticFS, "login.html")
		if err != nil {
			http.NotFound(w, r)
			return
		}
		w.Header().Set("Content-Type", "text/html; charset=utf-8")
		w.Header().Set("Cache-Control", "no-cache")
		_, _ = w.Write(page)
	})
	return s.guard.wrap(mux), nil
}

// noCache makes browsers revalidate the embedded UI after an upgrade.
func noCache(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Cache-Control", "no-cache")
		next.ServeHTTP(w, r)
	})
}

// Start launches the HTTP server for Web UI, REST API, and ONVIF SOAP services.
func (s *Server) Start() error {
	cfg := s.cfgMgr.Get()
	port := cfg.Server.HTTPPort
	if port <= 0 {
		port = 8080
	}

	handler, err := s.Handler()
	if err != nil {
		return err
	}

	s.httpServer = &http.Server{
		Addr:              fmt.Sprintf(":%d", port),
		Handler:           handler,
		ReadHeaderTimeout: 10 * time.Second,
	}

	log.Printf("[web] Starting Web UI & API server on :%d...", port)
	go func() {
		if err := s.httpServer.ListenAndServe(); err != nil && !errors.Is(err, http.ErrServerClosed) {
			log.Printf("[web] HTTP server error: %v", err)
		}
	}()
	return nil
}

// Close stops the HTTP server, allowing in-flight requests a short grace period.
func (s *Server) Close() error {
	if s.httpServer == nil {
		return nil
	}
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
	defer cancel()
	if err := s.httpServer.Shutdown(ctx); err != nil {
		return s.httpServer.Close()
	}
	return nil
}
