package supervisor

import (
	"strings"
	"testing"

	"mockcam/internal/config"
)

func TestBuildFFmpegArgsMJPEG(t *testing.T) {
	prof := config.DefaultConfig().Profiles[0]
	prof.Video.Codec = "MJPEG"
	for _, mode := range []string{"CBR", "VBR"} {
		prof.Video.BitrateMode = mode
		args := " " + strings.Join(BuildFFmpegArgs(prof, 8554, 8080), " ") + " "
		for _, want := range []string{" -c:v mjpeg ", " -huffman default ", " -pix_fmt yuvj420p ", " -b:v "} {
			if !strings.Contains(args, want) {
				t.Errorf("%s: missing %q in %s", mode, want, args)
			}
		}
		// -force_duplicate_matrix does not exist in the FFmpeg 6.1 we ship.
		for _, banned := range []string{"force_duplicate_matrix", " -g ", "-crf"} {
			if strings.Contains(args, banned) {
				t.Errorf("%s: %q must not be passed to the MJPEG encoder", mode, banned)
			}
		}
	}
}

func TestBuildFFmpegArgsOverlay(t *testing.T) {
	prof := config.DefaultConfig().Profiles[0]
	overlay := Overlay{
		Imaging: config.ImagingSettings{Brightness: 20, Contrast: 50, ColorSaturation: 50, Sharpness: 50},
		OSDs:    []OverlayText{{OSD: config.OSD{Position: "LowerLeft", TextType: "Plain"}, File: "/tmp/osd.txt"}},
	}
	for _, mode := range []string{"CBR", "VBR"} {
		prof.Video.BitrateMode = mode
		args := strings.Join(BuildFFmpegArgsWith(prof, 8554, 8080, PreviewOptions{}, View{Overlay: overlay}), " ")
		for _, want := range []string{"eq=brightness=", "drawtext=textfile=", "/tmp/osd.txt", "expansion=none"} {
			if !strings.Contains(args, want) {
				t.Errorf("%s: missing %q in %s", mode, want, args)
			}
		}
	}
}

func TestRefreshProfileStartsTheSuccessorFirst(t *testing.T) {
	s, ff, _ := newTestSupervisor(t, "run")
	if err := s.Start(); err != nil {
		t.Fatal(err)
	}
	waitFor(t, "initial workers", func() bool {
		for _, w := range s.Status() {
			if !w.Running {
				return false
			}
		}
		return len(s.Status()) == 2
	})

	// A worker that has just started already delivers a key frame.
	if err := s.RefreshProfile("Profile_1"); err != nil {
		t.Fatal(err)
	}
	s.mu.Lock()
	old := s.workers["Profile_1"]
	old.started = old.started.Add(-refreshHandover)
	s.mu.Unlock()

	if err := s.RefreshProfile("Profile_1"); err != nil {
		t.Fatal(err)
	}
	waitFor(t, "successor", func() bool { return ff.spawnsFor("Profile_1") == 2 })
	select {
	case <-old.done:
		t.Fatal("the old encoder must keep publishing during the handover")
	default:
	}
	if err := s.RefreshProfile("missing"); err == nil {
		t.Fatal("unknown profile must fail")
	}
}
