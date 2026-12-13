package supervisor

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"mockcam/internal/config"
)

func TestOverlayForWritesOSDTextFiles(t *testing.T) {
	mgr, err := config.NewManager(filepath.Join(t.TempDir(), "settings.json"))
	if err != nil {
		t.Fatal(err)
	}
	s := NewSupervisor(mgr)
	before := s.overlaySignature()
	osd := func(token, source, kind, text string) config.OSD {
		return config.OSD{Token: token, VideoSource: source, Position: "UpperLeft", TextType: kind, Text: text}
	}
	err = mgr.UpdateONVIF(func(c *config.Config) {
		c.ONVIF.OSDs = []config.OSD{
			osd("a", "VSC_Profile_1", "Plain", "it's %{secret}"),
			osd("b", "VSC_Profile_1", "Date", ""),
			osd("c", "VSC_Profile_1", "Time", ""),
			osd("d", "VSC_Profile_1", "DateAndTime", ""),
			osd("e", "VSC_Profile_2", "Plain", "other stream"),
		}
	})
	if err != nil {
		t.Fatal(err)
	}
	if s.overlaySignature() == before {
		t.Error("OSD changes must change the overlay signature")
	}

	overlay := s.overlayFor("Profile_1")
	want := []string{"it's %{secret}", "%{localtime:%F}", "%{localtime:%T}", "%{localtime:%F} %{localtime:%T}"}
	if len(overlay.OSDs) != len(want) {
		t.Fatalf("overlay = %+v", overlay.OSDs)
	}
	t.Cleanup(func() { _ = os.RemoveAll(filepath.Dir(overlay.OSDs[0].File)) })
	for i, o := range overlay.OSDs {
		got, err := os.ReadFile(o.File)
		if err != nil || string(got) != want[i] {
			t.Errorf("OSD %d = %q, %v", i, got, err)
		}
	}
	// Client text stays in the file and never enters the filter graph.
	if filters := strings.Join(overlay.filters(), ","); strings.Contains(filters, "secret") {
		t.Errorf("client text leaked into %s", filters)
	}
}
