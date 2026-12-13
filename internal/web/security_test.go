package web

import (
	"encoding/base64"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"testing"

	"mockcam/internal/auth"
	"mockcam/internal/config"
	"mockcam/internal/onvif"
)

func guardedServer(t *testing.T) (http.Handler, *config.Manager) {
	t.Helper()
	cfgMgr, err := config.NewManager(filepath.Join(t.TempDir(), "settings.json"))
	if err != nil {
		t.Fatal(err)
	}
	authenticator := auth.NewAuthenticator(cfgMgr)
	ptz := onvif.NewPTZController(cfgMgr)
	t.Cleanup(ptz.WaitSync)
	srv := NewServer(cfgMgr, authenticator, nil, nil, ptz, nil, onvif.NewServer(cfgMgr, authenticator, ptz))
	srv.Mount("/mcp", http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) { w.WriteHeader(http.StatusOK) }))
	h, err := srv.Handler()
	if err != nil {
		t.Fatal(err)
	}
	return h, cfgMgr
}

func send(h http.Handler, method, path, body string, header map[string]string) *httptest.ResponseRecorder {
	req := httptest.NewRequest(method, path, strings.NewReader(body))
	for k, v := range header {
		req.Header.Set(k, v)
	}
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	return rec
}

const goodLogin = `{"user":"admin","password":"admin1234"}`

func login(t *testing.T, h http.Handler) string {
	t.Helper()
	rec := send(h, "POST", "/api/login", goodLogin, nil)
	cookies := rec.Result().Cookies()
	if rec.Code != 200 || len(cookies) != 1 || !cookies[0].HttpOnly || cookies[0].SameSite != http.SameSiteStrictMode {
		t.Fatalf("login: %d %+v", rec.Code, cookies)
	}
	return cookies[0].Name + "=" + cookies[0].Value
}

func TestManagementSurfaceRequiresCredentials(t *testing.T) {
	h, _ := guardedServer(t)
	for _, path := range []string{"/api/status", "/api/config", "/api/logs", "/api/urls", "/api/snapshot/Profile_1", "/mcp", "/openapi.yaml", "/app.js"} {
		rec := send(h, "GET", path, "", nil)
		if rec.Code != 401 || rec.Header().Get("WWW-Authenticate") == "" {
			t.Errorf("%s without credentials: %d", path, rec.Code)
		}
	}
	// The dashboard never triggers the browser's own dialog.
	if rec := send(h, "GET", "/api/status", "", map[string]string{uiHeader: "1"}); rec.Header().Get("WWW-Authenticate") != "" {
		t.Error("UI requests must not be challenged")
	}
	if rec := send(h, "GET", "/", "", nil); rec.Code != 303 || rec.Header().Get("Location") != "/login" {
		t.Errorf("index should redirect to sign-in: %d", rec.Code)
	}
	for _, path := range []string{"/login", "/healthz", "/app.css", "/login.js", "/i18n.js"} {
		if rec := send(h, "GET", path, "", nil); rec.Code != 200 {
			t.Errorf("%s must be public: %d", path, rec.Code)
		}
	}
}

func TestSessionLifecycle(t *testing.T) {
	h, cfgMgr := guardedServer(t)
	cookie := login(t, h)
	auth := map[string]string{"Cookie": cookie}
	if rec := send(h, "GET", "/api/status", "", auth); rec.Code != 200 {
		t.Fatalf("with session: %d", rec.Code)
	}

	// A password change invalidates other sessions.
	srv := cfgMgr.Get().Server
	srv.AuthPass = "changed-password"
	if err := cfgMgr.UpdateServerConfig(srv); err != nil {
		t.Fatal(err)
	}
	if rec := send(h, "GET", "/api/status", "", auth); rec.Code != 401 {
		t.Fatalf("old session must end: %d", rec.Code)
	}
}

func TestLoginLockout(t *testing.T) {
	h, _ := guardedServer(t)
	for i := 0; i < maxLoginFailures; i++ {
		if rec := send(h, "POST", "/api/login", `{"user":"admin","password":"nope"}`, nil); rec.Code != 401 {
			t.Fatalf("attempt %d: %d", i, rec.Code)
		}
	}
	if rec := send(h, "POST", "/api/login", goodLogin, nil); rec.Code != 429 {
		t.Fatalf("expected lockout: %d", rec.Code)
	}
}

func TestCrossOriginWritesRejected(t *testing.T) {
	h, _ := guardedServer(t)
	headers := map[string]string{"Cookie": login(t, h), "Origin": "http://evil.example", "Content-Type": "text/plain"}
	for _, path := range []string{"/api/config/reset", "/mcp", "/api/login"} {
		if rec := send(h, "POST", path, goodLogin, headers); rec.Code != 403 {
			t.Errorf("%s: %d", path, rec.Code)
		}
	}
	headers["Origin"] = "http://example.com" // httptest's Host
	if rec := send(h, "POST", "/api/config/reset", "", headers); rec.Code != 200 {
		t.Errorf("same origin: %d %s", rec.Code, rec.Body)
	}
}

func TestPasswordNeverReturned(t *testing.T) {
	h, cfgMgr := guardedServer(t)
	headers := map[string]string{"Cookie": login(t, h)}
	for _, path := range []string{"/api/config", "/api/diagnostics/export", "/api/status"} {
		if body := send(h, "GET", path, "", headers).Body.String(); strings.Contains(body, "admin1234") {
			t.Errorf("%s leaks the password", path)
		}
	}
	// Saving the masked configuration keeps the password.
	body := `{"server":{"rtsp_port":8554,"http_port":8080,"onvif_port":3702,"auth_type":"digest","auth_user":"admin","auth_pass":""}}`
	if rec := send(h, "PUT", "/api/config", body, headers); rec.Code != 200 || strings.Contains(rec.Body.String(), "admin1234") {
		t.Fatalf("update: %d %s", rec.Code, rec.Body)
	}
	if cfgMgr.Get().Server.AuthPass != "admin1234" {
		t.Fatal("empty password must keep the current one")
	}
}

// ONVIF accounts below Administrator are for the camera protocols: they must not
// gain the management surface, and their passwords never leave the process.
func TestOnvifUsersAndTheManagementSurface(t *testing.T) {
	h, cfgMgr := guardedServer(t)
	err := cfgMgr.UpdateONVIF(func(c *config.Config) {
		c.ONVIF.Users = []config.User{
			{Username: "viewer", Password: "viewer-secret", Level: config.LevelUser},
			{Username: "oper", Password: "oper-secret", Level: config.LevelOperator},
			{Username: "boss", Password: "boss-secret", Level: config.LevelAdministrator},
		}
	})
	if err != nil {
		t.Fatal(err)
	}
	basic := func(user, pass string) map[string]string {
		return map[string]string{"Authorization": "Basic " + base64.StdEncoding.EncodeToString([]byte(user+":"+pass))}
	}

	for _, user := range []string{"viewer", "oper"} {
		header := basic(user, user+"-secret")
		for _, path := range []string{"/api/config", "/api/urls", "/api/mjpeg/Profile_1", "/mcp"} {
			if rec := send(h, "GET", path, "", header); rec.Code != http.StatusForbidden {
				t.Errorf("%s GET %s = %d, want 403", user, path, rec.Code)
			}
		}
		if rec := send(h, "POST", "/api/config/reset", "", header); rec.Code != http.StatusForbidden {
			t.Errorf("%s reset = %d, want 403", user, rec.Code)
		}
		if rec := send(h, "GET", "/api/snapshot/Profile_1", "", header); rec.Code != http.StatusOK {
			t.Errorf("%s snapshot = %d, want 200", user, rec.Code)
		}
	}

	rec := send(h, "GET", "/api/config", "", basic("boss", "boss-secret"))
	if rec.Code != http.StatusOK {
		t.Fatalf("administrator: %d", rec.Code)
	}
	for _, secret := range []string{"viewer-secret", "oper-secret", "boss-secret", "admin1234"} {
		if strings.Contains(rec.Body.String(), secret) {
			t.Errorf("configuration leaks %q", secret)
		}
	}
}
