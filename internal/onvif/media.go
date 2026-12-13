package onvif

import (
	"bytes"
	"encoding/xml"
	"fmt"
	"strings"

	"mockcam/internal/config"
)

// Token conventions shared by the profile and configuration responses.
const (
	videoSourceToken = "VideoSource_1"
	audioSourceToken = "AudioSource_1"
)

// MediaHandler handles ONVIF Media service SOAP requests.
type MediaHandler struct {
	cfgMgr *config.Manager
}

// NewMediaHandler creates a new MediaHandler.
func NewMediaHandler(cfgMgr *config.Manager) *MediaHandler {
	return &MediaHandler{cfgMgr: cfgMgr}
}

// lookupProfile resolves the ProfileToken of a request. An empty token falls
// back to the first profile (lenient for hand-written clients); an unknown
// token yields a ter:NoProfile fault as required by the specification.
func (h *MediaHandler) lookupProfile(body []byte, cfg config.Config) (config.MediaProfile, error) {
	token := extractTagValue(body, "ProfileToken")
	all := cfg.MediaProfiles()
	if token == "" && len(all) > 0 {
		return all[0], nil
	}
	for _, p := range all {
		if p.Token == token {
			return p, nil
		}
	}
	return config.MediaProfile{}, noProfile(token)
}

// onvifVideoEncoding maps a MockCam codec name to the tt:VideoEncoding value
// (Media1 knows JPEG / MPEG4 / H264; newer codecs are passed through as-is).
func onvifVideoEncoding(codec string) string {
	switch strings.ToUpper(codec) {
	case "", "H264":
		return "H264"
	case "HEVC", "H265":
		return "H265"
	case "MJPEG", "JPEG":
		return "JPEG"
	default:
		return strings.ToUpper(codec)
	}
}

// onvifAudioEncoding maps a MockCam audio codec to tt:AudioEncoding (G711 / G726 / AAC).
func onvifAudioEncoding(codec string) string {
	switch strings.ToUpper(codec) {
	case "G711A", "PCMA", "ALAW", "G711U", "PCMU", "MULAW", "G711":
		return "G711"
	case "G726", "ADPCM_G726":
		return "G726"
	default:
		return "AAC"
	}
}

// HandleGetProfiles generates response for GetProfiles.
func (h *MediaHandler) HandleGetProfiles() string {
	cfg := h.cfgMgr.Get()
	var profilesXML strings.Builder
	for _, p := range cfg.MediaProfiles() {
		profilesXML.WriteString(h.renderProfileXML("trt:Profiles", p, cfg))
	}
	return fmt.Sprintf(`
		<trt:GetProfilesResponse xmlns:trt="%s" xmlns:tt="%s">
			%s
		</trt:GetProfilesResponse>`,
		NamespaceMediaWSDL,
		NamespaceONVIFSchema,
		profilesXML.String(),
	)
}

// HandleGetProfile generates response for a single GetProfile request.
func (h *MediaHandler) HandleGetProfile(body []byte) (string, error) {
	cfg := h.cfgMgr.Get()
	prof, err := h.lookupProfile(body, cfg)
	if err != nil {
		return "", err
	}
	return fmt.Sprintf(`
		<trt:GetProfileResponse xmlns:trt="%s" xmlns:tt="%s">
			%s
		</trt:GetProfileResponse>`,
		NamespaceMediaWSDL,
		NamespaceONVIFSchema,
		h.renderProfileXML("trt:Profile", prof, cfg),
	), nil
}

// renderConfig1 renders one Media (ver10) configuration with element name
// elem. It returns "" for unknown tokens and for configurations Media ver10
// cannot express (H.265).
func renderConfig1(cfg config.Config, kind, elem, token string) string {
	switch kind {
	case "PTZ", "Metadata":
		return renderConfig2(cfg, kind, elem, token)
	case "VideoSource", "AudioSource":
		return renderConfig2(cfg, kind, elem, token)
	}
	p, ok := cfg.ConfigOwner(configPrefixes[kind], token)
	if !ok {
		return ""
	}
	uses := useCount(cfg, kind, token)
	if kind == "AudioEncoder" {
		kbps, khz := audioParams(p.Audio)
		return fmt.Sprintf(`<%[1]s token="%[2]s"><tt:Name>%[3]s</tt:Name><tt:UseCount>%[4]d</tt:UseCount><tt:Encoding>%[5]s</tt:Encoding><tt:Bitrate>%[6]d</tt:Bitrate><tt:SampleRate>%[7]d</tt:SampleRate>%[8]s<tt:SessionTimeout>PT60S</tt:SessionTimeout></%[1]s>`,
			elem, token, xmlEscape(configName(cfg, token, "AudioEncoderConfig_"+p.Token)), uses,
			onvifAudioEncoding(p.Audio.Codec), kbps, khz, multicastXML(cfg, token))
	}
	encoding := onvifVideoEncoding(p.Video.Codec)
	codecDetail := ""
	switch encoding {
	case "H264":
		codecDetail = fmt.Sprintf(`<tt:H264><tt:GovLength>%d</tt:GovLength><tt:H264Profile>Baseline</tt:H264Profile></tt:H264>`, p.Video.GopSize)
	case "JPEG":
	default:
		return ""
	}
	return fmt.Sprintf(`<%[1]s token="%[2]s"><tt:Name>%[3]s</tt:Name><tt:UseCount>%[4]d</tt:UseCount><tt:Encoding>%[5]s</tt:Encoding><tt:Resolution><tt:Width>%[6]d</tt:Width><tt:Height>%[7]d</tt:Height></tt:Resolution><tt:Quality>%.1[8]f</tt:Quality><tt:RateControl><tt:FrameRateLimit>%[9]d</tt:FrameRateLimit><tt:EncodingInterval>1</tt:EncodingInterval><tt:BitrateLimit>%[10]d</tt:BitrateLimit></tt:RateControl>%[11]s%[12]s<tt:SessionTimeout>PT60S</tt:SessionTimeout></%[1]s>`,
		elem, token, xmlEscape(configName(cfg, token, "VideoEncoderConfig_"+p.Token)), uses, encoding,
		p.Video.Resolution.Width, p.Video.Resolution.Height, p.Video.Quality, p.Video.Framerate, p.Video.BitrateLimitKbps,
		codecDetail, multicastXML(cfg, token))
}

// media1Kinds are the profile members in tt:Profile schema order.
var media1Kinds = []string{"VideoSource", "AudioSource", "VideoEncoder", "AudioEncoder", "PTZ", "Metadata"}

// renderProfileXML renders one tt:Profile with the element name elem
// (trt:Profiles in GetProfiles, trt:Profile in GetProfile).
func (h *MediaHandler) renderProfileXML(elem string, m config.MediaProfile, cfg config.Config) string {
	var buf bytes.Buffer
	fmt.Fprintf(&buf, `<%s token="%s" fixed="%t"><tt:Name>%s</tt:Name>`, elem, xmlEscape(m.Token), m.Fixed, xmlEscape(m.Name))
	for _, kind := range media1Kinds {
		if token := *profileField(&m, kind); token != "" {
			buf.WriteString(renderConfig1(cfg, kind, "tt:"+kind+"Configuration", token))
		}
	}
	fmt.Fprintf(&buf, `</%s>`, elem)
	return buf.String()
}

func renderMediaURIResponse(action, uri string) string {
	return fmt.Sprintf(`
		<trt:%[1]sResponse xmlns:trt="%[2]s" xmlns:tt="%[3]s">
			<trt:MediaUri>
				<tt:Uri>%[4]s</tt:Uri>
				<tt:InvalidAfterConnect>false</tt:InvalidAfterConnect>
				<tt:InvalidAfterReboot>true</tt:InvalidAfterReboot>
				<tt:Timeout>PT60S</tt:Timeout>
			</trt:MediaUri>
		</trt:%[1]sResponse>`,
		action, NamespaceMediaWSDL, NamespaceONVIFSchema, uri,
	)
}

// HandleGetStreamUri generates response for GetStreamUri.
func (h *MediaHandler) HandleGetStreamUri(body []byte, host string) (string, error) {
	cfg := h.cfgMgr.Get()
	prof, err := h.lookupProfile(body, cfg)
	if err != nil {
		return "", err
	}
	scheme := "rtsp"
	if extractTagValue(body, "Protocol") == "HTTP" {
		scheme = "http" // RTSP tunnelled over HTTP on the RTSP port
	}
	return renderMediaURIResponse("GetStreamUri", fmt.Sprintf("%s://%s:%d/live/%s", scheme, host, config.PublicRTSPPort(cfg.Server), prof.Token)), nil
}

// HandleGetSnapshotUri generates response for GetSnapshotUri.
func (h *MediaHandler) HandleGetSnapshotUri(body []byte, host string) (string, error) {
	cfg := h.cfgMgr.Get()
	prof, err := h.lookupProfile(body, cfg)
	if err != nil {
		return "", err
	}
	uri, err := snapshotURI(cfg, prof.Token, host)
	if err != nil {
		return "", err
	}
	return renderMediaURIResponse("GetSnapshotUri", uri), nil
}

// HandleGetVideoSourceConfigurations lists one video source configuration per stream profile.
func (h *MediaHandler) HandleGetVideoSourceConfigurations() string {
	return listConfigurations(h.cfgMgr.Get(), "GetVideoSourceConfigurations", "VideoSource")
}

// HandleGetVideoSourceConfiguration returns the configuration addressed by ConfigurationToken.
func (h *MediaHandler) HandleGetVideoSourceConfiguration(body []byte) (string, error) {
	cfg := h.cfgMgr.Get()
	token := extractTagValue(body, "ConfigurationToken")
	x := renderConfig1(cfg, "VideoSource", "trt:Configuration", token)
	if x == "" {
		return "", noConfig(token)
	}
	return response1("GetVideoSourceConfiguration", x), nil
}

// HandleGetVideoEncoderConfigurations returns encoder configurations.
func (h *MediaHandler) HandleGetVideoEncoderConfigurations() string {
	return listConfigurations(h.cfgMgr.Get(), "GetVideoEncoderConfigurations", "VideoEncoder")
}

// HandleGetVideoEncoderConfiguration returns the configuration addressed by ConfigurationToken.
func (h *MediaHandler) HandleGetVideoEncoderConfiguration(body []byte) (string, error) {
	cfg := h.cfgMgr.Get()
	token := extractTagValue(body, "ConfigurationToken")
	x := renderConfig1(cfg, "VideoEncoder", "trt:Configuration", token)
	if x == "" {
		return "", noConfig(token)
	}
	return response1("GetVideoEncoderConfiguration", x), nil
}

// HandleGetVideoEncoderConfigurationOptions describes the encoder options of
// the addressed configuration or profile (the first one when neither is given).
func (h *MediaHandler) HandleGetVideoEncoderConfigurationOptions(body []byte) (string, error) {
	cfg := h.cfgMgr.Get()
	p, err := optionsOwner(cfg, requestNode(body), "VEC_", "VideoEncoder")
	if err != nil {
		return "", err
	}
	section := func(name, encoding, extraBefore, extraAfter string) string {
		var b strings.Builder
		b.WriteString("<tt:" + name + ">")
		for _, r := range resolutionsFor(p, encoding) {
			fmt.Fprintf(&b, `<tt:ResolutionsAvailable><tt:Width>%d</tt:Width><tt:Height>%d</tt:Height></tt:ResolutionsAvailable>`, r.Width, r.Height)
		}
		b.WriteString(extraBefore + `<tt:FrameRateRange><tt:Min>1</tt:Min><tt:Max>60</tt:Max></tt:FrameRateRange><tt:EncodingIntervalRange><tt:Min>1</tt:Min><tt:Max>1</tt:Max></tt:EncodingIntervalRange>` + extraAfter)
		b.WriteString("</tt:" + name + ">")
		return b.String()
	}
	return response1("GetVideoEncoderConfigurationOptions",
		`<trt:Options><tt:QualityRange><tt:Min>0</tt:Min><tt:Max>100</tt:Max></tt:QualityRange>`+
			section("JPEG", "JPEG", "", "")+
			section("H264", "H264", `<tt:GovLengthRange><tt:Min>1</tt:Min><tt:Max>300</tt:Max></tt:GovLengthRange>`, `<tt:H264ProfilesSupported>Baseline</tt:H264ProfilesSupported>`)+
			`</trt:Options>`), nil
}

// HandleGetVideoSources returns the video sources.
func (h *MediaHandler) HandleGetVideoSources() string {
	cfg := h.cfgMgr.Get()
	width := 1920
	height := 1080
	framerate := 30
	if len(cfg.Profiles) > 0 {
		width = cfg.Profiles[0].Video.Resolution.Width
		height = cfg.Profiles[0].Video.Resolution.Height
		framerate = cfg.Profiles[0].Video.Framerate
	}

	return fmt.Sprintf(`
		<trt:GetVideoSourcesResponse xmlns:trt="%s" xmlns:tt="%s">
			<trt:VideoSources token="%s">
				<tt:Framerate>%d</tt:Framerate>
				<tt:Resolution>
					<tt:Width>%d</tt:Width>
					<tt:Height>%d</tt:Height>
				</tt:Resolution>
			</trt:VideoSources>
		</trt:GetVideoSourcesResponse>`,
		NamespaceMediaWSDL,
		NamespaceONVIFSchema,
		videoSourceToken,
		framerate, width, height,
	)
}

// HandleGetAudioSources returns the audio source when any profile has audio.
func (h *MediaHandler) HandleGetAudioSources() string {
	cfg := h.cfgMgr.Get()
	sources := ""
	for _, p := range cfg.Profiles {
		if p.Audio.Enabled {
			sources = fmt.Sprintf(`
			<trt:AudioSources token="%s">
				<tt:Channels>2</tt:Channels>
			</trt:AudioSources>`, audioSourceToken)
			break
		}
	}
	return fmt.Sprintf(`
		<trt:GetAudioSourcesResponse xmlns:trt="%s" xmlns:tt="%s">%s
		</trt:GetAudioSourcesResponse>`, NamespaceMediaWSDL, NamespaceONVIFSchema, sources)
}

// HandleGetAudioSourceConfigurations lists audio source configurations of audio-enabled profiles.
func (h *MediaHandler) HandleGetAudioSourceConfigurations() string {
	return listConfigurations(h.cfgMgr.Get(), "GetAudioSourceConfigurations", "AudioSource")
}

// HandleGetAudioEncoderConfigurations lists audio encoder configurations of audio-enabled profiles.
func (h *MediaHandler) HandleGetAudioEncoderConfigurations() string {
	return listConfigurations(h.cfgMgr.Get(), "GetAudioEncoderConfigurations", "AudioEncoder")
}

// HandleGetAudioEncoderConfiguration returns the configuration addressed by ConfigurationToken.
func (h *MediaHandler) HandleGetAudioEncoderConfiguration(body []byte) (string, error) {
	cfg := h.cfgMgr.Get()
	token := extractTagValue(body, "ConfigurationToken")
	x := renderConfig1(cfg, "AudioEncoder", "trt:Configuration", token)
	if x == "" {
		return "", noConfig(token)
	}
	return response1("GetAudioEncoderConfiguration", x), nil
}

func response1(action, inner string) string {
	return fmt.Sprintf(`<trt:%[1]sResponse xmlns:trt="%[2]s">%[3]s</trt:%[1]sResponse>`, action, NamespaceMediaWSDL, inner)
}

// listConfigurations renders every configuration of one kind.
func listConfigurations(cfg config.Config, action, kind string) string {
	var b strings.Builder
	for _, token := range configTokens(cfg, kind) {
		b.WriteString(renderConfig1(cfg, kind, "trt:Configurations", token))
	}
	return response1(action, b.String())
}

// media1 handles the operations of the Media service that change profiles
// and configurations. ok is false for unknown actions.
func (s *Server) media1(action string, req *node) (resp string, ok bool, err error) {
	cfg := s.cfgMgr.Get()
	verbKind := func(prefix, suffix string) (string, bool) {
		kind, ok1 := strings.CutPrefix(action, prefix)
		kind, ok2 := strings.CutSuffix(kind, suffix)
		if !ok1 || !ok2 {
			return "", false
		}
		var m config.MediaProfile
		return kind, profileField(&m, kind) != nil
	}

	if kind, match := verbKind("GetCompatible", "Configurations"); match {
		if _, exists := cfg.MediaProfile(req.str("ProfileToken")); !exists {
			return "", true, noProfile(req.str("ProfileToken"))
		}
		return listConfigurations(cfg, action, kind), true, nil
	}
	if kind, match := verbKind("Add", "Configuration"); match {
		ref := &node{name: "Configuration", kids: []*node{{name: "Type", text: kind}, {name: "Token", text: req.str("ConfigurationToken")}}}
		if req.str("ConfigurationToken") == "" {
			return "", true, noConfig("")
		}
		err = s.changeProfile(req.str("ProfileToken"), "", []*node{ref}, true)
		return response1(action, ""), true, err
	}
	if kind, match := verbKind("Remove", "Configuration"); match {
		ref := &node{name: "Configuration", kids: []*node{{name: "Type", text: kind}}}
		err = s.changeProfile(req.str("ProfileToken"), "", []*node{ref}, false)
		return response1(action, ""), true, err
	}

	switch action {
	case "CreateProfile":
		var m config.MediaProfile
		m, err = s.createProfile(cfg, req.str("Name"), req.str("Token"), nil)
		if err == nil {
			resp = response1(action, s.mediaHandler.renderProfileXML("trt:Profile", m, s.cfgMgr.Get()))
		}
	case "DeleteProfile":
		err = s.deleteProfile(req.str("ProfileToken"))
		resp = response1(action, "")
	case "SetVideoSourceConfiguration", "SetAudioSourceConfiguration":
		kind := strings.TrimSuffix(strings.TrimPrefix(action, "Set"), "Configuration")
		err = s.setSourceConfiguration(kind, req.child("Configuration"))
		resp = response1(action, "")
	case "SetVideoEncoderConfiguration":
		c := req.child("Configuration")
		gov := c.str("H264", "GovLength")
		err = s.setVideoEncoder(videoChange{
			token: c.attr("token"), name: c.str("Name"), encoding: c.str("Encoding"), gov: gov,
			fps: c.str("RateControl", "FrameRateLimit"), bitrate: c.str("RateControl", "BitrateLimit"),
			width: c.str("Resolution", "Width"), height: c.str("Resolution", "Height"),
			quality: c.str("Quality"), multicast: c.child("Multicast"),
		})
		resp = response1(action, "")
	case "SetAudioEncoderConfiguration":
		c := req.child("Configuration")
		err = s.setAudioEncoder(c.attr("token"), c.str("Name"), c.str("Encoding"), c.str("Bitrate"), c.str("SampleRate"), c.child("Multicast"))
		resp = response1(action, "")
	case "SetMetadataConfiguration":
		err = s.setMetadata(req.child("Configuration"))
		resp = response1(action, "")
	case "GetMetadataConfigurations":
		resp = listConfigurations(cfg, action, "Metadata")
	case "GetMetadataConfiguration":
		if t := req.str("ConfigurationToken"); t != config.MetadataConfigToken {
			return "", true, noConfig(t)
		}
		resp = response1(action, renderMetadataConfiguration(cfg, "trt:Configuration"))
	case "GetAudioSourceConfiguration":
		t := req.str("ConfigurationToken")
		x := renderConfig1(cfg, "AudioSource", "trt:Configuration", t)
		if x == "" {
			return "", true, noConfig(t)
		}
		resp = response1(action, x)
	case "GetVideoSourceConfigurationOptions":
		var inner, attrs string
		inner, attrs, err = videoSourceOptions(cfg, req)
		resp = response1(action, "<trt:Options"+attrs+">"+inner+"</trt:Options>")
	case "GetAudioSourceConfigurationOptions":
		resp = response1(action, "<trt:Options><tt:InputTokensAvailable>"+audioSourceToken+"</tt:InputTokensAvailable></trt:Options>")
	case "GetAudioEncoderConfigurationOptions":
		var b strings.Builder
		b.WriteString("<trt:Options>")
		for _, o := range audioOptions {
			encoding := map[string]string{"PCMU": "G711", "G726": "G726", "MP4A-LATM": "AAC"}[o.encoding]
			if encoding == "" {
				continue // Media ver10 has a single G711 entry
			}
			fmt.Fprintf(&b, `<tt:Options><tt:Encoding>%s</tt:Encoding><tt:BitrateList>%s</tt:BitrateList><tt:SampleRateList>%s</tt:SampleRateList></tt:Options>`,
				encoding, items(o.bitrates), items(o.rates))
		}
		b.WriteString("</trt:Options>")
		resp = response1(action, b.String())
	case "GetMetadataConfigurationOptions":
		resp = response1(action, `<trt:Options><tt:PTZStatusFilterOptions><tt:PanTiltStatusSupported>true</tt:PanTiltStatusSupported><tt:ZoomStatusSupported>true</tt:ZoomStatusSupported><tt:PanTiltPositionSupported>true</tt:PanTiltPositionSupported><tt:ZoomPositionSupported>true</tt:ZoomPositionSupported></tt:PTZStatusFilterOptions></trt:Options>`)
	case "GetGuaranteedNumberOfVideoEncoderInstances":
		t := req.str("ConfigurationToken")
		if _, exists := cfg.ConfigOwner("VSC_", t); !exists {
			return "", true, noConfig(t)
		}
		count := map[string]int{}
		for _, p := range cfg.Profiles {
			count[onvifVideoEncoding(p.Video.Codec)]++
		}
		resp = response1(action, fmt.Sprintf(`<trt:TotalNumber>%d</trt:TotalNumber><trt:JPEG>%d</trt:JPEG><trt:H264>%d</trt:H264>`,
			len(cfg.Profiles), count["JPEG"], count["H264"]))
	case "SetSynchronizationPoint":
		err = s.syncPoint(req.str("ProfileToken"))
		resp = response1(action, "")
	case "StartMulticastStreaming", "StopMulticastStreaming":
		err = s.multicast(req.str("ProfileToken"), action == "StartMulticastStreaming")
		resp = response1(action, "")
	default:
		return "", false, nil
	}
	return resp, true, err
}

// HandleGetServiceCapabilities reports the Media service capabilities.
func (h *MediaHandler) HandleGetServiceCapabilities() string {
	return fmt.Sprintf(`
		<trt:GetServiceCapabilitiesResponse xmlns:trt="%s">
			<trt:Capabilities SnapshotUri="true" Rotation="false" VideoSourceMode="false" OSD="false">
				<trt:ProfileCapabilities MaximumNumberOfProfiles="32"/>
				<trt:StreamingCapabilities RTPMulticast="%t" RTP_TCP="true" RTP_RTSP_TCP="true" NonAggregateControl="false"/>
			</trt:Capabilities>
		</trt:GetServiceCapabilitiesResponse>`, NamespaceMediaWSDL, multicastAdvertised(h.cfgMgr.Get()))
}

func extractTagValue(xmlData []byte, tagName string) string {
	decoder := xml.NewDecoder(bytes.NewReader(xmlData))
	for {
		t, err := decoder.Token()
		if err != nil {
			break
		}
		if se, ok := t.(xml.StartElement); ok {
			if se.Name.Local == tagName {
				var val string
				_ = decoder.DecodeElement(&val, &se)
				return strings.TrimSpace(val)
			}
		}
	}
	return ""
}
