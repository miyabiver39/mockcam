package config

import (
	"path/filepath"
	"testing"
)

func TestInitCredentials(t *testing.T) {
	m, err := NewManager(filepath.Join(t.TempDir(), "settings.json"))
	if err != nil {
		t.Fatal(err)
	}
	t.Setenv(InitialPasswordEnv, "")
	user, generated, err := m.InitCredentials()
	if err != nil || user != "admin" || len(generated) != 16 || m.Get().Server.AuthPass != generated {
		t.Fatalf("generated: %q %q %v", user, generated, err)
	}

	t.Setenv(InitialUserEnv, "ops")
	t.Setenv(InitialPasswordEnv, "from-env")
	user, generated, err = m.InitCredentials()
	if err != nil || user != "ops" || generated != "" || m.Get().Server.AuthPass != "from-env" {
		t.Fatalf("env: %q %q %v", user, generated, err)
	}

	// A factory reset keeps the credentials.
	if err := m.ResetToDefaults(); err != nil {
		t.Fatal(err)
	}
	if s := m.Get().Server; s.AuthUser != "ops" || s.AuthPass != "from-env" {
		t.Fatalf("reset lost credentials: %+v", s)
	}
}
