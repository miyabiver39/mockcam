package supervisor

import (
	"fmt"
	"log"
	"os"
	"path/filepath"
	"strings"

	"mockcam/internal/config"
)

// Overlay carries the device-wide picture settings applied on top of a
// profile: ONVIF imaging settings and ONVIF-created OSDs.
type Overlay struct {
	Imaging config.ImagingSettings // the zero value means neutral
	OSDs    []OverlayText
}

// OverlayText is one OSD whose text is read from File, so that client-supplied
// text never becomes part of the FFmpeg filter graph.
type OverlayText struct {
	OSD  config.OSD
	File string
}

func (o Overlay) filters() []string {
	var out []string
	if im := o.Imaging; im != (config.ImagingSettings{}) {
		if im.Brightness != 50 || im.Contrast != 50 || im.ColorSaturation != 50 {
			out = append(out, fmt.Sprintf("eq=brightness=%.3f:contrast=%.3f:saturation=%.3f",
				(im.Brightness-50)/100, im.Contrast/50, im.ColorSaturation/50))
		}
		if im.Sharpness != 50 {
			out = append(out, fmt.Sprintf("unsharp=5:5:%.3f", (im.Sharpness-50)/50*1.5))
		}
	}
	stack := map[string]int{}
	for _, t := range o.OSDs {
		size := t.OSD.FontSize
		if size <= 0 {
			size = 28
		}
		offset := 60 + stack[t.OSD.Position]*(size+16)
		stack[t.OSD.Position]++
		var x, y string
		switch t.OSD.Position {
		case "UpperRight":
			x, y = "w-tw-20", fmt.Sprint(offset)
		case "LowerLeft":
			x, y = "20", fmt.Sprintf("h-th-%d", offset)
		case "LowerRight":
			x, y = "w-tw-20", fmt.Sprintf("h-th-%d", offset)
		case "Custom":
			x = fmt.Sprintf("(w-tw)*%.3f", (t.OSD.X+1)/2)
			y = fmt.Sprintf("(h-th)*%.3f", (1-t.OSD.Y)/2)
		default:
			x, y = "20", fmt.Sprint(offset)
		}
		expansion := "none"
		if t.OSD.TextType != "Plain" {
			expansion = "normal"
		}
		path := strings.ReplaceAll(filepath.ToSlash(t.File), ":", `\:`)
		out = append(out, fmt.Sprintf("drawtext=textfile='%s':expansion=%s:x=%s:y=%s:fontsize=%d:fontcolor=white:box=1:boxcolor=black@0.6:boxborderw=4",
			path, expansion, x, y, size))
	}
	return out
}

// osdContent is the textfile content for an OSD. Date and time types use
// drawtext's %{localtime} expansion.
func osdContent(o config.OSD) string {
	switch o.TextType {
	case "Date":
		return "%{localtime:%F}"
	case "Time":
		return "%{localtime:%T}"
	case "DateAndTime":
		return "%{localtime:%F} %{localtime:%T}"
	}
	return o.Text
}

// overlayFor builds the overlay of one profile and writes the OSD text files.
func (s *Supervisor) overlayFor(token string) Overlay {
	cfg := s.cfgMgr.Get()
	overlay := Overlay{Imaging: cfg.EffectiveImaging()}
	if len(cfg.ONVIF.OSDs) == 0 {
		return overlay
	}
	dir := filepath.Join(os.TempDir(), fmt.Sprintf("mockcam-osd-%d", os.Getpid()))
	if err := os.MkdirAll(dir, 0o700); err != nil {
		log.Printf("[supervisor] Cannot create OSD directory: %v", err)
		return overlay
	}
	for i, o := range cfg.ONVIF.OSDs {
		// OSDs attach to a video source configuration ("VSC_<token>").
		if o.VideoSource != "VSC_"+token {
			continue
		}
		file := filepath.Join(dir, fmt.Sprintf("%s-%d.txt", token, i))
		if err := os.WriteFile(file, []byte(osdContent(o)), 0o600); err != nil {
			log.Printf("[supervisor] Cannot write OSD text: %v", err)
			continue
		}
		overlay.OSDs = append(overlay.OSDs, OverlayText{OSD: o, File: file})
	}
	return overlay
}

// overlaySignature identifies the imaging and OSD settings baked into a picture.
func (s *Supervisor) overlaySignature() string {
	cfg := s.cfgMgr.Get()
	return fmt.Sprintf("%+v %+v", cfg.EffectiveImaging(), cfg.ONVIF.OSDs)
}
