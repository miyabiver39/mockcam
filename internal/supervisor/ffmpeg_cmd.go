package supervisor

import (
	"fmt"
	"log"
	"math"
	"os"
	"runtime"
	"strings"
	"time"

	"mockcam/internal/config"
	"mockcam/internal/timesignal"
)

// PreviewOptions controls the low-rate MJPEG side output that feeds the
// JPEG snapshot / MJPEG endpoints. Frames are written to FFmpeg's stdout as a
// raw MJPEG stream and reassembled by frames.Splitter.
type PreviewOptions struct {
	Enabled  bool
	FPS      int // frames per second of the preview stream (default 5)
	MaxWidth int // frames wider than this are downscaled (default 1280)
	Quality  int // MJPEG -q:v, 2 (best) .. 31 (worst); default 5
}

// DefaultPreview returns the preview settings used in production.
func DefaultPreview() PreviewOptions {
	return PreviewOptions{Enabled: true, FPS: 5, MaxWidth: 1280, Quality: 5}
}

// View is the virtual PTZ position applied to the picture as a digital
// pan/tilt/zoom. Pan and tilt are -1..1, zoom is 0..1.
type View struct {
	Enabled         bool
	Pan, Tilt, Zoom float64
	// Features describes the FFmpeg build that will run the command.
	Features Features
	// Overlay holds the ONVIF imaging settings and OSDs drawn on the picture.
	Overlay Overlay
}

// Features are the optional capabilities of an FFmpeg build. The zero value
// matches the one shipped in the container image without zscale.
type Features struct {
	// ZScale selects the zscale filter for resizing the PTZ window. FFmpeg 7.1
	// deadlocks when swscale sees its input size change mid-stream, so zscale
	// is used wherever the build provides it.
	ZScale bool
	// AOMAV1 encodes AV1 with libaom, for builds that lack SVT-AV1.
	AOMAV1 bool
	// NoAV1RTP marks builds older than FFmpeg 8, which cannot publish AV1.
	NoAV1RTP bool
}

// maxDigitalZoom is the magnification at zoom = 1.
const maxDigitalZoom = 4.0

// ptzValues are the filter parameters that realise a View.
type ptzValues struct {
	cropW, cropH int
	cropX, cropY string
}

// ptzParams converts a View into the window cut out of a width x height
// picture, which is then scaled back to full size. At the home position the picture is untouched; panning or tilting
// while zoomed out adds a slight magnification so there is room to move.
func ptzParams(v View, width, height int) ptzValues {
	zoom := 1 + (maxDigitalZoom-1)*clampUnit(v.Zoom, 0, 1)
	pan, tilt := clampUnit(v.Pan, -1, 1), clampUnit(v.Tilt, -1, 1)
	margin := 1 + 0.25*math.Min(1, 5*math.Max(math.Abs(pan), math.Abs(tilt)))
	zoom = math.Max(zoom, margin)
	return ptzValues{
		cropW: even(int(math.Round(float64(width) / zoom))),
		cropH: even(int(math.Round(float64(height) / zoom))),
		cropX: fmt.Sprintf("(in_w-out_w)*%.4f", (pan+1)/2),
		cropY: fmt.Sprintf("(in_h-out_h)*%.4f", (1-tilt)/2),
	}
}

func clampUnit(v, lo, hi float64) float64 {
	if math.IsNaN(v) {
		return 0
	}
	return math.Max(lo, math.Min(hi, v))
}

// escapeFilterValue escapes an arbitrary string for use as an unquoted filter
// option value inside a filtergraph. FFmpeg parses such a value twice (graph
// description, then filter options), so it is escaped for both levels.
func escapeFilterValue(s string) string {
	option := strings.NewReplacer(`\`, `\\`, `'`, `\'`, `:`, `\:`).Replace(s)
	// Leading and trailing blanks would otherwise be trimmed.
	option = strings.ReplaceAll(option, " ", `\ `)
	return strings.NewReplacer(`\`, `\\`, `'`, `\'`, `[`, `\[`, `]`, `\]`, `,`, `\,`, `;`, `\;`).Replace(option)
}

// clockFilter renders the ISO 8601 wall clock. FFmpeg on Windows expands %z to
// a localised zone name that the font cannot draw, so the offset is written
// literally there.
func clockFilter() string {
	zone := "%z"
	if runtime.GOOS == "windows" {
		zone = time.Now().Format("-0700")
	}
	return "drawtext=text='%{localtime\\:%Y-%m-%dT%H\\\\\\:%M\\\\\\:%S.%3N" + zone +
		"}':x=(w-tw)/2:y=h-th-20:fontsize=32:fontcolor=white:box=1:boxcolor=black@0.6:boxborderw=5"
}

func even(n int) int { return n &^ 1 }

// outputSize returns the encoded picture size of a profile.
func outputSize(p config.ProfileConfig) (int, int) {
	w, h := p.Video.Resolution.Width, p.Video.Resolution.Height
	if w < 2 || h < 2 {
		return 1920, 1080
	}
	return even(w), even(h)
}

func frameRate(p config.ProfileConfig) int {
	if p.Video.Framerate <= 0 {
		return 30
	}
	return p.Video.Framerate
}

// fileSource returns the media file to play, or "" when the profile uses the
// generator (including when the file is missing or outside the media dir).
func fileSource(profile config.ProfileConfig) string {
	if profile.SourceMode != "file" || strings.TrimSpace(profile.SourcePath) == "" {
		return ""
	}
	path, err := config.ResolveMediaPath(profile.SourcePath)
	if err == nil {
		_, err = os.Stat(path)
	}
	if err != nil {
		log.Printf("[supervisor] Source file for profile '%s' is unusable (%v); falling back to generate mode", profile.Token, err)
		return ""
	}
	return path
}

// generatorInput returns the lavfi description of the test pattern.
func generatorInput(profile config.ProfileConfig) string {
	width, height := outputSize(profile)
	fps := frameRate(profile)
	switch strings.ToLower(strings.TrimSpace(profile.Video.Pattern)) {
	case "smptebars":
		return fmt.Sprintf("smptebars=size=%dx%d:rate=%d", width, height, fps)
	case "allrgb":
		return fmt.Sprintf("allrgb=rate=%d,scale=%d:%d", fps, width, height)
	case "mptestsrc":
		return fmt.Sprintf("mptestsrc=rate=%d,scale=%d:%d", fps, width, height)
	default:
		return fmt.Sprintf("testsrc2=size=%dx%d:rate=%d", width, height, fps)
	}
}

// videoGraph builds the filtergraph from input 0's picture to the [main]
// label (and [preview] when the side output is enabled). Generated and file
// sources share it, so every profile setting applies to both.
func videoGraph(profile config.ProfileConfig, fromFile bool, view View, preview PreviewOptions) string {
	width, height := outputSize(profile)
	fps := frameRate(profile)

	var graph strings.Builder
	var chain []string
	if fromFile {
		chain = append(chain,
			fmt.Sprintf("scale=%d:%d:force_original_aspect_ratio=decrease", width, height),
			fmt.Sprintf("pad=%d:%d:(ow-iw)/2:(oh-ih)/2", width, height),
			fmt.Sprintf("fps=%d", fps),
			"setsar=1",
		)
	}
	graph.WriteString("[0:v:0]")

	// Moving bounding box for VMS motion detection testing.
	if profile.Video.EnableMotionBox {
		boxW, boxH := max(even(width/8), 8), max(even(height/6), 8)
		thickness := max(width/240, 4)
		if len(chain) == 0 {
			chain = append(chain, "null")
		}
		fmt.Fprintf(&graph, "%s[base];color=c=black@0:s=%dx%d:r=%d,format=rgba,drawbox=x=0:y=0:w=iw:h=ih:c=red@0.9:t=%d:replace=1[box];[base][box]",
			strings.Join(chain, ","), boxW, boxH, fps, thickness)
		chain = []string{fmt.Sprintf("overlay=x='(W-w)*(0.5+0.5*sin(t*1.5))':y=%d", height/6)}
	}

	if view.Enabled {
		// Crop first: crop learns about a new window from commands, whereas
		// it does not notice when a preceding filter changes its input size.
		p := ptzParams(view, width, height)
		resize := fmt.Sprintf("scale=%d:%d:flags=bilinear", width, height)
		if view.Features.ZScale {
			resize = fmt.Sprintf("zscale=%d:%d", width, height)
		}
		chain = append(chain,
			"format=yuv420p",
			fmt.Sprintf("crop@ptz=%d:%d:%s:%s", p.cropW, p.cropH, p.cropX, p.cropY),
			resize,
			"setsar=1",
		)
	}
	if profile.Video.EnableNoise {
		chain = append(chain, "noise=alls=12:allf=t")
	}
	if profile.Video.ShowClock {
		chain = append(chain, clockFilter())
	}
	if profile.Video.OsdText != "" {
		chain = append(chain, "drawtext=expansion=none:text="+escapeFilterValue(profile.Video.OsdText)+
			":x=20:y=20:fontsize=28:fontcolor=cyan:box=1:boxcolor=black@0.6:boxborderw=4")
	}
	// Imaging settings and ONVIF-created OSDs.
	chain = append(chain, view.Overlay.filters()...)
	// Timestamp normalization to avoid discontinuous PTS.
	chain = append(chain, "setpts=PTS-STARTPTS", "format=yuv420p")
	graph.WriteString(strings.Join(chain, ","))

	if !preview.Enabled {
		graph.WriteString("[main]")
		return graph.String()
	}
	maxWidth := preview.MaxWidth
	if maxWidth <= 0 {
		maxWidth = 1280
	}
	// Keep the aspect ratio, never upscale, keep dimensions even for yuv420.
	fmt.Fprintf(&graph, ",split=2[main][pv];[pv]scale=w='min(%d,iw)':h=-2[preview]", maxWidth)
	return graph.String()
}

// audioInput returns the FFmpeg input arguments for a generated audio source.
func audioInput(profile config.ProfileConfig, hPort int) []string {
	sampleRate := profile.Audio.SampleRate
	if sampleRate <= 0 {
		sampleRate = 44100
	}
	lavfi := func(filter string) []string {
		return []string{"-re", "-f", "lavfi", "-i", filter + ",asetpts=PTS-STARTPTS"}
	}
	switch mode := strings.ToLower(strings.TrimSpace(profile.Audio.Mode)); mode {
	case "time_signal_ja", "time_signal_en":
		lang := strings.TrimPrefix(mode, "time_signal_")
		return []string{"-re", "-f", "s16le", "-ar", fmt.Sprintf("%d", timesignal.SampleRate), "-ac", "1",
			"-i", fmt.Sprintf("http://127.0.0.1:%d/api/audio/timesignal?lang=%s", hPort, lang)}
	case "time_signal":
		return lavfi(fmt.Sprintf("sine=frequency=880:beep_factor=4:r=%d", sampleRate))
	case "noise":
		return lavfi(fmt.Sprintf("anoisesrc=sample_rate=%d:amplitude=0.05", sampleRate))
	case "chime":
		return lavfi(fmt.Sprintf("sine=frequency=1046.5:beep_factor=2:r=%d", sampleRate))
	default:
		return lavfi(fmt.Sprintf("anullsrc=channel_layout=stereo:sample_rate=%d", sampleRate))
	}
}

// videoEncoderArgs returns the codec and rate-control options. Each encoder
// needs its own combination; FFmpeg rejects the x264 style for VP9 and AV1.
func videoEncoderArgs(profile config.ProfileConfig, features Features) []string {
	kbps := profile.Video.BitrateLimitKbps
	if kbps <= 0 {
		kbps = 4000
	}
	k := func(n int) string { return fmt.Sprintf("%dk", n) }
	cbr := strings.EqualFold(profile.Video.BitrateMode, "CBR")

	var rate []string
	if cbr {
		rate = []string{"-b:v", k(kbps), "-minrate", k(kbps), "-maxrate", k(kbps), "-bufsize", k(kbps * 2)}
	} else {
		rate = []string{"-crf", "23", "-maxrate", k(kbps), "-bufsize", k(kbps * 2)}
	}

	switch strings.ToUpper(strings.TrimSpace(profile.Video.Codec)) {
	case "MJPEG", "JPEG":
		// JPEG has no rate control modes or GOP. RFC 2435 payloading needs the
		// standard Huffman tables.
		return []string{"-b:v", k(kbps), "-maxrate", k(kbps), "-bufsize", k(kbps * 2), "-c:v", "mjpeg", "-huffman", "default", "-pix_fmt", "yuvj420p"}
	case "H265", "HEVC":
		return append(rate, "-c:v", "libx265", "-preset", "ultrafast", "-tune", "zerolatency", "-x265-params", "bframes=0:no-scenecut=1:open-gop=0")
	case "VP9":
		if !cbr {
			rate = []string{"-b:v", k(kbps), "-maxrate", k(kbps * 3 / 2), "-bufsize", k(kbps * 2)}
		}
		// The VP9 RTP payload format is still a draft, hence "experimental".
		return append(rate, "-c:v", "libvpx-vp9", "-deadline", "realtime", "-cpu-used", "8", "-row-mt", "1", "-strict", "experimental")
	case "AV1":
		if features.AOMAV1 {
			if !cbr {
				rate = []string{"-crf", "30", "-b:v", k(kbps)}
			}
			return append(rate, "-c:v", "libaom-av1", "-usage", "realtime", "-cpu-used", "8", "-lag-in-frames", "0", "-row-mt", "1", "-strict", "experimental")
		}
		if cbr {
			rate = []string{"-b:v", k(kbps), "-svtav1-params", "rc=2:pred-struct=1"}
		} else {
			rate = []string{"-crf", "30", "-maxrate", k(kbps), "-bufsize", k(kbps * 2)}
		}
		// AV1 over RTP needs FFmpeg 8 or newer and is experimental there.
		return append(rate, "-c:v", "libsvtav1", "-preset", "12", "-strict", "experimental")
	default:
		return append(rate, "-c:v", "libx264", "-preset", "ultrafast", "-tune", "zerolatency", "-bf", "0", "-x264opts", "no-scenecut:bframes=0:force-cfr=1")
	}
}

func audioEncoderArgs(profile config.ProfileConfig) []string {
	bitrate := profile.Audio.BitrateKbps
	if bitrate <= 0 {
		bitrate = 128
	}
	sampleRate := profile.Audio.SampleRate
	if sampleRate <= 0 {
		sampleRate = 44100
	}
	switch strings.ToUpper(strings.TrimSpace(profile.Audio.Codec)) {
	case "G711A", "PCMA", "ALAW":
		return []string{"-c:a", "pcm_alaw", "-ar", "8000", "-ac", "1"}
	case "G711U", "PCMU", "MULAW":
		return []string{"-c:a", "pcm_mulaw", "-ar", "8000", "-ac", "1"}
	case "G726", "ADPCM_G726":
		return []string{"-c:a", "g726", "-b:a", "32k", "-ar", "8000", "-ac", "1"}
	default:
		return []string{"-c:a", "aac", "-b:a", fmt.Sprintf("%dk", bitrate), "-ar", fmt.Sprintf("%d", sampleRate)}
	}
}

// BuildFFmpegArgs generates the argument slice for FFmpeg based on profile
// configuration, including the default MJPEG preview side output.
func BuildFFmpegArgs(profile config.ProfileConfig, rtspPort int, httpPort ...int) []string {
	hPort := 8080
	if len(httpPort) > 0 && httpPort[0] > 0 {
		hPort = httpPort[0]
	}
	return BuildFFmpegArgsWith(profile, rtspPort, hPort, DefaultPreview())
}

// BuildFFmpegArgsWith is BuildFFmpegArgs with explicit ports, preview settings
// and optionally the current PTZ view.
func BuildFFmpegArgsWith(profile config.ProfileConfig, rtspPort, hPort int, preview PreviewOptions, views ...View) []string {
	if hPort <= 0 {
		hPort = 8080
	}
	var view View
	if len(views) > 0 {
		view = views[0]
	}

	// FFmpeg reads one interactive (PTZ) command per statistics period, which
	// defaults to half a second.
	args := []string{"-hide_banner", "-loglevel", "warning", "-nostats", "-stats_period", "0.1"}

	// 1. Video input. "nobuffer" delays file inputs by tens of seconds, so it
	// is only used for the generator.
	file := fileSource(profile)
	if file != "" {
		args = append(args, "-re", "-stream_loop", "-1", "-i", file)
	} else {
		args = append(args, "-fflags", "+genpts+nobuffer", "-re", "-f", "lavfi", "-i", generatorInput(profile))
	}

	// 2. Audio input. "source" keeps the media file's own audio track.
	audioMap := ""
	if profile.Audio.Enabled {
		if file != "" && strings.EqualFold(strings.TrimSpace(profile.Audio.Mode), "source") {
			audioMap = "0:a:0?"
		} else {
			args = append(args, audioInput(profile, hPort)...)
			audioMap = "1:a:0"
		}
	}

	// 3. Picture processing and stream selection.
	args = append(args, "-filter_complex", videoGraph(profile, file != "", view, preview), "-map", "[main]")
	if audioMap != "" {
		args = append(args, "-map", audioMap)
	}

	// 4. Video encoding & GOP
	gop := profile.Video.GopSize
	if gop <= 0 {
		gop = 30
	}
	if codec := strings.ToUpper(strings.TrimSpace(profile.Video.Codec)); codec != "MJPEG" && codec != "JPEG" {
		args = append(args, "-g", fmt.Sprintf("%d", gop), "-keyint_min", fmt.Sprintf("%d", gop), "-sc_threshold", "0")
	}
	args = append(args, videoEncoderArgs(profile, view.Features)...)

	// 5. Audio encoding
	if audioMap != "" {
		args = append(args, audioEncoderArgs(profile)...)
	} else {
		args = append(args, "-an")
	}

	// 6. Output format & URL with TCP interleaved buffer optimization.
	// -rtpflags skip_rtcp prevents FFmpeg from sending sender reports that would
	// conflict with the ones the RTSP server generates for readers.
	destURL := fmt.Sprintf("rtsp://127.0.0.1:%d/live/%s", rtspPort, profile.Token)
	args = append(args,
		"-rtsp_transport", "tcp",
		"-rtpflags", "skip_rtcp",
		"-buffer_size", "2048000",
		"-max_delay", "200000",
		"-f", "rtsp", destURL,
	)

	// 7. Optional MJPEG preview side output on stdout (video only, low rate).
	if preview.Enabled {
		args = append(args, previewArgs(preview)...)
	}

	return args
}

// previewArgs renders the second output that produces snapshot frames.
func previewArgs(p PreviewOptions) []string {
	fps := p.FPS
	if fps <= 0 {
		fps = 5
	}
	quality := p.Quality
	if quality <= 0 {
		quality = 5
	}
	return []string{
		"-map", "[preview]", "-an",
		"-r", fmt.Sprintf("%d", fps),
		// "-huffman default" forces the standard (ITU-T T.81 Annex K) Huffman
		// tables in every DHT segment. FFmpeg's mjpeg encoder otherwise emits
		// per-frame optimized tables, which some VMS/NVR decoders reject.
		"-c:v", "mjpeg", "-q:v", fmt.Sprintf("%d", quality), "-huffman", "default",
		"-pix_fmt", "yuvj420p",
		"-f", "mjpeg", "pipe:1",
	}
}
