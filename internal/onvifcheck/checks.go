package onvifcheck

import (
	"bufio"
	"context"
	"fmt"
	"net"
	"net/url"
	"strconv"
	"strings"
	"time"
)

func (s *Suite) checks() []check {
	cs := []check{
		// --- Core: bootstrap that every ONVIF client performs first ---
		{"core", "GetSystemDateAndTime works without credentials", checkDateTime},
		{"core", "GetCapabilities works without credentials", checkCapabilities},
		{"core", "GetServices lists the services and their XAddrs", checkServices},
		{"core", "GetServiceCapabilities works without credentials on every service", checkServiceCaps},
		{"core", "GetWsdlUrl / GetHostname / GetEndpointReference are pre-auth", checkPreAuthMisc},

		// --- Security ---
		{"auth", "no credentials -> NotAuthorized fault", checkNoCreds},
		{"auth", "wrong WS-UsernameToken digest is rejected", checkBadDigest},
		{"auth", "stale Created timestamp is rejected", checkStaleToken},
		{"auth", "WS-UsernameToken PasswordDigest is accepted", checkDigestOK},
		{"auth", "WS-UsernameToken PasswordText is accepted", checkTextOK},
		{"auth", "HTTP Basic is accepted", checkBasicOK},

		// --- Device management ---
		{"device", "GetDeviceInformation", checkDeviceInfo},
		{"device", "GetScopes advertises Profile/type/name scopes", checkScopes},
		{"device", "network and system getters answer", checkDeviceGetters},

		// --- Media (ver10, Profile S) ---
		{"media", "GetProfiles returns well-formed profiles", checkMediaProfiles},
		{"media", "GetProfile matches GetProfiles", checkMediaProfile},
		{"media", "GetStreamUri returns an rtsp:// URI for every profile", checkStreamURI},
		{"media", "GetSnapshotUri returns an http(s):// URI", checkSnapshotURI},
		{"media", "video sources / encoder configurations and options", checkMediaConfigs},

		// --- Media2 (ver20, Profile T) ---
		{"media2", "GetProfiles (Type=All) returns configurations", checkMedia2Profiles},
		{"media2", "GetStreamUri (RTSP) matches the profile tokens", checkMedia2StreamURI},
		{"media2", "encoder configurations and options", checkMedia2Configs},

		// --- PTZ ---
		{"ptz", "GetNodes / GetConfigurations / GetStatus", checkPTZBasics},
		{"ptz", "ContinuousMove -> Stop", checkPTZContinuous},
		{"ptz", "AbsoluteMove is reflected by GetStatus", checkPTZAbsolute},
		{"ptz", "presets: Set / Get / Goto / Remove", checkPTZPresets},

		// --- Imaging ---
		{"imaging", "GetImagingSettings / GetOptions", checkImaging},

		// --- Events ---
		{"events", "GetEventProperties", checkEventProperties},
		{"events", "PullPoint: Create / Pull / Renew / Unsubscribe", checkPullPoint},

		// --- Faults and malformed input ---
		{"fault", "unknown profile token -> Sender fault", checkNoProfileFault},
		{"fault", "unknown operation -> SOAP fault", checkUnknownOperation},
		{"fault", "malformed XML -> Sender fault", checkMalformed},
		{"fault", "SOAP 1.1 envelope is not mistaken for 1.2", checkSOAP11},
		{"fault", "HTTP GET is refused", checkGET},
	}
	if s.Opts.RTSP {
		cs = append(cs, check{"rtsp", "RTSP DESCRIBE on the advertised stream URI", checkRTSP})
	}
	return cs
}

// ---------------------------------------------------------------- core

func checkDateTime(ctx context.Context, s *Suite) error {
	r, err := s.C.CallAs(ctx, AuthNone, s.device(), NSDevice, "GetSystemDateAndTime", "")
	if err != nil {
		return err
	}
	b, err := expectOK(r, NSDevice, "GetSystemDateAndTime")
	if err != nil {
		return err
	}
	typ := b.Str("DateTimeType")
	if typ != "Manual" && typ != "NTP" {
		return fmt.Errorf("DateTimeType %q, want Manual or NTP", typ)
	}
	u := b.Find("UTCDateTime")
	if u == nil {
		return fmt.Errorf("no UTCDateTime")
	}
	for _, f := range [][2]string{{"Date", "Year"}, {"Date", "Month"}, {"Date", "Day"}, {"Time", "Hour"}, {"Time", "Minute"}, {"Time", "Second"}} {
		if _, err := strconv.Atoi(u.Child(f[0]).Str(f[1])); err != nil {
			return fmt.Errorf("UTCDateTime %s/%s is not an integer", f[0], f[1])
		}
	}
	if err := s.C.SyncClock(ctx); err != nil {
		return err
	}
	if d := s.C.ClockOffset; d > time.Hour || d < -time.Hour {
		return fmt.Errorf("device clock is %s away from this machine", d)
	}
	return nil
}

func checkCapabilities(ctx context.Context, s *Suite) error {
	r, err := s.C.CallAs(ctx, AuthNone, s.device(), NSDevice, "GetCapabilities", "<Category>All</Category>")
	if err != nil {
		return err
	}
	b, err := expectOK(r, NSDevice, "GetCapabilities")
	if err != nil {
		return err
	}
	caps := b.Find("Capabilities")
	if caps == nil {
		return fmt.Errorf("no Capabilities element")
	}
	for _, sec := range []string{"Device", "Media", "Events"} {
		x := caps.Child(sec).Str("XAddr")
		if x == "" {
			return fmt.Errorf("Capabilities/%s/XAddr missing", sec)
		}
		if err := s.reachableURL(x, "http"); err != nil {
			return fmt.Errorf("%s: %w", sec, err)
		}
	}
	return nil
}

func checkServices(ctx context.Context, s *Suite) error {
	r, err := s.C.CallAs(ctx, AuthNone, s.device(), NSDevice, "GetServices", "<IncludeCapability>false</IncludeCapability>")
	if err != nil {
		return err
	}
	b, err := expectOK(r, NSDevice, "GetServices")
	if err != nil {
		return err
	}
	for _, svc := range b.Kids("Service") {
		ns, x := svc.Str("Namespace"), svc.Str("XAddr")
		if ns == "" || x == "" {
			return fmt.Errorf("Service without Namespace/XAddr")
		}
		if err := s.reachableURL(x, "http"); err != nil {
			return fmt.Errorf("%s: %w", ns, err)
		}
		if svc.Child("Version").Str("Major") == "" || svc.Child("Version").Str("Minor") == "" {
			return fmt.Errorf("%s: Version missing", ns)
		}
		s.services[ns] = x
	}
	for _, ns := range []string{NSDevice, NSMedia, NSEvents} {
		if s.services[ns] == "" {
			return fmt.Errorf("mandatory service %s not listed", ns)
		}
	}
	return nil
}

func checkServiceCaps(ctx context.Context, s *Suite) error {
	if len(s.services) == 0 {
		return skip("no services discovered")
	}
	for ns, x := range s.services {
		r, err := s.C.CallAs(ctx, AuthNone, x, ns, "GetServiceCapabilities", "")
		if err != nil {
			return err
		}
		b, err := expectOK(r, ns, "GetServiceCapabilities")
		if err != nil {
			return fmt.Errorf("%s: %w", ns, err)
		}
		if !b.Child("Capabilities").Exists() {
			return fmt.Errorf("%s: Capabilities element missing", ns)
		}
	}
	return nil
}

func checkPreAuthMisc(ctx context.Context, s *Suite) error {
	for _, op := range []string{"GetWsdlUrl", "GetHostname", "GetEndpointReference"} {
		r, err := s.C.CallAs(ctx, AuthNone, s.device(), NSDevice, op, "")
		if err != nil {
			return err
		}
		if _, err := expectOK(r, NSDevice, op); err != nil {
			return err
		}
	}
	return nil
}

// ---------------------------------------------------------------- auth

func checkNoCreds(ctx context.Context, s *Suite) error {
	r, err := s.C.CallAs(ctx, AuthNone, s.device(), NSDevice, "GetDeviceInformation", "")
	if err != nil {
		return err
	}
	if err := expectFault(r, "Sender", "NotAuthorized", 400, 401, 403); err != nil {
		return err
	}
	if r.Status == 401 && r.Header.Get("WWW-Authenticate") == "" {
		return fmt.Errorf("HTTP 401 without a WWW-Authenticate challenge")
	}
	return nil
}

func checkBadDigest(ctx context.Context, s *Suite) error {
	bad := *s.C
	bad.Password = s.Opts.BadPassword
	r, err := bad.CallAs(ctx, AuthWSDigest, s.device(), NSDevice, "GetDeviceInformation", "")
	if err != nil {
		return err
	}
	return expectFault(r, "Sender", "NotAuthorized", 400, 401, 403)
}

func checkStaleToken(ctx context.Context, s *Suite) error {
	old := *s.C
	old.ClockOffset = -48 * time.Hour
	r, err := old.CallAs(ctx, AuthWSDigest, s.device(), NSDevice, "GetDeviceInformation", "")
	if err != nil {
		return err
	}
	if r.Fault == nil && r.Status == 200 {
		return fmt.Errorf("a token created 48h ago was accepted (replay protection missing)")
	}
	return nil
}

func checkAuthMode(ctx context.Context, s *Suite, m AuthMode) error {
	r, err := s.C.CallAs(ctx, m, s.device(), NSDevice, "GetDeviceInformation", "")
	if err != nil {
		return err
	}
	_, err = expectOK(r, NSDevice, "GetDeviceInformation")
	return err
}

func checkDigestOK(ctx context.Context, s *Suite) error { return checkAuthMode(ctx, s, AuthWSDigest) }
func checkTextOK(ctx context.Context, s *Suite) error   { return checkAuthMode(ctx, s, AuthWSText) }
func checkBasicOK(ctx context.Context, s *Suite) error  { return checkAuthMode(ctx, s, AuthHTTPBasic) }

// ---------------------------------------------------------------- device

func checkDeviceInfo(ctx context.Context, s *Suite) error {
	b, err := s.call(ctx, s.device(), NSDevice, "GetDeviceInformation", "")
	if err != nil {
		return err
	}
	for _, f := range []string{"Manufacturer", "Model", "FirmwareVersion", "SerialNumber", "HardwareId"} {
		if b.Str(f) == "" {
			return fmt.Errorf("%s is empty", f)
		}
	}
	return nil
}

func checkScopes(ctx context.Context, s *Suite) error {
	b, err := s.call(ctx, s.device(), NSDevice, "GetScopes", "")
	if err != nil {
		return err
	}
	var have []string
	for _, sc := range b.Kids("Scopes") {
		item := sc.Str("ScopeItem")
		def := sc.Str("ScopeDef")
		if def != "Fixed" && def != "Configurable" {
			return fmt.Errorf("scope %q has ScopeDef %q", item, def)
		}
		have = append(have, item)
	}
	for _, prefix := range []string{"onvif://www.onvif.org/Profile/", "onvif://www.onvif.org/type/", "onvif://www.onvif.org/name/"} {
		found := false
		for _, h := range have {
			found = found || strings.HasPrefix(h, prefix)
		}
		if !found {
			return fmt.Errorf("no scope starting with %s (have %v)", prefix, have)
		}
	}
	return nil
}

func checkDeviceGetters(ctx context.Context, s *Suite) error {
	for _, op := range []string{"GetDNS", "GetNTP", "GetNetworkInterfaces", "GetNetworkProtocols",
		"GetNetworkDefaultGateway", "GetDiscoveryMode", "GetUsers", "GetServiceCapabilities"} {
		if _, err := s.call(ctx, s.device(), NSDevice, op, ""); err != nil {
			return err
		}
	}
	return nil
}

// ---------------------------------------------------------------- media

func (s *Suite) mediaURL() (string, error) { return s.url(NSMedia) }

func checkMediaProfiles(ctx context.Context, s *Suite) error {
	u, err := s.mediaURL()
	if err != nil {
		return err
	}
	b, err := s.call(ctx, u, NSMedia, "GetProfiles", "")
	if err != nil {
		return err
	}
	ps := b.Kids("Profiles")
	if len(ps) == 0 {
		return fmt.Errorf("no profiles")
	}
	s.profiles = nil
	for _, p := range ps {
		tok := p.Attr("token")
		if tok == "" || p.Str("Name") == "" {
			return fmt.Errorf("profile without token or Name")
		}
		if p.Attr("fixed") != "" && p.Attr("fixed") != "true" && p.Attr("fixed") != "false" {
			return fmt.Errorf("profile %s: fixed=%q is not xs:boolean", tok, p.Attr("fixed"))
		}
		vsc := p.Child("VideoSourceConfiguration")
		if !vsc.Exists() || vsc.Attr("token") == "" || vsc.Child("Bounds").Attr("width") == "" {
			return fmt.Errorf("profile %s: VideoSourceConfiguration incomplete", tok)
		}
		if vec := p.Child("VideoEncoderConfiguration"); vec.Exists() {
			enc := vec.Str("Encoding")
			if enc != "JPEG" && enc != "MPEG4" && enc != "H264" {
				return fmt.Errorf("profile %s: Media(ver10) Encoding %q is not a valid enumeration", tok, enc)
			}
			if vec.Child("Resolution").Str("Width") == "" {
				return fmt.Errorf("profile %s: encoder has no Resolution", tok)
			}
		}
		s.profiles = append(s.profiles, tok)
	}
	return nil
}

func checkMediaProfile(ctx context.Context, s *Suite) error {
	u, err := s.mediaURL()
	if err != nil {
		return err
	}
	if len(s.profiles) == 0 {
		return skip("no profiles")
	}
	for _, tok := range s.profiles {
		b, err := s.call(ctx, u, NSMedia, "GetProfile", "<ProfileToken>"+tok+"</ProfileToken>")
		if err != nil {
			return err
		}
		if got := b.Child("Profile").Attr("token"); got != tok {
			return fmt.Errorf("GetProfile(%s) returned token %q", tok, got)
		}
	}
	return nil
}

func checkStreamURI(ctx context.Context, s *Suite) error {
	u, err := s.mediaURL()
	if err != nil {
		return err
	}
	if len(s.profiles) == 0 {
		return skip("no profiles")
	}
	for _, tok := range s.profiles {
		for _, tr := range []string{"RTSP", "UDP", "HTTP"} {
			inner := fmt.Sprintf(`<StreamSetup><Stream xmlns="%s">RTP-Unicast</Stream><Transport xmlns="%s"><Protocol>%s</Protocol></Transport></StreamSetup><ProfileToken>%s</ProfileToken>`, NSSchema, NSSchema, tr, tok)
			b, err := s.call(ctx, u, NSMedia, "GetStreamUri", inner)
			if err != nil {
				return fmt.Errorf("profile %s transport %s: %w", tok, tr, err)
			}
			uri := b.Str("Uri")
			scheme := "rtsp"
			if tr == "HTTP" && strings.HasPrefix(uri, "http://") {
				scheme = "http" // RTSP tunnelled over HTTP
			}
			if err := s.reachableURL(uri, scheme); err != nil {
				return fmt.Errorf("profile %s transport %s: %w", tok, tr, err)
			}
			for _, f := range []string{"InvalidAfterConnect", "InvalidAfterReboot", "Timeout"} {
				if !b.Find(f).Exists() {
					return fmt.Errorf("MediaUri/%s missing", f)
				}
			}
			if strings.Contains(uri, "@") {
				return fmt.Errorf("stream URI %q embeds credentials", uri)
			}
		}
	}
	return nil
}

func checkSnapshotURI(ctx context.Context, s *Suite) error {
	u, err := s.mediaURL()
	if err != nil {
		return err
	}
	if len(s.profiles) == 0 {
		return skip("no profiles")
	}
	b, err := s.call(ctx, u, NSMedia, "GetSnapshotUri", "<ProfileToken>"+s.profiles[0]+"</ProfileToken>")
	if err != nil {
		return err
	}
	return s.reachableURL(b.Str("Uri"), "http")
}

func checkMediaConfigs(ctx context.Context, s *Suite) error {
	u, err := s.mediaURL()
	if err != nil {
		return err
	}
	b, err := s.call(ctx, u, NSMedia, "GetVideoSources", "")
	if err != nil {
		return err
	}
	vs := b.Kids("VideoSources")
	if len(vs) == 0 || vs[0].Attr("token") == "" || vs[0].Child("Resolution").Str("Width") == "" {
		return fmt.Errorf("VideoSources empty or incomplete")
	}
	ec, err := s.call(ctx, u, NSMedia, "GetVideoEncoderConfigurations", "")
	if err != nil {
		return err
	}
	cfgs := ec.Kids("Configurations")
	for _, c := range cfgs {
		if c.Attr("token") == "" {
			return fmt.Errorf("encoder configuration without token")
		}
		inner := "<ConfigurationToken>" + c.Attr("token") + "</ConfigurationToken>"
		o, err := s.call(ctx, u, NSMedia, "GetVideoEncoderConfigurationOptions", inner)
		if err != nil {
			return err
		}
		if !o.Child("Options").Exists() {
			return fmt.Errorf("no Options for %s", c.Attr("token"))
		}
	}
	_, err = s.call(ctx, u, NSMedia, "GetAudioSources", "")
	return err
}

// ---------------------------------------------------------------- media2

func checkMedia2Profiles(ctx context.Context, s *Suite) error {
	u, err := s.url(NSMedia2)
	if err != nil {
		return err
	}
	b, err := s.call(ctx, u, NSMedia2, "GetProfiles", "<Type>All</Type>")
	if err != nil {
		return err
	}
	ps := b.Kids("Profiles")
	if len(ps) == 0 {
		return fmt.Errorf("no profiles")
	}
	for _, p := range ps {
		if p.Attr("token") == "" || p.Str("Name") == "" {
			return fmt.Errorf("profile without token/Name")
		}
		cfg := p.Child("Configurations")
		if !cfg.Exists() || !cfg.Child("VideoSource").Exists() {
			return fmt.Errorf("profile %s: Configurations/VideoSource missing with Type=All", p.Attr("token"))
		}
		if enc := cfg.Child("VideoEncoder"); enc.Exists() {
			switch enc.Str("Encoding") {
			case "JPEG", "H264", "H265", "MPEG4", "AV1":
			default:
				return fmt.Errorf("profile %s: Media2 Encoding %q", p.Attr("token"), enc.Str("Encoding"))
			}
		}
	}
	return nil
}

func checkMedia2StreamURI(ctx context.Context, s *Suite) error {
	u, err := s.url(NSMedia2)
	if err != nil {
		return err
	}
	b, err := s.call(ctx, u, NSMedia2, "GetProfiles", "")
	if err != nil {
		return err
	}
	for _, p := range b.Kids("Profiles") {
		inner := "<Protocol>RTSP</Protocol><ProfileToken>" + p.Attr("token") + "</ProfileToken>"
		r, err := s.call(ctx, u, NSMedia2, "GetStreamUri", inner)
		if err != nil {
			return err
		}
		if err := s.reachableURL(r.Str("Uri"), "rtsp"); err != nil {
			return err
		}
	}
	return nil
}

func checkMedia2Configs(ctx context.Context, s *Suite) error {
	u, err := s.url(NSMedia2)
	if err != nil {
		return err
	}
	b, err := s.call(ctx, u, NSMedia2, "GetVideoEncoderConfigurations", "")
	if err != nil {
		return err
	}
	if len(b.Kids("Configurations")) == 0 {
		return fmt.Errorf("no encoder configurations")
	}
	o, err := s.call(ctx, u, NSMedia2, "GetVideoEncoderConfigurationOptions", "")
	if err != nil {
		return err
	}
	if !o.Child("Options").Exists() {
		return fmt.Errorf("no Options")
	}
	return nil
}

// ---------------------------------------------------------------- PTZ

func (s *Suite) ptzSetup(ctx context.Context) (string, error) {
	u, err := s.url(NSPTZ)
	if err != nil {
		return "", err
	}
	if s.ptzProf == "" {
		mu, err := s.mediaURL()
		if err != nil {
			return "", err
		}
		b, err := s.call(ctx, mu, NSMedia, "GetProfiles", "")
		if err != nil {
			return "", err
		}
		for _, p := range b.Kids("Profiles") {
			if p.Child("PTZConfiguration").Exists() {
				s.ptzProf = p.Attr("token")
				break
			}
		}
	}
	if s.ptzProf == "" {
		return "", skip("no profile carries a PTZConfiguration")
	}
	return u, nil
}

func checkPTZBasics(ctx context.Context, s *Suite) error {
	u, err := s.ptzSetup(ctx)
	if err != nil {
		return err
	}
	nodes, err := s.call(ctx, u, NSPTZ, "GetNodes", "")
	if err != nil {
		return err
	}
	n := nodes.Child("PTZNode")
	if !n.Exists() || n.Attr("token") == "" || !n.Find("SupportedPTZSpaces").Exists() {
		return fmt.Errorf("PTZNode / SupportedPTZSpaces incomplete")
	}
	s.ptzNode = n.Attr("token")
	cfgs, err := s.call(ctx, u, NSPTZ, "GetConfigurations", "")
	if err != nil {
		return err
	}
	c := cfgs.Child("PTZConfiguration")
	if c.Attr("token") == "" || c.Str("NodeToken") != s.ptzNode {
		return fmt.Errorf("PTZConfiguration token/NodeToken inconsistent (node %q vs %q)", c.Str("NodeToken"), s.ptzNode)
	}
	_, err = s.call(ctx, u, NSPTZ, "GetConfigurationOptions", "<ConfigurationToken>"+c.Attr("token")+"</ConfigurationToken>")
	if err != nil {
		return err
	}
	st, err := s.ptzStatus(ctx, u)
	if err != nil {
		return err
	}
	if st.Find("Position") == nil {
		return fmt.Errorf("GetStatus has no Position")
	}
	return nil
}

func (s *Suite) ptzStatus(ctx context.Context, u string) (*Node, error) {
	b, err := s.call(ctx, u, NSPTZ, "GetStatus", "<ProfileToken>"+s.ptzProf+"</ProfileToken>")
	if err != nil {
		return nil, err
	}
	return b.Child("PTZStatus"), nil
}

func (s *Suite) mutating() error {
	if s.Opts.ReadOnly {
		return skip("read-only mode")
	}
	return nil
}

func checkPTZContinuous(ctx context.Context, s *Suite) error {
	if err := s.mutating(); err != nil {
		return err
	}
	u, err := s.ptzSetup(ctx)
	if err != nil {
		return err
	}
	inner := `<ProfileToken>` + s.ptzProf + `</ProfileToken><Velocity><PanTilt xmlns="` + NSSchema + `" x="0.5" y="0"/></Velocity><Timeout>PT5S</Timeout>`
	if _, err := s.call(ctx, u, NSPTZ, "ContinuousMove", inner); err != nil {
		return err
	}
	time.Sleep(300 * time.Millisecond)
	st, err := s.ptzStatus(ctx, u)
	if err != nil {
		return err
	}
	if mv := st.Child("MoveStatus").Str("PanTilt"); mv != "" && mv != "MOVING" {
		return fmt.Errorf("MoveStatus/PanTilt = %q during ContinuousMove, want MOVING", mv)
	}
	if _, err := s.call(ctx, u, NSPTZ, "Stop", "<ProfileToken>"+s.ptzProf+"</ProfileToken><PanTilt>true</PanTilt><Zoom>true</Zoom>"); err != nil {
		return err
	}
	st, err = s.ptzStatus(ctx, u)
	if err != nil {
		return err
	}
	if mv := st.Child("MoveStatus").Str("PanTilt"); mv != "" && mv != "IDLE" {
		return fmt.Errorf("MoveStatus/PanTilt = %q after Stop, want IDLE", mv)
	}
	return nil
}

func checkPTZAbsolute(ctx context.Context, s *Suite) error {
	if err := s.mutating(); err != nil {
		return err
	}
	u, err := s.ptzSetup(ctx)
	if err != nil {
		return err
	}
	inner := `<ProfileToken>` + s.ptzProf + `</ProfileToken><Position><PanTilt xmlns="` + NSSchema + `" x="0.25" y="-0.5"/><Zoom xmlns="` + NSSchema + `" x="0.5"/></Position>`
	if _, err := s.call(ctx, u, NSPTZ, "AbsoluteMove", inner); err != nil {
		return err
	}
	deadline := time.Now().Add(5 * time.Second)
	for {
		st, err := s.ptzStatus(ctx, u)
		if err != nil {
			return err
		}
		pt := st.Child("Position").Child("PanTilt")
		x, _ := strconv.ParseFloat(pt.Attr("x"), 64)
		y, _ := strconv.ParseFloat(pt.Attr("y"), 64)
		if abs(x-0.25) < 0.01 && abs(y+0.5) < 0.01 {
			return nil
		}
		if time.Now().After(deadline) {
			return fmt.Errorf("position stuck at x=%v y=%v after AbsoluteMove(0.25,-0.5)", x, y)
		}
		time.Sleep(100 * time.Millisecond)
	}
}

func abs(f float64) float64 {
	if f < 0 {
		return -f
	}
	return f
}

func checkPTZPresets(ctx context.Context, s *Suite) error {
	if err := s.mutating(); err != nil {
		return err
	}
	u, err := s.ptzSetup(ctx)
	if err != nil {
		return err
	}
	prof := "<ProfileToken>" + s.ptzProf + "</ProfileToken>"
	b, err := s.call(ctx, u, NSPTZ, "SetPreset", prof+"<PresetName>onvifcheck</PresetName>")
	if err != nil {
		return err
	}
	tok := b.Str("PresetToken")
	if tok == "" {
		return fmt.Errorf("SetPreset returned no PresetToken")
	}
	defer func() {
		_, _ = s.C.Call(ctx, u, NSPTZ, "RemovePreset", prof+"<PresetToken>"+tok+"</PresetToken>")
	}()
	g, err := s.call(ctx, u, NSPTZ, "GetPresets", prof)
	if err != nil {
		return err
	}
	found := false
	for _, p := range g.Kids("Preset") {
		found = found || p.Attr("token") == tok
	}
	if !found {
		return fmt.Errorf("preset %s missing from GetPresets", tok)
	}
	if _, err := s.call(ctx, u, NSPTZ, "GotoPreset", prof+"<PresetToken>"+tok+"</PresetToken>"); err != nil {
		return err
	}
	if _, err := s.call(ctx, u, NSPTZ, "RemovePreset", prof+"<PresetToken>"+tok+"</PresetToken>"); err != nil {
		return err
	}
	r, err := s.C.Call(ctx, u, NSPTZ, "GotoPreset", prof+"<PresetToken>"+tok+"</PresetToken>")
	if err != nil {
		return err
	}
	return expectFault(r, "Sender", "")
}

// ---------------------------------------------------------------- imaging

func checkImaging(ctx context.Context, s *Suite) error {
	u, err := s.url(NSImaging)
	if err != nil {
		return err
	}
	mu, err := s.mediaURL()
	if err != nil {
		return err
	}
	vs, err := s.call(ctx, mu, NSMedia, "GetVideoSources", "")
	if err != nil {
		return err
	}
	tok := vs.Child("VideoSources").Attr("token")
	inner := "<VideoSourceToken>" + tok + "</VideoSourceToken>"
	b, err := s.call(ctx, u, NSImaging, "GetImagingSettings", inner)
	if err != nil {
		return err
	}
	if !b.Child("ImagingSettings").Exists() {
		return fmt.Errorf("no ImagingSettings")
	}
	o, err := s.call(ctx, u, NSImaging, "GetOptions", inner)
	if err != nil {
		return err
	}
	if !o.Child("ImagingOptions").Exists() {
		return fmt.Errorf("no ImagingOptions")
	}
	return nil
}

// ---------------------------------------------------------------- events

func checkEventProperties(ctx context.Context, s *Suite) error {
	u, err := s.url(NSEvents)
	if err != nil {
		return err
	}
	b, err := s.call(ctx, u, NSEvents, "GetEventProperties", "")
	if err != nil {
		return err
	}
	if len(b.Kids("TopicNamespaceLocation")) == 0 {
		return fmt.Errorf("no TopicNamespaceLocation")
	}
	if b.Str("FixedTopicSet") != "true" {
		return fmt.Errorf("FixedTopicSet = %q, want true", b.Str("FixedTopicSet"))
	}
	if !b.Find("TopicSet").Exists() {
		return fmt.Errorf("no TopicSet")
	}
	return nil
}

func checkPullPoint(ctx context.Context, s *Suite) error {
	u, err := s.url(NSEvents)
	if err != nil {
		return err
	}
	b, err := s.call(ctx, u, NSEvents, "CreatePullPointSubscription", "<InitialTerminationTime>PT60S</InitialTerminationTime>")
	if err != nil {
		return err
	}
	sub := b.Child("SubscriptionReference").Str("Address")
	if err := s.reachableURL(sub, "http"); err != nil {
		return fmt.Errorf("SubscriptionReference: %w", err)
	}
	if b.Str("CurrentTime") == "" || b.Str("TerminationTime") == "" {
		return fmt.Errorf("CurrentTime / TerminationTime missing")
	}
	if _, err := time.Parse(time.RFC3339, b.Str("TerminationTime")); err != nil {
		return fmt.Errorf("TerminationTime %q is not xs:dateTime", b.Str("TerminationTime"))
	}
	pull := func() (*Node, error) {
		return s.call(ctx, sub, NSEvents, "PullMessages", "<Timeout>PT1S</Timeout><MessageLimit>10</MessageLimit>")
	}
	// A new subscription starts with the current state as a synchronization
	// point; Pull must at least return a well-formed response.
	pr, err := pull()
	if err != nil {
		return err
	}
	if pr.Str("CurrentTime") == "" || pr.Str("TerminationTime") == "" {
		return fmt.Errorf("PullMessagesResponse lacks CurrentTime/TerminationTime")
	}
	for _, m := range pr.Kids("NotificationMessage") {
		if m.Child("Topic").Text == "" && m.Find("Topic") == nil {
			return fmt.Errorf("NotificationMessage without Topic")
		}
		if !m.Find("Message").Exists() {
			return fmt.Errorf("NotificationMessage without Message")
		}
	}
	rn, err := s.call(ctx, sub, NSWSNT, "Renew", "<TerminationTime>PT120S</TerminationTime>")
	if err != nil {
		return err
	}
	if rn.Str("TerminationTime") == "" {
		return fmt.Errorf("RenewResponse lacks TerminationTime")
	}
	if _, err := s.call(ctx, sub, NSWSNT, "Unsubscribe", ""); err != nil {
		return err
	}
	r, err := s.C.Call(ctx, sub, NSEvents, "PullMessages", "<Timeout>PT1S</Timeout><MessageLimit>1</MessageLimit>")
	if err != nil {
		return err
	}
	if r.Fault == nil {
		return fmt.Errorf("PullMessages on an unsubscribed pull point succeeded")
	}
	return nil
}

// ---------------------------------------------------------------- faults

func checkNoProfileFault(ctx context.Context, s *Suite) error {
	u, err := s.mediaURL()
	if err != nil {
		return err
	}
	inner := fmt.Sprintf(`<StreamSetup><Stream xmlns="%s">RTP-Unicast</Stream><Transport xmlns="%s"><Protocol>RTSP</Protocol></Transport></StreamSetup><ProfileToken>no-such-profile</ProfileToken>`, NSSchema, NSSchema)
	r, err := s.C.Call(ctx, u, NSMedia, "GetStreamUri", inner)
	if err != nil {
		return err
	}
	if err := expectFault(r, "Sender", "NoProfile", 400, 500); err != nil {
		return err
	}
	if len(r.Fault.Subcodes) < 1 || !strings.HasSuffix(r.Fault.Subcodes[0], "InvalidArgVal") {
		return fmt.Errorf("outer subcode %v, want ter:InvalidArgVal then ter:NoProfile", r.Fault.Subcodes)
	}
	return nil
}

func checkUnknownOperation(ctx context.Context, s *Suite) error {
	r, err := s.C.Call(ctx, s.device(), NSDevice, "NoSuchOperationXyz", "")
	if err != nil {
		return err
	}
	if r.Fault == nil {
		return fmt.Errorf("expected a fault, got HTTP %d", r.Status)
	}
	if r.Status == 200 {
		return fmt.Errorf("fault returned with HTTP 200")
	}
	return checkEnvelope(r)
}

func checkMalformed(ctx context.Context, s *Suite) error {
	c := *s.C
	c.Auth = AuthHTTPBasic // authenticate at the HTTP layer so the body is what gets judged
	r, err := c.Raw(ctx, s.device(), "", `<s:Envelope xmlns:s="`+NSEnvelope+`"><s:Body><broken`)
	if err != nil {
		return err
	}
	return expectFault(r, "Sender", "", 400)
}

func checkSOAP11(ctx context.Context, s *Suite) error {
	env := `<?xml version="1.0"?><s:Envelope xmlns:s="http://schemas.xmlsoap.org/soap/envelope/"><s:Body><GetSystemDateAndTime xmlns="` + NSDevice + `"/></s:Body></s:Envelope>`
	r, err := s.C.Raw(ctx, s.device(), "", env)
	if err != nil {
		return err
	}
	// Both a VersionMismatch fault and tolerant handling are acceptable; what
	// must not happen is an unparseable or empty reply.
	if r.Envelope == nil {
		return fmt.Errorf("SOAP 1.1 request got a non-SOAP reply (HTTP %d)", r.Status)
	}
	return nil
}

func checkGET(ctx context.Context, s *Suite) error {
	resp, err := s.C.HTTP.Get(s.device())
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	if resp.StatusCode == 200 {
		return fmt.Errorf("GET on the SOAP endpoint returned 200")
	}
	return nil
}

// ---------------------------------------------------------------- RTSP

func checkRTSP(ctx context.Context, s *Suite) error {
	u, err := s.mediaURL()
	if err != nil {
		return err
	}
	if len(s.profiles) == 0 {
		return skip("no profiles")
	}
	inner := fmt.Sprintf(`<StreamSetup><Stream xmlns="%s">RTP-Unicast</Stream><Transport xmlns="%s"><Protocol>RTSP</Protocol></Transport></StreamSetup><ProfileToken>%s</ProfileToken>`, NSSchema, NSSchema, s.profiles[0])
	b, err := s.call(ctx, u, NSMedia, "GetStreamUri", inner)
	if err != nil {
		return err
	}
	pu, err := url.Parse(b.Str("Uri"))
	if err != nil {
		return err
	}
	host := pu.Host
	if pu.Port() == "" {
		host = net.JoinHostPort(pu.Hostname(), "554")
	}
	conn, err := net.DialTimeout("tcp", host, 5*time.Second)
	if err != nil {
		return fmt.Errorf("cannot connect to %s: %w", host, err)
	}
	defer conn.Close()
	_ = conn.SetDeadline(time.Now().Add(5 * time.Second))
	fmt.Fprintf(conn, "DESCRIBE %s RTSP/1.0\r\nCSeq: 1\r\nAccept: application/sdp\r\n\r\n", b.Str("Uri"))
	line, err := bufio.NewReader(conn).ReadString('\n')
	if err != nil {
		return err
	}
	f := strings.Fields(line)
	if len(f) < 2 || !strings.HasPrefix(f[0], "RTSP/") {
		return fmt.Errorf("not an RTSP reply: %q", line)
	}
	// 200 = open stream, 401 = credentials required; both prove a working RTSP
	// server behind the advertised URI.
	if f[1] != "200" && f[1] != "401" {
		return fmt.Errorf("DESCRIBE answered %s", strings.TrimSpace(line))
	}
	return nil
}
