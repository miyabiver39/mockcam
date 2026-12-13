package supervisor

// Characterisation test for refactoring: the FFmpeg command of representative
// profiles is compared with testdata/ffmpeg_args.txt. After an intended change,
// rewrite it with
//
//	go test ./internal/supervisor -run Golden -update

import (
	"flag"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"mockcam/internal/config"
)

var updateGolden = flag.Bool("update", false, "rewrite the golden file")

type ffmpegCase struct {
	name   string
	change func(p *config.ProfileConfig, v *View, preview *PreviewOptions)
}

func ffmpegCases() []ffmpegCase {
	var cases []ffmpegCase
	add := func(name string, change func(*config.ProfileConfig, *View, *PreviewOptions)) {
		cases = append(cases, ffmpegCase{name, change})
	}
	for _, codec := range []string{"H264", "H265", "HEVC", "MJPEG", "JPEG", "VP9", "AV1"} {
		for _, mode := range []string{"CBR", "VBR"} {
			add(codec+" "+mode, func(p *config.ProfileConfig, _ *View, _ *PreviewOptions) {
				p.Video.Codec, p.Video.BitrateMode = codec, mode
			})
		}
	}
	add("AV1 libaom CBR", func(p *config.ProfileConfig, v *View, _ *PreviewOptions) {
		p.Video.Codec, p.Video.BitrateMode, v.Features.AOMAV1 = "AV1", "CBR", true
	})
	add("AV1 libaom VBR", func(p *config.ProfileConfig, v *View, _ *PreviewOptions) {
		p.Video.Codec, p.Video.BitrateMode, v.Features.AOMAV1 = "AV1", "VBR", true
	})
	for _, codec := range []string{"AAC", "G711A", "PCMA", "ALAW", "G711U", "PCMU", "MULAW", "G726", "ADPCM_G726"} {
		add("audio "+codec, func(p *config.ProfileConfig, _ *View, _ *PreviewOptions) { p.Audio.Codec = codec })
	}
	for _, mode := range []string{"time_signal", "time_signal_ja", "time_signal_en", "silent", "noise", "chime", "source"} {
		add("audio mode "+mode, func(p *config.ProfileConfig, _ *View, _ *PreviewOptions) { p.Audio.Mode = mode })
	}
	add("audio off", func(p *config.ProfileConfig, _ *View, _ *PreviewOptions) { p.Audio.Enabled = false })
	for _, pattern := range []string{"smptebars", "allrgb", "mptestsrc"} {
		add("pattern "+pattern, func(p *config.ProfileConfig, _ *View, _ *PreviewOptions) { p.Video.Pattern = pattern })
	}
	add("noise, motion box and OSD text", func(p *config.ProfileConfig, _ *View, _ *PreviewOptions) {
		p.Video.EnableNoise, p.Video.EnableMotionBox, p.Video.OsdText = true, true, `it's 100%: [a,b];\c`
	})
	add("PTZ swscale", func(_ *config.ProfileConfig, v *View, _ *PreviewOptions) {
		*v = View{Enabled: true, Pan: 0.5, Tilt: -0.5, Zoom: 0.5}
	})
	add("PTZ zscale", func(_ *config.ProfileConfig, v *View, _ *PreviewOptions) {
		*v = View{Enabled: true, Features: Features{ZScale: true}}
	})
	add("imaging and ONVIF OSDs", func(_ *config.ProfileConfig, v *View, _ *PreviewOptions) {
		v.Overlay = Overlay{
			Imaging: config.ImagingSettings{Brightness: 20, Contrast: 70, ColorSaturation: 30, Sharpness: 80},
			OSDs: []OverlayText{
				{OSD: config.OSD{Position: "UpperLeft", TextType: "Plain"}, File: "/osd/a.txt"},
				{OSD: config.OSD{Position: "UpperRight", TextType: "Date", FontSize: 40}, File: "/osd/b.txt"},
				{OSD: config.OSD{Position: "LowerLeft", TextType: "Time"}, File: "/osd/c.txt"},
				{OSD: config.OSD{Position: "LowerRight", TextType: "DateAndTime"}, File: "/osd/d.txt"},
				{OSD: config.OSD{Position: "Custom", TextType: "Plain", X: 0.5, Y: -0.5}, File: "/osd/e.txt"},
			},
		}
	})
	add("file source", func(p *config.ProfileConfig, _ *View, _ *PreviewOptions) {
		p.SourceMode, p.SourcePath = "file", "clip.mp4"
	})
	add("file source with its audio", func(p *config.ProfileConfig, _ *View, _ *PreviewOptions) {
		p.SourceMode, p.SourcePath, p.Audio.Mode = "file", "clip.mp4", "source"
	})
	add("missing file source", func(p *config.ProfileConfig, _ *View, _ *PreviewOptions) {
		p.SourceMode, p.SourcePath = "file", "missing.mp4"
	})
	add("no preview", func(_ *config.ProfileConfig, _ *View, preview *PreviewOptions) { *preview = PreviewOptions{} })
	add("zero values", func(p *config.ProfileConfig, _ *View, _ *PreviewOptions) {
		*p = config.ProfileConfig{Token: "empty", Audio: config.AudioConfig{Enabled: true}}
	})
	return cases
}

func TestGoldenFFmpegArgs(t *testing.T) {
	media := t.TempDir()
	if err := os.WriteFile(filepath.Join(media, "clip.mp4"), []byte("x"), 0o600); err != nil {
		t.Fatal(err)
	}
	resolved, err := filepath.EvalSymlinks(media)
	if err != nil {
		t.Fatal(err)
	}
	t.Setenv(config.MediaDirEnv, media)

	var out strings.Builder
	for _, c := range ffmpegCases() {
		profile := config.DefaultConfig().Profiles[0]
		// The clock filter differs between platforms and has its own tests.
		profile.Video.ShowClock = false
		var view View
		preview := DefaultPreview()
		c.change(&profile, &view, &preview)

		fmt.Fprintf(&out, "=== %s\n", c.name)
		for _, arg := range BuildFFmpegArgsWith(profile, 8554, 8080, preview, view) {
			if rest, ok := strings.CutPrefix(arg, resolved); ok {
				arg = "MEDIA" + filepath.ToSlash(rest)
			}
			out.WriteString(arg + "\n")
		}
	}

	path := filepath.Join("testdata", "ffmpeg_args.txt")
	if *updateGolden {
		if err := os.MkdirAll("testdata", 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(path, []byte(out.String()), 0o644); err != nil {
			t.Fatal(err)
		}
		return
	}
	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	want := strings.Split(strings.ReplaceAll(string(data), "\r\n", "\n"), "\n")
	got := strings.Split(out.String(), "\n")
	section := ""
	for i := range max(len(want), len(got)) {
		var w, g string
		if i < len(want) {
			w = want[i]
		}
		if i < len(got) {
			g = got[i]
		}
		if strings.HasPrefix(w, "=== ") {
			section = w
		}
		if w != g {
			t.Fatalf("%s differs at line %d %s\nwant: %s\n got: %s", path, i+1, section, w, g)
		}
	}
}
