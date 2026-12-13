package onvif

import (
	"net"
	"slices"
	"strconv"
	"strings"

	"mockcam/internal/config"
)

// The Set*Configuration logic shared by the Media and Media2 services.

func (s *Server) setConfigName(token, name string) error {
	if name == "" {
		return nil
	}
	return s.cfgMgr.UpdateONVIF(func(c *config.Config) {
		if c.ONVIF.ConfigNames == nil {
			c.ONVIF.ConfigNames = map[string]string{}
		}
		c.ONVIF.ConfigNames[token] = name
	})
}

func (s *Server) setMulticast(token string, m *node) error {
	if m == nil {
		return nil
	}
	current := multicastOf(s.cfgMgr.Get(), token)
	if addr := m.str("Address", "IPv4Address"); addr != "" && addr != "0.0.0.0" {
		if ip := net.ParseIP(addr); ip == nil || !ip.IsMulticast() {
			return invalidConfig("Not a multicast address: " + addr)
		}
		current.Address = addr
	}
	if port, ok := m.num("Port"); ok && port != 0 {
		if port < 1024 || port > 65528 {
			return invalidConfig("Multicast port out of range")
		}
		current.Port = int(port)
	}
	if ttl, ok := m.num("TTL"); ok && ttl >= 0 && ttl <= 255 {
		current.TTL = int(ttl)
	}
	return s.cfgMgr.UpdateONVIF(func(c *config.Config) {
		if c.ONVIF.Multicast == nil {
			c.ONVIF.Multicast = map[string]config.Multicast{}
		}
		c.ONVIF.Multicast[token] = current
	})
}

// setSourceConfiguration accepts a video or audio source configuration. The
// sources are fixed, so only the name can actually change.
func (s *Server) setSourceConfiguration(kind string, c *node) error {
	cfg := s.cfgMgr.Get()
	token := c.attr("token")
	p, ok := cfg.ConfigOwner(configPrefixes[kind], token)
	if !ok {
		return noConfig(token)
	}
	want := audioSourceToken
	if kind == "VideoSource" {
		want = videoSourceToken
		if b := c.child("Bounds"); b != nil {
			if b.attr("width") != strconv.Itoa(p.Video.Resolution.Width) || b.attr("height") != strconv.Itoa(p.Video.Resolution.Height) {
				return invalidConfig("Bounds must match the video source")
			}
		}
	}
	if st := c.str("SourceToken"); st != "" && st != want {
		return invalidConfig("Unknown source token: " + st)
	}
	if err := s.setConfigName(token, c.str("Name")); err != nil {
		return err
	}
	s.configurationChanged(kind, token)
	return nil
}

type videoChange struct {
	token, name, encoding, gov, fps, bitrate, width, height, quality, constant string
	multicast                                                                  *node
}

func (s *Server) setVideoEncoder(v videoChange) error {
	cfg := s.cfgMgr.Get()
	p, ok := cfg.ConfigOwner("VEC_", v.token)
	if !ok {
		return noConfig(v.token)
	}
	updated := p
	if v.encoding != "" {
		enc := strings.ToUpper(v.encoding)
		if !slices.Contains(videoEncodings, enc) {
			return invalidConfig("Unsupported encoding: " + v.encoding)
		}
		if enc != onvifVideoEncoding(p.Video.Codec) {
			updated.Video.Codec = map[string]string{"H264": "H264", "H265": "H265", "JPEG": "MJPEG"}[enc]
		}
	}
	for _, f := range []struct {
		value  string
		lo, hi int
		dst    *int
	}{
		{v.gov, 1, 300, &updated.Video.GopSize},
		{v.fps, 1, 60, &updated.Video.Framerate},
		{v.bitrate, 64, 100000, &updated.Video.BitrateLimitKbps},
		{v.width, 16, 7680, &updated.Video.Resolution.Width},
		{v.height, 16, 4320, &updated.Video.Resolution.Height},
	} {
		if f.value == "" {
			continue
		}
		n, err := strconv.ParseFloat(f.value, 64)
		if err != nil || !(n >= float64(f.lo) && n <= float64(f.hi)) {
			return invalidConfig("Value out of range: " + f.value)
		}
		*f.dst = int(n)
	}
	if updated.Video.Resolution != p.Video.Resolution &&
		!slices.Contains(resolutionsFor(p, onvifVideoEncoding(updated.Video.Codec)), updated.Video.Resolution) {
		return invalidConfig("Resolution is not one of the available options")
	}
	if v.quality != "" {
		q, err := strconv.ParseFloat(v.quality, 64)
		if err != nil || !(q >= 0 && q <= 100) {
			return invalidConfig("Quality out of range")
		}
		updated.Video.Quality = q
	}
	if v.constant != "" {
		updated.Video.BitrateMode = "VBR"
		if v.constant == "true" || v.constant == "1" {
			updated.Video.BitrateMode = "CBR"
		}
	}
	if err := config.ValidateProfile(updated); err != nil {
		return invalidConfig(err.Error())
	}
	if err := s.setMulticast(v.token, v.multicast); err != nil {
		return err
	}
	if err := s.setConfigName(v.token, v.name); err != nil {
		return err
	}
	if updated != p {
		if err := s.backend.UpdateStreamProfile(updated); err != nil {
			return invalidConfig(err.Error())
		}
	}
	s.configurationChanged("VideoEncoder", v.token)
	return nil
}

func (s *Server) setAudioEncoder(token, name, encoding, bitrate, rate string, multicast *node) error {
	cfg := s.cfgMgr.Get()
	p, ok := cfg.ConfigOwner("AEC_", token)
	if !ok {
		return noConfig(token)
	}
	updated := p
	if encoding != "" {
		codec, ok := audioCodecName(encoding)
		if !ok {
			return invalidConfig("Unsupported encoding: " + encoding)
		}
		// Media ver10 reports both G.711 laws as "G711", so writing that name
		// back must not turn A-law into µ-law.
		current := audio2Encoding(p.Audio.Codec)
		sameLaw := strings.EqualFold(encoding, "G711") && current == "PCMA"
		if current != audio2Encoding(codec) && !sameLaw {
			updated.Audio.Codec = codec
		}
	}
	// G.711 and G.726 have fixed rates; only AAC is adjustable.
	if audio2Encoding(updated.Audio.Codec) == "MP4A-LATM" {
		if v, err := strconv.Atoi(bitrate); err == nil && v > 0 {
			if v > 1024 {
				return invalidConfig("Bitrate out of range")
			}
			updated.Audio.BitrateKbps = v
		}
		if v, err := strconv.Atoi(rate); err == nil && v > 0 {
			hz := map[int]int{16: 16000, 32: 32000, 44: 44100, 48: 48000}[v]
			if hz == 0 {
				return invalidConfig("Unsupported sample rate")
			}
			updated.Audio.SampleRate = hz
		}
	}
	if err := s.setMulticast(token, multicast); err != nil {
		return err
	}
	if err := s.setConfigName(token, name); err != nil {
		return err
	}
	if updated != p {
		if err := s.backend.UpdateStreamProfile(updated); err != nil {
			return invalidConfig(err.Error())
		}
	}
	s.configurationChanged("AudioEncoder", token)
	return nil
}

func (s *Server) setMetadata(c *node) error {
	if token := c.attr("token"); token != config.MetadataConfigToken {
		return noConfig(token)
	}
	m := config.MetadataConfig{
		PTZStatus:   c.boolean("PTZStatus", "Status"),
		PTZPosition: c.boolean("PTZStatus", "Position"),
		Events:      c.has("Events"),
		TopicFilter: c.str("Events", "Filter", "TopicExpression"),
	}
	if err := s.setMulticast(config.MetadataConfigToken, c.child("Multicast")); err != nil {
		return err
	}
	if err := s.setConfigName(config.MetadataConfigToken, c.str("Name")); err != nil {
		return err
	}
	if err := s.cfgMgr.UpdateONVIF(func(cfg *config.Config) { cfg.ONVIF.Metadata = &m }); err != nil {
		return err
	}
	s.configurationChanged("Metadata", config.MetadataConfigToken)
	return nil
}
