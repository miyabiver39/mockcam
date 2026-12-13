package config

import (
	"path/filepath"
	"testing"
)

func TestMediaProfilesComposition(t *testing.T) {
	cfg := *DefaultConfig()
	cfg.Profiles[1].Audio.Enabled = false
	first, second := cfg.Profiles[0].Token, cfg.Profiles[1].Token

	all := cfg.MediaProfiles()
	if len(all) != 2 || !all[0].Fixed || all[0].AudioEncoder != "AEC_"+first || all[1].AudioEncoder != "" || all[0].PTZ != PTZConfigToken {
		t.Fatalf("default composition = %+v", all)
	}

	// Stale references are dropped and PTZ follows the PTZ switch.
	cfg.ONVIF.Profiles = []MediaProfile{{Token: "client", Name: "c", VideoEncoder: "VEC_gone", AudioEncoder: "AEC_" + second, PTZ: PTZConfigToken}}
	cfg.PTZ.Enabled = false
	got, ok := cfg.MediaProfile("client")
	if !ok || got.Fixed || got.VideoEncoder != "" || got.AudioEncoder != "" || got.PTZ != "" {
		t.Fatalf("client profile = %+v", got)
	}
	if _, ok := cfg.MediaProfile("nope"); ok {
		t.Fatal("unknown profile found")
	}
	if _, ok := cfg.ConfigOwner("VEC_", "VEC_"); ok {
		t.Fatal("a bare prefix has no owner")
	}
}

func TestUserLevelAndEffectiveSettings(t *testing.T) {
	cfg := *DefaultConfig()
	cfg.ONVIF.Users = []User{{Username: "viewer", Password: "pw", Level: LevelUser}}
	for name, want := range map[string]string{cfg.Server.AuthUser: LevelAdministrator, "viewer": LevelUser, "nobody": "", "": ""} {
		if level, _, ok := cfg.UserLevel(name); level != want || ok != (want != "") {
			t.Errorf("UserLevel(%q) = %q, %v", name, level, ok)
		}
	}

	if cfg.EffectiveImaging() != DefaultImaging() || !cfg.EffectiveMetadata().Events {
		t.Fatal("unexpected defaults")
	}
	cfg.ONVIF.Imaging = &ImagingSettings{Brightness: 1}
	cfg.ONVIF.Metadata = &MetadataConfig{PTZStatus: true}
	if cfg.EffectiveImaging().Brightness != 1 || cfg.EffectiveMetadata().Events {
		t.Fatal("stored settings ignored")
	}
}

func TestONVIFSettingsPersist(t *testing.T) {
	path := filepath.Join(t.TempDir(), "settings.json")
	m, err := NewManager(path)
	if err != nil {
		t.Fatal(err)
	}
	for _, name := range []string{"first", "renamed"} {
		if err := m.SetMediaProfile(MediaProfile{Token: "client", Name: name}); err != nil {
			t.Fatal(err)
		}
	}
	reloaded, err := NewManager(path)
	if err != nil {
		t.Fatal(err)
	}
	if got := reloaded.Get().ONVIF.Profiles; len(got) != 1 || got[0].Name != "renamed" {
		t.Fatalf("profiles = %+v", got)
	}
}

func TestValidToken(t *testing.T) {
	if !ValidToken("Profile_1") || ValidToken("") || ValidToken("a b") || ValidToken("../x") {
		t.Fatal("ValidToken")
	}
}
