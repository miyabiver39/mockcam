package supervisor

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"mockcam/internal/config"
)

func testProfile(codec, mode string) config.ProfileConfig {
	p := config.DefaultConfig().Profiles[0]
	p.Video.Codec, p.Video.BitrateMode, p.Video.BitrateLimitKbps = codec, mode, 1000
	return p
}

func TestEncoderArgsPerCodecAndRateMode(t *testing.T) {
	cases := []struct{ codec, mode, want string }{
		{"VP9", "CBR", "-b:v 1000k -minrate 1000k -maxrate 1000k -bufsize 2000k -c:v libvpx-vp9"},
		{"VP9", "VBR", "-b:v 1000k -maxrate 1500k -bufsize 2000k -c:v libvpx-vp9"},
		{"AV1", "CBR", "-b:v 1000k -svtav1-params rc=2:pred-struct=1 -c:v libsvtav1"},
		{"AV1", "VBR", "-crf 30 -maxrate 1000k -bufsize 2000k -c:v libsvtav1"},
	}
	for _, c := range cases {
		got := strings.Join(videoEncoderArgs(testProfile(c.codec, c.mode), Features{}), " ")
		if !strings.Contains(got, c.want) || !strings.Contains(got, "-strict experimental") {
			t.Errorf("%s %s: got %s", c.codec, c.mode, got)
		}
	}
}

func TestMotionBoxMovesWithTime(t *testing.T) {
	p := testProfile("H264", "CBR")
	p.Video.EnableMotionBox = true
	got := videoGraph(p, false, View{}, PreviewOptions{})
	if !strings.Contains(got, "overlay=x='(W-w)*(0.5+0.5*sin(t*1.5))'") {
		t.Fatalf("motion box must be a time-dependent overlay: %s", got)
	}
}

func TestClockFollowsShowClock(t *testing.T) {
	p := testProfile("H264", "CBR")
	p.Video.ShowClock = false
	if got := videoGraph(p, false, View{}, PreviewOptions{}); strings.Contains(got, "drawtext") {
		t.Fatalf("clock drawn although show_clock is false: %s", got)
	}
}

func TestEscapeFilterValue(t *testing.T) {
	for in, want := range map[string]string{
		"CAM":  "CAM",
		"a b":  `a\\ b`,
		"it's": `it\\\'s`,
		"a,b":  `a\,b`,
		"a:b":  `a\\:b`,
	} {
		if got := escapeFilterValue(in); got != want {
			t.Errorf("escapeFilterValue(%q) = %s, want %s", in, got, want)
		}
	}
}

func TestPTZParams(t *testing.T) {
	home := ptzParams(View{Enabled: true}, 1280, 720)
	if home.cropW != 1280 || home.cropH != 720 {
		t.Errorf("home must show the whole picture: %+v", home)
	}
	full := ptzParams(View{Enabled: true, Pan: 1, Tilt: 1, Zoom: 1}, 1280, 720)
	if full.cropW != 320 || full.cropH != 180 || full.cropX != "(in_w-out_w)*1.0000" || full.cropY != "(in_h-out_h)*0.0000" {
		t.Errorf("unexpected full deflection: %+v", full)
	}
	if panned := ptzParams(View{Enabled: true, Pan: 0.5}, 1280, 720); panned.cropW != 1024 {
		t.Errorf("panning while zoomed out needs a margin: %+v", panned)
	}
}

func TestFileSourceArgs(t *testing.T) {
	dir := t.TempDir()
	t.Setenv(config.MediaDirEnv, dir)
	if err := os.WriteFile(filepath.Join(dir, "clip.mp4"), []byte("x"), 0o600); err != nil {
		t.Fatal(err)
	}
	p := testProfile("H264", "CBR")
	p.SourceMode, p.SourcePath = "file", "clip.mp4"

	got := strings.Join(BuildFFmpegArgs(p, 8554), " ")
	for _, want := range []string{"-stream_loop -1", "-map [main] -map 1:a:0", "pad=1920:1080", "fps=30"} {
		if !strings.Contains(got, want) {
			t.Errorf("missing %q in %s", want, got)
		}
	}
	if strings.Contains(got, "nobuffer") {
		t.Errorf("nobuffer delays file sources: %s", got)
	}

	p.Audio.Mode = "source"
	if got := strings.Join(BuildFFmpegArgs(p, 8554), " "); !strings.Contains(got, "-map 0:a:0?") || strings.Contains(got, "sine=") {
		t.Errorf("source audio must come from the file: %s", got)
	}

	p.SourcePath = "../outside.mp4"
	if got := strings.Join(BuildFFmpegArgs(p, 8554), " "); strings.Contains(got, "outside.mp4") {
		t.Errorf("path outside the media directory must not be opened: %s", got)
	}
	if err := config.ValidateProfile(p); err == nil {
		t.Error("validation must reject paths outside the media directory")
	}
}

func TestTailBufferBoundedAndFiltered(t *testing.T) {
	b := &tailBuffer{limit: 64}
	for i := 0; i < 100; i++ {
		_, _ = b.Write([]byte("Enter command: <target>\n"))
	}
	_, _ = b.Write([]byte("real error\n"))
	if len(b.data) > 64 || b.lastLines(3) != "real error" && !strings.HasSuffix(b.lastLines(3), "real error") {
		t.Fatalf("len=%d lines=%q", len(b.data), b.lastLines(3))
	}
}

func TestPTZResizer(t *testing.T) {
	p := config.ProfileConfig{Video: config.VideoConfig{Resolution: config.Resolution{Width: 640, Height: 360}, Framerate: 15}}
	for zscale, want := range map[bool]string{true: ",zscale=640:360,", false: ",scale=640:360:flags=bilinear,"} {
		got := videoGraph(p, false, View{Enabled: true, Features: Features{ZScale: zscale}}, PreviewOptions{})
		if !strings.Contains(got, "format=yuv420p,crop@ptz=640:360:") || !strings.Contains(got, want) {
			t.Errorf("zscale=%v: %s", zscale, got)
		}
	}
}

func TestAV1WithoutSVT(t *testing.T) {
	for _, mode := range []string{"CBR", "VBR"} {
		got := strings.Join(videoEncoderArgs(testProfile("AV1", mode), Features{AOMAV1: true}), " ")
		if !strings.Contains(got, "-c:v libaom-av1 -usage realtime") || strings.Contains(got, "svtav1") {
			t.Errorf("%s: %s", mode, got)
		}
	}
}
