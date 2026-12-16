package onvifcheck_test

import (
	"context"
	"net/http"
	"net/http/httptest"
	"net/url"
	"path/filepath"
	"testing"
	"time"

	"mockcam/internal/auth"
	"mockcam/internal/config"
	"mockcam/internal/onvif"
	"mockcam/internal/onvifcheck"
)

// TestMockCamConformance boots the real ONVIF server on a TCP socket and runs
// the independent client suite against it. The same suite can be pointed at a
// running device with cmd/onvifcheck.
func TestMockCamConformance(t *testing.T) {
	cfgMgr, err := config.NewManager(filepath.Join(t.TempDir(), "settings.json"))
	if err != nil {
		t.Fatal(err)
	}
	srv := onvif.NewServer(cfgMgr, auth.NewAuthenticator(cfgMgr), onvif.NewPTZController(cfgMgr))
	mux := http.NewServeMux()
	srv.RegisterRoutes(mux)
	ts := httptest.NewServer(mux)
	defer ts.Close()
	// The XAddrs in GetServices / GetCapabilities carry the advertised port.
	u, _ := url.Parse(ts.URL)
	t.Setenv(config.PublicHTTPPortEnv, u.Port())

	cfg := cfgMgr.Get()
	user, pass := cfg.Server.AuthUser, cfg.Server.AuthPass
	if user == "" {
		t.Fatalf("default config has no admin user: %+v", cfg.Server)
	}

	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Minute)
	defer cancel()
	suite := onvifcheck.NewSuite(onvifcheck.NewClient(ts.URL, user, pass), onvifcheck.Options{})
	for _, r := range suite.Run(ctx) {
		r := r
		t.Run(r.Group+"/"+r.Name, func(t *testing.T) {
			if r.Skipped != "" {
				t.Skip(r.Skipped)
			}
			if r.Err != nil {
				t.Error(r.Err)
			}
		})
	}
}
