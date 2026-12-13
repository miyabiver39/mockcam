package auth

import (
	"net/http/httptest"
	"path/filepath"
	"testing"

	"mockcam/internal/config"
)

func TestAdditionalUsers(t *testing.T) {
	mgr, err := config.NewManager(filepath.Join(t.TempDir(), "settings.json"))
	if err != nil {
		t.Fatal(err)
	}
	err = mgr.UpdateONVIF(func(c *config.Config) {
		c.ONVIF.Users = []config.User{{Username: "viewer", Password: "viewer-pass", Level: config.LevelUser}}
	})
	if err != nil {
		t.Fatal(err)
	}
	a := NewAuthenticator(mgr)

	if pass, ok := a.PasswordFor("viewer"); !ok || pass != "viewer-pass" {
		t.Errorf("PasswordFor = %q, %v", pass, ok)
	}
	if !a.ValidateBasicCredentials("viewer", "viewer-pass") || a.ValidateBasicCredentials("viewer", "wrong") || a.ValidateBasicCredentials("nobody", "") {
		t.Error("ValidateBasicCredentials")
	}

	req := httptest.NewRequest("POST", "/", nil)
	req.SetBasicAuth("viewer", "viewer-pass")
	if got := RequestUser(req); got != "viewer" {
		t.Errorf("basic user = %q", got)
	}
	req.Header.Set("Authorization", `Digest username="viewer", realm="MockCam"`)
	if got := RequestUser(req); got != "viewer" {
		t.Errorf("digest user = %q", got)
	}
}
