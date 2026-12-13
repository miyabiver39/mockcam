package onvif

import (
	"fmt"
	"slices"
	"strconv"
	"strings"

	"mockcam/internal/config"
	"mockcam/internal/events"
)

const (
	// NamespaceMedia2WSDL is the ONVIF Media2 service namespace.
	NamespaceMedia2WSDL = "http://www.onvif.org/ver20/media/wsdl"

	maxProfiles = 32
	maxOSDs     = 8
)

// Standard resolutions offered in the encoder options.
var standardResolutions = []config.Resolution{
	{Width: 320, Height: 240}, {Width: 640, Height: 360}, {Width: 640, Height: 480},
	{Width: 1280, Height: 720}, {Width: 1920, Height: 1080}, {Width: 2560, Height: 1440}, {Width: 3840, Height: 2160},
}

// Configuration kinds: Media2 type name and token prefix.
var configPrefixes = map[string]string{
	"VideoSource": "VSC_", "VideoEncoder": "VEC_", "AudioSource": "ASC_", "AudioEncoder": "AEC_",
}

var profileKinds = []string{"VideoSource", "AudioSource", "VideoEncoder", "AudioEncoder", "PTZ", "Metadata"}

func profileField(m *config.MediaProfile, kind string) *string {
	switch kind {
	case "VideoSource":
		return &m.VideoSource
	case "VideoEncoder":
		return &m.VideoEncoder
	case "AudioSource":
		return &m.AudioSource
	case "AudioEncoder":
		return &m.AudioEncoder
	case "Metadata":
		return &m.Metadata
	case "PTZ":
		return &m.PTZ
	}
	return nil
}

func useCount(cfg config.Config, kind, token string) int {
	n := 0
	for _, m := range cfg.MediaProfiles() {
		if f := profileField(&m, kind); f != nil && *f == token {
			n++
		}
	}
	return n
}

func configName(cfg config.Config, token, fallback string) string {
	if n := cfg.ONVIF.ConfigNames[token]; n != "" {
		return n
	}
	return fallback
}

func multicastOf(cfg config.Config, token string) config.Multicast {
	if m, ok := cfg.ONVIF.Multicast[token]; ok {
		return m
	}
	// A stable per-configuration default in the administratively scoped range.
	n := 0
	for _, c := range token {
		n = (n*31 + int(c)) % 250
	}
	return config.Multicast{Address: fmt.Sprintf("239.0.65.%d", n+1), Port: 40000 + 2*n, TTL: 1}
}

func multicastXML(cfg config.Config, token string) string {
	m := multicastOf(cfg, token)
	return fmt.Sprintf(`<tt:Multicast><tt:Address><tt:Type>IPv4</tt:Type><tt:IPv4Address>%s</tt:IPv4Address></tt:Address><tt:Port>%d</tt:Port><tt:TTL>%d</tt:TTL><tt:AutoStart>false</tt:AutoStart></tt:Multicast>`,
		xmlEscape(m.Address), m.Port, m.TTL)
}

// audio2Encoding maps a codec to the Media2 (MIME) encoding name.
func audio2Encoding(codec string) string {
	switch strings.ToUpper(codec) {
	case "G711U", "PCMU", "MULAW", "G711":
		return "PCMU"
	case "G711A", "PCMA", "ALAW":
		return "PCMA"
	case "G726", "ADPCM_G726":
		return "G726"
	}
	return "MP4A-LATM"
}

// audioCodecName is the inverse of audio2Encoding and the Media1 names.
func audioCodecName(encoding string) (string, bool) {
	switch strings.ToUpper(encoding) {
	case "PCMU", "G711":
		return "G711U", true
	case "PCMA":
		return "G711A", true
	case "G726":
		return "G726", true
	case "MP4A-LATM", "MPEG4-GENERIC", "AAC":
		return "AAC", true
	}
	return "", false
}

// audioParams returns the effective bitrate (kbps) and sample rate (kHz).
func audioParams(a config.AudioConfig) (kbps, khz int) {
	switch audio2Encoding(a.Codec) {
	case "PCMU", "PCMA":
		return 64, 8
	case "G726":
		return 32, 8
	}
	kbps, rate := a.BitrateKbps, a.SampleRate
	if kbps <= 0 {
		kbps = 128
	}
	if rate <= 0 {
		rate = 44100
	}
	return kbps, rate / 1000
}

// renderConfig2 renders one configuration of the given kind with element name
// elem. It returns "" when the token does not exist.
func renderConfig2(cfg config.Config, kind, elem, token string) string {
	switch kind {
	case "PTZ":
		if token != config.PTZConfigToken || !cfg.PTZ.Enabled {
			return ""
		}
		return renderPTZConfiguration(cfg, elem)
	case "Metadata":
		if token != config.MetadataConfigToken {
			return ""
		}
		return renderMetadataConfiguration(cfg, elem)
	}
	p, ok := cfg.ConfigOwner(configPrefixes[kind], token)
	if !ok {
		return ""
	}
	uses := useCount(cfg, kind, token)
	switch kind {
	case "VideoSource":
		return fmt.Sprintf(`<%[1]s token="%[2]s"><tt:Name>%[3]s</tt:Name><tt:UseCount>%[4]d</tt:UseCount><tt:SourceToken>%[5]s</tt:SourceToken><tt:Bounds x="0" y="0" width="%[6]d" height="%[7]d"/></%[1]s>`,
			elem, token, xmlEscape(configName(cfg, token, "VideoSourceConfig_"+p.Token)), uses, videoSourceToken,
			p.Video.Resolution.Width, p.Video.Resolution.Height)
	case "VideoEncoder":
		encoding := onvifVideoEncoding(p.Video.Codec)
		attrs := ""
		switch encoding {
		case "H264":
			attrs = fmt.Sprintf(` GovLength="%d" Profile="Baseline"`, p.Video.GopSize)
		case "H265":
			attrs = fmt.Sprintf(` GovLength="%d" Profile="Main"`, p.Video.GopSize)
		}
		cbr := strings.EqualFold(p.Video.BitrateMode, "CBR")
		return fmt.Sprintf(`<%[1]s token="%[2]s"%[3]s><tt:Name>%[4]s</tt:Name><tt:UseCount>%[5]d</tt:UseCount><tt:Encoding>%[6]s</tt:Encoding><tt:Resolution><tt:Width>%[7]d</tt:Width><tt:Height>%[8]d</tt:Height></tt:Resolution><tt:RateControl ConstantBitRate="%[9]t"><tt:FrameRateLimit>%[10]d</tt:FrameRateLimit><tt:BitrateLimit>%[11]d</tt:BitrateLimit></tt:RateControl>%[12]s<tt:Quality>%.1[13]f</tt:Quality></%[1]s>`,
			elem, token, attrs, xmlEscape(configName(cfg, token, "VideoEncoderConfig_"+p.Token)), uses, encoding,
			p.Video.Resolution.Width, p.Video.Resolution.Height, cbr, p.Video.Framerate, p.Video.BitrateLimitKbps,
			multicastXML(cfg, token), p.Video.Quality)
	case "AudioSource":
		return fmt.Sprintf(`<%[1]s token="%[2]s"><tt:Name>%[3]s</tt:Name><tt:UseCount>%[4]d</tt:UseCount><tt:SourceToken>%[5]s</tt:SourceToken></%[1]s>`,
			elem, token, xmlEscape(configName(cfg, token, "AudioSourceConfig_"+p.Token)), uses, audioSourceToken)
	case "AudioEncoder":
		kbps, khz := audioParams(p.Audio)
		return fmt.Sprintf(`<%[1]s token="%[2]s"><tt:Name>%[3]s</tt:Name><tt:UseCount>%[4]d</tt:UseCount><tt:Encoding>%[5]s</tt:Encoding>%[6]s<tt:Bitrate>%[7]d</tt:Bitrate><tt:SampleRate>%[8]d</tt:SampleRate></%[1]s>`,
			elem, token, xmlEscape(configName(cfg, token, "AudioEncoderConfig_"+p.Token)), uses, audio2Encoding(p.Audio.Codec),
			multicastXML(cfg, token), kbps, khz)
	}
	return ""
}

func renderMetadataConfiguration(cfg config.Config, elem string) string {
	m := cfg.EffectiveMetadata()
	var b strings.Builder
	fmt.Fprintf(&b, `<%s token="%s"><tt:Name>%s</tt:Name><tt:UseCount>%d</tt:UseCount>`, elem, config.MetadataConfigToken,
		xmlEscape(configName(cfg, config.MetadataConfigToken, "MetadataConfig")), useCount(cfg, "Metadata", config.MetadataConfigToken))
	if m.PTZStatus || m.PTZPosition {
		fmt.Fprintf(&b, `<tt:PTZStatus><tt:Status>%t</tt:Status><tt:Position>%t</tt:Position></tt:PTZStatus>`, m.PTZStatus, m.PTZPosition)
	}
	if m.Events {
		if m.TopicFilter != "" {
			fmt.Fprintf(&b, `<tt:Events><tt:Filter><wsnt:TopicExpression xmlns:wsnt="%s" xmlns:tns1="%s" Dialect="%s">%s</wsnt:TopicExpression></tt:Filter></tt:Events>`,
				nsWSNT, nsTopics, dialectConcreteSet, xmlEscape(m.TopicFilter))
		} else {
			b.WriteString(`<tt:Events/>`)
		}
	}
	b.WriteString(`<tt:Analytics>false</tt:Analytics>`)
	b.WriteString(multicastXML(cfg, config.MetadataConfigToken))
	fmt.Fprintf(&b, `<tt:SessionTimeout>PT60S</tt:SessionTimeout></%s>`, elem)
	return b.String()
}

// configTokens lists the configuration tokens of one kind.
func configTokens(cfg config.Config, kind string) []string {
	switch kind {
	case "PTZ":
		if cfg.PTZ.Enabled {
			return []string{config.PTZConfigToken}
		}
		return nil
	case "Metadata":
		return []string{config.MetadataConfigToken}
	}
	var out []string
	for _, p := range cfg.Profiles {
		if _, ok := cfg.ConfigOwner(configPrefixes[kind], configPrefixes[kind]+p.Token); ok {
			out = append(out, configPrefixes[kind]+p.Token)
		}
	}
	return out
}

func noConfig(token string) error {
	return senderFault("ter:InvalidArgVal/ter:NoConfig", "The requested configuration does not exist: "+token)
}

func noProfile(token string) error {
	return senderFault("ter:InvalidArgVal/ter:NoProfile", "The requested profile token does not exist: "+token)
}

func invalidConfig(reason string) error {
	return senderFault("ter:InvalidArgVal/ter:ConfigModify", reason)
}

func response2(action, inner string) string {
	return fmt.Sprintf(`<tr2:%[1]sResponse xmlns:tr2="%[2]s">%[3]s</tr2:%[1]sResponse>`, action, NamespaceMedia2WSDL, inner)
}

// media2 handles one Media2 operation. ok is false for unknown actions.
func (s *Server) media2(action string, req *node, host string) (resp string, ok bool, err error) {
	cfg := s.cfgMgr.Get()

	// Get<Kind>Configurations
	if kind, isGet := strings.CutPrefix(action, "Get"); isGet {
		if kind, isGet = strings.CutSuffix(kind, "Configurations"); isGet {
			switch kind {
			case "VideoSource", "VideoEncoder", "AudioSource", "AudioEncoder", "Metadata":
				if pt := req.str("ProfileToken"); pt != "" {
					if _, exists := cfg.MediaProfile(pt); !exists {
						return "", true, noProfile(pt)
					}
				}
				var b strings.Builder
				want := req.str("ConfigurationToken")
				found := false
				for _, token := range configTokens(cfg, kind) {
					if want == "" || want == token {
						found = true
						b.WriteString(renderConfig2(cfg, kind, "tr2:Configurations", token))
					}
				}
				if want != "" && !found {
					return "", true, noConfig(want)
				}
				return response2(action, b.String()), true, nil
			case "AudioOutput", "AudioDecoder":
				return response2(action, ""), true, nil
			}
		}
	}

	switch action {
	case "GetServiceCapabilities":
		return response2(action, media2Capabilities(cfg)), true, nil
	case "GetProfiles":
		resp, err = s.getProfiles2(cfg, req)
	case "CreateProfile":
		var m config.MediaProfile
		m, err = s.createProfile(cfg, req.str("Name"), "", req.all("Configuration"))
		resp = response2(action, "<tr2:Token>"+xmlEscape(m.Token)+"</tr2:Token>")
	case "AddConfiguration":
		err = s.changeProfile(req.str("ProfileToken"), req.str("Name"), req.all("Configuration"), true)
		resp = response2(action, "")
	case "RemoveConfiguration":
		err = s.changeProfile(req.str("ProfileToken"), "", req.all("Configuration"), false)
		resp = response2(action, "")
	case "DeleteProfile":
		err = s.deleteProfile(req.str("Token"))
		resp = response2(action, "")
	case "GetVideoSourceConfigurationOptions":
		var inner, attrs string
		inner, attrs, err = videoSourceOptions(cfg, req)
		resp = response2(action, "<tr2:Options"+attrs+">"+inner+"</tr2:Options>")
	case "GetVideoEncoderConfigurationOptions":
		resp, err = encoderOptions2(cfg, req)
	case "GetAudioSourceConfigurationOptions":
		resp = response2(action, `<tr2:Options><tt:InputTokensAvailable>`+audioSourceToken+`</tt:InputTokensAvailable></tr2:Options>`)
	case "GetAudioEncoderConfigurationOptions":
		var b strings.Builder
		for _, o := range audioOptions {
			fmt.Fprintf(&b, `<tr2:Options><tt:Encoding>%s</tt:Encoding><tt:BitrateList>%s</tt:BitrateList><tt:SampleRateList>%s</tt:SampleRateList></tr2:Options>`,
				o.encoding, items(o.bitrates), items(o.rates))
		}
		resp = response2(action, b.String())
	case "GetMetadataConfigurationOptions":
		resp = response2(action, `<tr2:Options><tt:PTZStatusFilterOptions><tt:PanTiltStatusSupported>true</tt:PanTiltStatusSupported><tt:ZoomStatusSupported>true</tt:ZoomStatusSupported><tt:PanTiltPositionSupported>true</tt:PanTiltPositionSupported><tt:ZoomPositionSupported>true</tt:ZoomPositionSupported></tt:PTZStatusFilterOptions></tr2:Options>`)
	case "SetVideoSourceConfiguration", "SetAudioSourceConfiguration":
		kind := strings.TrimSuffix(strings.TrimPrefix(action, "Set"), "Configuration")
		err = s.setSourceConfiguration(kind, req.child("Configuration"))
		resp = response2(action, "")
	case "SetVideoEncoderConfiguration":
		c := req.child("Configuration")
		err = s.setVideoEncoder(videoChange{
			token: c.attr("token"), name: c.str("Name"), encoding: c.str("Encoding"),
			gov: c.attr("GovLength"), multicast: c.child("Multicast"),
			fps: c.str("RateControl", "FrameRateLimit"), bitrate: c.str("RateControl", "BitrateLimit"),
			width: c.str("Resolution", "Width"), height: c.str("Resolution", "Height"),
			quality: c.str("Quality"), constant: c.child("RateControl").attr("ConstantBitRate"),
		})
		resp = response2(action, "")
	case "SetAudioEncoderConfiguration":
		c := req.child("Configuration")
		err = s.setAudioEncoder(c.attr("token"), c.str("Name"), c.str("Encoding"), c.str("Bitrate"), c.str("SampleRate"), c.child("Multicast"))
		resp = response2(action, "")
	case "SetMetadataConfiguration":
		err = s.setMetadata(req.child("Configuration"))
		resp = response2(action, "")
	case "GetVideoEncoderInstances":
		token := req.str("ConfigurationToken")
		if _, exists := cfg.ConfigOwner("VSC_", token); !exists {
			return "", true, noConfig(token)
		}
		counts := map[string]int{}
		for _, p := range cfg.Profiles {
			counts[onvifVideoEncoding(p.Video.Codec)]++
		}
		var b strings.Builder
		for _, enc := range videoEncodings {
			if counts[enc] > 0 {
				fmt.Fprintf(&b, `<tr2:Codec><tr2:Encoding>%s</tr2:Encoding><tr2:Number>%d</tr2:Number></tr2:Codec>`, enc, counts[enc])
			}
		}
		resp = response2(action, fmt.Sprintf(`<tr2:Info>%s<tr2:Total>%d</tr2:Total></tr2:Info>`, b.String(), len(cfg.Profiles)))
	case "GetStreamUri":
		m, exists := cfg.MediaProfile(req.str("ProfileToken"))
		if !exists {
			return "", true, noProfile(req.str("ProfileToken"))
		}
		scheme := "rtsp"
		switch req.str("Protocol") {
		case "RtspOverHttp":
			scheme = "http" // tunnelled on the RTSP port
		case "RtspsUnicast", "RtspsMulticast", "RTSPS":
			return "", true, senderFault("ter:InvalidArgVal/ter:InvalidStreamSetup", "RTSPS is not supported")
		}
		resp = response2(action, "<tr2:Uri>"+xmlEscape(fmt.Sprintf("%s://%s:%d/live/%s", scheme, host, config.PublicRTSPPort(cfg.Server), m.Token))+"</tr2:Uri>")
	case "GetSnapshotUri":
		var uri string
		uri, err = snapshotURI(cfg, req.str("ProfileToken"), host)
		resp = response2(action, "<tr2:Uri>"+xmlEscape(uri)+"</tr2:Uri>")
	case "SetSynchronizationPoint":
		err = s.syncPoint(req.str("ProfileToken"))
		resp = response2(action, "")
	case "StartMulticastStreaming", "StopMulticastStreaming":
		err = s.multicast(req.str("ProfileToken"), action == "StartMulticastStreaming")
		resp = response2(action, "")
	case "GetOSDs", "CreateOSD", "SetOSD", "DeleteOSD", "GetOSDOptions":
		resp, err = s.osd(cfg, action, req)
	default:
		return "", false, nil
	}
	return resp, true, err
}

// multicastAdvertised reports whether clients may ask for RTP multicast, which
// needs the UDP transport (MOCKCAM_RTP_PORT=0 turns it off).
func multicastAdvertised(cfg config.Config) bool { return config.RTPPort(cfg.Server) > 0 }

func media2Capabilities(cfg config.Config) string {
	return fmt.Sprintf(`<tr2:Capabilities SnapshotUri="true" Rotation="false" VideoSourceMode="false" OSD="true" Mask="false"><tr2:ProfileCapabilities MaximumNumberOfProfiles="%d" ConfigurationsSupported="VideoSource VideoEncoder AudioSource AudioEncoder Metadata PTZ"/><tr2:StreamingCapabilities RTSPStreaming="true" RTPMulticast="%t" RTP_RTSP_TCP="true" NonAggregateControl="false" AutoStartMulticast="false"/></tr2:Capabilities>`, maxProfiles, multicastAdvertised(cfg))
}

func snapshotURI(cfg config.Config, token, host string) (string, error) {
	m, ok := cfg.MediaProfile(token)
	if !ok {
		return "", noProfile(token)
	}
	src := strings.TrimPrefix(m.VideoEncoder, "VEC_")
	if src == "" {
		return "", senderFault("ter:Action/ter:IncompleteConfiguration", "The profile has no video encoder configuration")
	}
	return fmt.Sprintf("http://%s:%d/api/snapshot/%s", host, config.PublicHTTPPort(cfg.Server), src), nil
}

func (s *Server) syncPoint(token string) error {
	m, ok := s.cfgMgr.Get().MediaProfile(token)
	if !ok {
		return noProfile(token)
	}
	if m.Metadata != "" {
		s.sendMetadataSnapshot()
	}
	if src := strings.TrimPrefix(m.VideoEncoder, "VEC_"); src != "" {
		return s.backend.SyncPoint(src)
	}
	return nil
}

func (s *Server) multicast(token string, start bool) error {
	cfg := s.cfgMgr.Get()
	m, ok := cfg.MediaProfile(token)
	if !ok {
		return noProfile(token)
	}
	if !start {
		return s.backend.SetMulticast(token, "", 0)
	}
	configToken := m.VideoEncoder
	if configToken == "" {
		configToken = m.Metadata
	}
	dest := multicastOf(cfg, configToken)
	if err := s.backend.SetMulticast(token, dest.Address, dest.Port); err != nil {
		return senderFault("ter:InvalidArgVal/ter:InvalidMulticastSettings", err.Error())
	}
	return nil
}

func (s *Server) getProfiles2(cfg config.Config, req *node) (string, error) {
	want := req.str("Token")
	types := req.strs("Type")
	var b strings.Builder
	found := false
	for _, m := range cfg.MediaProfiles() {
		if want != "" && m.Token != want {
			continue
		}
		found = true
		fmt.Fprintf(&b, `<tr2:Profiles token="%s" fixed="%t"><tr2:Name>%s</tr2:Name>`, xmlEscape(m.Token), m.Fixed, xmlEscape(m.Name))
		if len(types) > 0 {
			b.WriteString("<tr2:Configurations>")
			for _, kind := range profileKinds {
				if slices.Contains(types, "All") || slices.Contains(types, kind) {
					if token := *profileField(&m, kind); token != "" {
						b.WriteString(renderConfig2(cfg, kind, "tr2:"+kind, token))
					}
				}
			}
			b.WriteString("</tr2:Configurations>")
		}
		b.WriteString("</tr2:Profiles>")
	}
	if want != "" && !found {
		return "", noProfile(want)
	}
	return response2("GetProfiles", b.String()), nil
}

// createProfile adds an empty (or pre-filled) client profile. An empty token
// is generated.
func (s *Server) createProfile(cfg config.Config, name, token string, configs []*node) (config.MediaProfile, error) {
	if len(cfg.MediaProfiles()) >= maxProfiles {
		return config.MediaProfile{}, senderFault("ter:Action/ter:MaxNVTProfiles", "The maximum number of profiles has been reached")
	}
	used := func(t string) bool {
		_, ok := cfg.MediaProfile(t)
		return ok
	}
	if token != "" && used(token) {
		return config.MediaProfile{}, senderFault("ter:InvalidArgVal/ter:ProfileExists", "A profile with this token already exists")
	}
	for i := 1; token == ""; i++ {
		if t := "ONVIFProfile_" + strconv.Itoa(i); !used(t) {
			token = t
		}
	}
	if !config.ValidToken(token) {
		return config.MediaProfile{}, senderFault("ter:InvalidArgVal", "Invalid profile token")
	}
	m := config.MediaProfile{Token: token, Name: name}
	if err := applyConfigurations(cfg, &m, configs, true); err != nil {
		return config.MediaProfile{}, err
	}
	if err := s.cfgMgr.SetMediaProfile(m); err != nil {
		return config.MediaProfile{}, err
	}
	s.profileChanged(m.Token)
	return m, nil
}

// applyConfigurations adds or removes {Type, Token} references.
func applyConfigurations(cfg config.Config, m *config.MediaProfile, configs []*node, add bool) error {
	for _, c := range configs {
		kind, token := c.str("Type"), c.str("Token")
		kinds := []string{kind}
		if kind == "All" && !add {
			kinds = profileKinds
		}
		for _, kind := range kinds {
			field := profileField(m, kind)
			if field == nil {
				return senderFault("ter:ActionNotSupported", "Unsupported configuration type: "+kind)
			}
			if !add {
				*field = ""
				continue
			}
			available := configTokens(cfg, kind)
			t := token
			if t == "" && len(available) > 0 {
				t = available[0]
			}
			if !slices.Contains(available, t) {
				return noConfig(t)
			}
			*field = t
		}
	}
	return nil
}

func (s *Server) changeProfile(token, name string, configs []*node, add bool) error {
	cfg := s.cfgMgr.Get()
	m, ok := cfg.MediaProfile(token)
	if !ok {
		return noProfile(token)
	}
	if name != "" && !m.Fixed {
		m.Name = name
	}
	if err := applyConfigurations(cfg, &m, configs, add); err != nil {
		return err
	}
	if err := s.cfgMgr.SetMediaProfile(m); err != nil {
		return err
	}
	s.profileChanged(token)
	return nil
}

func (s *Server) deleteProfile(token string) error {
	cfg := s.cfgMgr.Get()
	m, ok := cfg.MediaProfile(token)
	if !ok {
		return noProfile(token)
	}
	if m.Fixed {
		return senderFault("ter:Action/ter:DeletionOfFixedProfile", "Fixed profiles cannot be deleted")
	}
	_ = s.backend.SetMulticast(token, "", 0)
	if err := s.cfgMgr.UpdateONVIF(func(c *config.Config) {
		c.ONVIF.Profiles = slices.DeleteFunc(c.ONVIF.Profiles, func(p config.MediaProfile) bool { return p.Token == token })
	}); err != nil {
		return err
	}
	s.profileChanged(token)
	return nil
}

func (s *Server) profileChanged(token string) {
	s.backend.RefreshStreams()
	s.events.Publish(events.Message{Topic: events.TopicProfileChanged, Data: []events.Item{{Name: "Token", Value: token}}})
}

func (s *Server) configurationChanged(kind, token string) {
	s.backend.RefreshStreams()
	s.events.Publish(events.Message{Topic: events.TopicConfigurationChanged,
		Data: []events.Item{{Name: "Token", Value: token}, {Name: "Type", Value: kind}}})
}

// videoSourceOptions returns the body and attributes of the Options element.
func videoSourceOptions(cfg config.Config, req *node) (inner, attrs string, err error) {
	p, err := optionsOwner(cfg, req, "VSC_", "VideoSource")
	if err != nil {
		return "", "", err
	}
	w, h := p.Video.Resolution.Width, p.Video.Resolution.Height
	inner = fmt.Sprintf(`<tt:BoundsRange><tt:XRange><tt:Min>0</tt:Min><tt:Max>0</tt:Max></tt:XRange><tt:YRange><tt:Min>0</tt:Min><tt:Max>0</tt:Max></tt:YRange><tt:WidthRange><tt:Min>%[1]d</tt:Min><tt:Max>%[1]d</tt:Max></tt:WidthRange><tt:HeightRange><tt:Min>%[2]d</tt:Min><tt:Max>%[2]d</tt:Max></tt:HeightRange></tt:BoundsRange><tt:VideoSourceTokensAvailable>%[3]s</tt:VideoSourceTokensAvailable>`, w, h, videoSourceToken)
	return inner, fmt.Sprintf(` MaximumNumberOfProfiles="%d"`, maxProfiles), nil
}

// resolutionsFor lists the resolutions selectable for a stream profile.
func resolutionsFor(p config.ProfileConfig, encoding string) []config.Resolution {
	out := slices.Clone(standardResolutions)
	if !slices.Contains(out, p.Video.Resolution) {
		out = append(out, p.Video.Resolution)
	}
	if encoding == "JPEG" {
		out = slices.DeleteFunc(out, func(r config.Resolution) bool {
			return r.Width > 2040 || r.Height > 2040 || r.Width%8 != 0 || r.Height%8 != 0
		})
	}
	return out
}

var videoEncodings = []string{"JPEG", "H264", "H265"}

// optionsOwner finds the stream profile addressed by an *Options request.
func optionsOwner(cfg config.Config, req *node, prefix, kind string) (config.ProfileConfig, error) {
	token := req.str("ConfigurationToken")
	if token == "" {
		if pt := req.str("ProfileToken"); pt != "" {
			m, ok := cfg.MediaProfile(pt)
			if !ok {
				return config.ProfileConfig{}, noProfile(pt)
			}
			token = *profileField(&m, kind)
		}
	}
	if token == "" && len(cfg.Profiles) > 0 {
		return cfg.Profiles[0], nil
	}
	p, ok := cfg.ConfigOwner(prefix, token)
	if !ok {
		return config.ProfileConfig{}, noConfig(token)
	}
	return p, nil
}

func encoderOptions2(cfg config.Config, req *node) (string, error) {
	p, err := optionsOwner(cfg, req, "VEC_", "VideoEncoder")
	if err != nil {
		return "", err
	}
	var b strings.Builder
	for _, enc := range videoEncodings {
		attrs := ` FrameRatesSupported="60 30 25 20 15 10 5 1" ConstantBitRateSupported="true"`
		switch enc {
		case "H264":
			attrs += ` GovLengthRange="1 300" ProfilesSupported="Baseline"`
		case "H265":
			attrs += ` GovLengthRange="1 300" ProfilesSupported="Main"`
		}
		fmt.Fprintf(&b, `<tr2:Options%s><tt:Encoding>%s</tt:Encoding><tt:QualityRange><tt:Min>0</tt:Min><tt:Max>100</tt:Max></tt:QualityRange>`, attrs, enc)
		for _, r := range resolutionsFor(p, enc) {
			fmt.Fprintf(&b, `<tt:ResolutionsAvailable><tt:Width>%d</tt:Width><tt:Height>%d</tt:Height></tt:ResolutionsAvailable>`, r.Width, r.Height)
		}
		b.WriteString(`<tt:BitrateRange><tt:Min>64</tt:Min><tt:Max>100000</tt:Max></tt:BitrateRange></tr2:Options>`)
	}
	return response2("GetVideoEncoderConfigurationOptions", b.String()), nil
}

var audioOptions = []struct {
	encoding        string
	bitrates, rates []int
}{
	{"PCMU", []int{64}, []int{8}},
	{"PCMA", []int{64}, []int{8}},
	{"G726", []int{32}, []int{8}},
	{"MP4A-LATM", []int{32, 64, 96, 128, 192}, []int{16, 32, 44, 48}},
}

func items(values []int) string {
	var b strings.Builder
	for _, v := range values {
		fmt.Fprintf(&b, "<tt:Items>%d</tt:Items>", v)
	}
	return b.String()
}
