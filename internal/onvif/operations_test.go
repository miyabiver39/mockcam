package onvif

import (
	"context"
	"io"
	"net/http"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"mockcam/internal/config"
	"mockcam/internal/events"
)

// recordingBackend notes the side effects requested over ONVIF.
type recordingBackend struct {
	Backend
	mu    sync.Mutex
	calls []string
}

func (b *recordingBackend) note(s string) {
	b.mu.Lock()
	defer b.mu.Unlock()
	b.calls = append(b.calls, s)
}

func (b *recordingBackend) has(s string) bool {
	b.mu.Lock()
	defer b.mu.Unlock()
	return slices.Contains(b.calls, s)
}

func (b *recordingBackend) SyncPoint(token string) error { b.note("sync " + token); return nil }
func (b *recordingBackend) Reboot()                      { b.note("reboot") }
func (b *recordingBackend) ApplyFactoryDefault()         { b.note("default") }
func (b *recordingBackend) SetMulticast(token, ip string, _ int) error {
	b.note("multicast " + token + " " + ip)
	return nil
}

func setupRecording(t *testing.T) (*Server, *recordingBackend, *config.Manager) {
	t.Helper()
	srv, ptz, cfgMgr := setupTestServer(t)
	t.Cleanup(ptz.WaitSync)
	backend := &recordingBackend{Backend: configBackend{cfgMgr}}
	srv.SetBackend(backend)
	return srv, backend, cfgMgr
}

// each calls every operation with the same inner XML and checks for want.
func each(t *testing.T, srv *Server, path, inner string, want string, actions ...string) {
	t.Helper()
	for _, action := range actions {
		if body := call(t, srv, path, action, inner); want != "" && !strings.Contains(body, want) {
			t.Errorf("%s: missing %q in %s", action, want, body)
		}
	}
}

func TestDeviceOperations(t *testing.T) {
	srv, backend, cfgMgr := setupRecording(t)
	var announced []bool
	srv.SetAnnouncer(func(online bool) { announced = append(announced, online) })
	const path = "/onvif/device_service"

	each(t, srv, path, "", "", "GetServices", "GetCapabilities", "GetServiceCapabilities", "GetWsdlUrl",
		"GetEndpointReference", "GetSystemDateAndTime", "GetNetworkInterfaces", "GetNetworkProtocols",
		"GetDiscoveryMode", "GetScopes", "GetHostname", "GetDNS", "GetNTP", "GetNetworkDefaultGateway")
	call(t, srv, path, "GetServices", "<x:IncludeCapability>true</x:IncludeCapability>")

	call(t, srv, path, "SetHostname", "<x:Name>lab-cam</x:Name>")
	call(t, srv, path, "SetHostnameFromDHCP", "<x:FromDHCP>false</x:FromDHCP>")
	call(t, srv, path, "SetDNS", `<x:FromDHCP>false</x:FromDHCP><x:SearchDomain>example.org</x:SearchDomain><x:DNSManual><tt:Type>IPv4</tt:Type><tt:IPv4Address>192.0.2.53</tt:IPv4Address></x:DNSManual>`)
	call(t, srv, path, "SetNTP", `<x:FromDHCP>false</x:FromDHCP><x:NTPManual><tt:Type>DNS</tt:Type><tt:DNSname>ntp.example.org</tt:DNSname></x:NTPManual>`)
	call(t, srv, path, "SetNetworkDefaultGateway", "<x:IPv4Address>192.0.2.1</x:IPv4Address>")
	call(t, srv, path, "SetNetworkInterfaces", `<x:InterfaceToken>eth0</x:InterfaceToken><x:NetworkInterface><tt:MTU>1400</tt:MTU><tt:IPv4><tt:Enabled>true</tt:Enabled><tt:Manual><tt:Address>192.0.2.10</tt:Address><tt:PrefixLength>24</tt:PrefixLength></tt:Manual><tt:DHCP>false</tt:DHCP></tt:IPv4></x:NetworkInterface>`)
	call(t, srv, path, "SetNetworkProtocols", `<x:NetworkProtocols><tt:Name>RTSP</tt:Name><tt:Enabled>true</tt:Enabled><tt:Port>8554</tt:Port></x:NetworkProtocols>`)
	contains(t, call(t, srv, path, "GetHostname", ""), "lab-cam")
	contains(t, call(t, srv, path, "GetDNS", ""), "192.0.2.53", "example.org")
	contains(t, call(t, srv, path, "GetNTP", ""), "ntp.example.org")
	contains(t, call(t, srv, path, "GetNetworkDefaultGateway", ""), "192.0.2.1")
	contains(t, call(t, srv, path, "GetNetworkInterfaces", ""), "1400", "192.0.2.10")

	for action, inner := range map[string]string{
		"SetHostname":              "<x:Name>bad name!</x:Name>",
		"SetDNS":                   "<x:DNSManual><tt:IPv4Address>nope</tt:IPv4Address></x:DNSManual>",
		"SetNetworkDefaultGateway": "<x:IPv4Address>nope</x:IPv4Address>",
		"SetNetworkProtocols":      "<x:NetworkProtocols><tt:Name>HTTPS</tt:Name><tt:Enabled>true</tt:Enabled></x:NetworkProtocols>",
		"SetDiscoveryMode":         "<x:DiscoveryMode>Sometimes</x:DiscoveryMode>",
		"SetScopes":                "<x:Scopes>two words</x:Scopes>",
		"SetNetworkInterfaces":     "<x:InterfaceToken>eth9</x:InterfaceToken>",
		"RemoveScopes":             "<x:ScopeItem>onvif://www.onvif.org/Profile/T</x:ScopeItem>",
	} {
		if rec := rawCall(t, srv, path, action, inner); rec.Code != http.StatusBadRequest {
			t.Errorf("%s with invalid input: status %d %s", action, rec.Code, rec.Body)
		}
	}

	call(t, srv, path, "SetScopes", "<x:Scopes>onvif://www.onvif.org/location/lab</x:Scopes>")
	call(t, srv, path, "AddScopes", "<x:ScopeItem>onvif://www.onvif.org/name/extra</x:ScopeItem>")
	contains(t, call(t, srv, path, "GetScopes", ""), "location/lab", "name/extra")
	call(t, srv, path, "RemoveScopes", "<x:ScopeItem>onvif://www.onvif.org/name/extra</x:ScopeItem>")
	call(t, srv, path, "SetDiscoveryMode", "<x:DiscoveryMode>NonDiscoverable</x:DiscoveryMode>")
	call(t, srv, path, "SetDiscoveryMode", "<x:DiscoveryMode>Discoverable</x:DiscoveryMode>")
	if len(announced) == 0 {
		t.Error("discovery changes were not announced")
	}

	call(t, srv, path, "SetSystemDateAndTime", `<x:DateTimeType>Manual</x:DateTimeType><x:DaylightSavings>false</x:DaylightSavings><x:TimeZone><tt:TZ>JST-9</tt:TZ></x:TimeZone><x:UTCDateTime><tt:Time><tt:Hour>1</tt:Hour><tt:Minute>2</tt:Minute><tt:Second>3</tt:Second></tt:Time><tt:Date><tt:Year>2030</tt:Year><tt:Month>4</tt:Month><tt:Day>5</tt:Day></tt:Date></x:UTCDateTime>`)
	contains(t, call(t, srv, path, "GetSystemDateAndTime", ""), "JST-9", "<tt:Year>2030</tt:Year>")
	call(t, srv, path, "SetSystemDateAndTime", "<x:DateTimeType>NTP</x:DateTimeType>")

	user := func(level string) string {
		return "<x:User><tt:Username>op</tt:Username><tt:Password>op-password</tt:Password><tt:UserLevel>" + level + "</tt:UserLevel></x:User>"
	}
	call(t, srv, path, "CreateUsers", user("User"))
	call(t, srv, path, "SetUser", user("Operator"))
	contains(t, call(t, srv, path, "GetUsers", ""), "op", "Operator")
	call(t, srv, path, "DeleteUsers", "<x:Username>op</x:Username>")

	call(t, srv, path, "SystemReboot", "")
	call(t, srv, path, "SetSystemFactoryDefault", "<x:FactoryDefault>Soft</x:FactoryDefault>")
	call(t, srv, path, "SetSystemFactoryDefault", "<x:FactoryDefault>Hard</x:FactoryDefault>")
	if !backend.has("reboot") || !backend.has("default") {
		t.Errorf("backend calls = %v", backend.calls)
	}
	if cfgMgr.Get().ONVIF.Network.Hostname != "" {
		t.Error("hard factory default kept the hostname")
	}
}

// configuration returns the first element named tag of a list response,
// renamed so that it can be sent back in a Set request.
func configuration(body, prefix string) string {
	_, rest, ok := strings.Cut(body, "<"+prefix+":Configurations ")
	if !ok {
		return ""
	}
	inner, _, ok := strings.Cut(rest, "</"+prefix+":Configurations>")
	if !ok {
		return ""
	}
	return "<x:Configuration " + inner + "</x:Configuration>"
}

var configKinds = []string{"VideoSource", "VideoEncoder", "AudioSource", "AudioEncoder", "Metadata"}

func TestMediaOperations(t *testing.T) {
	srv, backend, _ := setupRecording(t)
	const path = "/onvif/media_service"
	const fixed = "<x:ProfileToken>Profile_1</x:ProfileToken>"

	each(t, srv, path, fixed, "", "GetProfiles", "GetProfile", "GetStreamUri", "GetSnapshotUri", "GetVideoSources",
		"GetAudioSources", "GetServiceCapabilities", "GetVideoSourceConfigurations", "GetVideoEncoderConfigurations",
		"GetAudioSourceConfigurations", "GetAudioEncoderConfigurations", "GetMetadataConfigurations")
	contains(t, call(t, srv, path, "CreateProfile", "<x:Name>s</x:Name><x:Token>S_Profile</x:Token>"), "S_Profile")
	const own = "<x:ProfileToken>S_Profile</x:ProfileToken>"

	for _, kind := range configKinds {
		list := call(t, srv, path, "Get"+kind+"Configurations", "")
		token := between(list, `Configurations token="`, `"`)
		ref := "<x:ConfigurationToken>" + token + "</x:ConfigurationToken>"
		contains(t, call(t, srv, path, "Get"+kind+"Configuration", ref), token)
		call(t, srv, path, "Get"+kind+"ConfigurationOptions", fixed+ref)
		call(t, srv, path, "GetCompatible"+kind+"Configurations", fixed)
		call(t, srv, path, "Add"+kind+"Configuration", own+ref)
		contains(t, call(t, srv, path, "GetProfile", own), token)
		call(t, srv, path, "Set"+kind+"Configuration", configuration(list, "trt"))
	}
	ptzRef := own + "<x:ConfigurationToken>" + config.PTZConfigToken + "</x:ConfigurationToken>"
	call(t, srv, path, "AddPTZConfiguration", ptzRef)

	call(t, srv, path, "GetGuaranteedNumberOfVideoEncoderInstances", "<x:ConfigurationToken>VSC_Profile_1</x:ConfigurationToken>")
	call(t, srv, path, "SetSynchronizationPoint", fixed)
	call(t, srv, path, "StartMulticastStreaming", fixed)
	call(t, srv, path, "StopMulticastStreaming", fixed)
	if !backend.has("sync Profile_1") || !backend.has("multicast Profile_1 ") {
		t.Errorf("backend calls = %v", backend.calls)
	}

	for _, kind := range append([]string{"PTZ"}, configKinds...) {
		call(t, srv, path, "Remove"+kind+"Configuration", own)
	}
	assertFault(t, rawCall(t, srv, path, "GetSnapshotUri", own), http.StatusBadRequest, "ter:Action/ter:IncompleteConfiguration")
	call(t, srv, path, "DeleteProfile", own)

	for action, inner := range map[string]string{
		"GetMetadataConfiguration":        "<x:ConfigurationToken>nope</x:ConfigurationToken>",
		"GetAudioSourceConfiguration":     "<x:ConfigurationToken>nope</x:ConfigurationToken>",
		"GetCompatibleVideoConfiguration": "",
		"AddVideoEncoderConfiguration":    fixed,
		"DeleteProfile":                   "<x:ProfileToken>nope</x:ProfileToken>",
		"StartMulticastStreaming":         "<x:ProfileToken>nope</x:ProfileToken>",
		"SetSynchronizationPoint":         "<x:ProfileToken>nope</x:ProfileToken>",
	} {
		if rec := rawCall(t, srv, path, action, inner); rec.Code == http.StatusOK {
			t.Errorf("%s with invalid input succeeded: %s", action, rec.Body)
		}
	}
}

func TestMedia2Operations(t *testing.T) {
	srv, backend, cfgMgr := setupRecording(t)
	const path = "/onvif/media2_service"
	const fixed = "<x:ProfileToken>Profile_1</x:ProfileToken>"

	each(t, srv, path, "", "", "GetServiceCapabilities", "GetOSDs")
	for _, kind := range configKinds {
		list := call(t, srv, path, "Get"+kind+"Configurations", "")
		each(t, srv, path, fixed, "Options", "Get"+kind+"ConfigurationOptions")
		call(t, srv, path, "Set"+kind+"Configuration", configuration(list, "tr2"))
	}
	call(t, srv, path, "GetVideoEncoderInstances", "<x:ConfigurationToken>VSC_Profile_1</x:ConfigurationToken>")
	call(t, srv, path, "GetOSDOptions", "<x:ConfigurationToken>VSC_Profile_1</x:ConfigurationToken>")
	contains(t, call(t, srv, path, "GetSnapshotUri", fixed), "/api/snapshot/Profile_1")
	call(t, srv, path, "SetSynchronizationPoint", fixed)
	call(t, srv, path, "StartMulticastStreaming", fixed)
	call(t, srv, path, "StopMulticastStreaming", fixed)
	if !backend.has("sync Profile_1") {
		t.Errorf("backend calls = %v", backend.calls)
	}

	// Audio codec changes reach the stream profile.
	audio := func(encoding, extra string) string {
		return `<x:Configuration token="AEC_Profile_1"><tt:Name>mic</tt:Name><tt:Encoding>` + encoding + `</tt:Encoding>` + extra + `</x:Configuration>`
	}
	for encoding, codec := range map[string]string{"PCMU": "G711U", "PCMA": "G711A", "G726": "G726"} {
		call(t, srv, path, "SetAudioEncoderConfiguration", audio(encoding, ""))
		if p, _ := cfgMgr.GetProfile("Profile_1"); p.Audio.Codec != codec {
			t.Errorf("%s: codec = %s", encoding, p.Audio.Codec)
		}
	}
	// Media ver10 calls both G.711 laws "G711": writing it back keeps A-law.
	call(t, srv, path, "SetAudioEncoderConfiguration", audio("PCMA", ""))
	call(t, srv, "/onvif/media_service", "SetAudioEncoderConfiguration", audio("G711", ""))
	if p, _ := cfgMgr.GetProfile("Profile_1"); p.Audio.Codec != "G711A" {
		t.Errorf("G711 write-back changed the codec to %s", p.Audio.Codec)
	}
	call(t, srv, path, "SetAudioEncoderConfiguration", audio("MP4A-LATM", "<tt:Bitrate>64</tt:Bitrate><tt:SampleRate>48</tt:SampleRate>"))
	if p, _ := cfgMgr.GetProfile("Profile_1"); p.Audio.BitrateKbps != 64 || p.Audio.SampleRate != 48000 {
		t.Errorf("audio = %+v", p.Audio)
	}

	call(t, srv, path, "SetMetadataConfiguration", `<x:Configuration token="`+config.MetadataConfigToken+
		`"><tt:Name>meta</tt:Name><tt:PTZStatus><tt:Status>true</tt:Status><tt:Position>false</tt:Position></tt:PTZStatus><tt:Multicast><tt:Address><tt:IPv4Address>239.1.2.3</tt:IPv4Address></tt:Address><tt:Port>40000</tt:Port><tt:TTL>2</tt:TTL></tt:Multicast></x:Configuration>`)
	if mc := cfgMgr.Get().EffectiveMetadata(); !mc.PTZStatus || mc.PTZPosition || mc.Events {
		t.Errorf("metadata = %+v", mc)
	}

	for _, c := range []struct{ action, inner string }{
		{"SetAudioEncoderConfiguration", audio("OPUS", "")},
		{"SetAudioEncoderConfiguration", audio("MP4A-LATM", "<tt:Bitrate>9999</tt:Bitrate>")},
		{"SetAudioEncoderConfiguration", audio("MP4A-LATM", "<tt:SampleRate>7</tt:SampleRate>")},
		{"SetAudioEncoderConfiguration", `<x:Configuration token="nope"/>`},
		{"SetMetadataConfiguration", `<x:Configuration token="nope"/>`},
		{"SetVideoSourceConfiguration", `<x:Configuration token="VSC_Profile_1"><tt:SourceToken>other</tt:SourceToken></x:Configuration>`},
		{"SetVideoSourceConfiguration", `<x:Configuration token="VSC_Profile_1"><tt:Bounds x="0" y="0" width="1" height="1"/></x:Configuration>`},
		{"SetMetadataConfiguration", `<x:Configuration token="` + config.MetadataConfigToken + `"><tt:Multicast><tt:Address><tt:IPv4Address>10.0.0.1</tt:IPv4Address></tt:Address></tt:Multicast></x:Configuration>`},
		{"SetMetadataConfiguration", `<x:Configuration token="` + config.MetadataConfigToken + `"><tt:Multicast><tt:Port>5</tt:Port></tt:Multicast></x:Configuration>`},
	} {
		if rec := rawCall(t, srv, path, c.action, c.inner); rec.Code != http.StatusBadRequest {
			t.Errorf("%s %s: status %d", c.action, c.inner, rec.Code)
		}
	}
}

func TestPTZImagingAndDeviceIOOperations(t *testing.T) {
	srv, _, cfgMgr := setupRecording(t)
	const ptz = "/onvif/ptz_service"
	const ref = "<x:ProfileToken>Profile_1</x:ProfileToken>"

	each(t, srv, ptz, ref, "", "GetNodes", "GetConfigurations", "GetServiceCapabilities", "GetStatus",
		"GetCompatibleConfigurations", "Stop", "SetHomePosition", "GotoHomePosition", "GetPresets")
	call(t, srv, ptz, "GetConfiguration", "<x:PTZConfigurationToken>PTZConfig_1</x:PTZConfigurationToken>")
	call(t, srv, ptz, "GetConfigurationOptions", "<x:ConfigurationToken>PTZConfig_1</x:ConfigurationToken>")
	set := func(timeout string) string {
		return `<x:PTZConfiguration token="PTZConfig_1"><tt:Name>head</tt:Name><tt:DefaultPTZTimeout>` + timeout + `</tt:DefaultPTZTimeout></x:PTZConfiguration>`
	}
	call(t, srv, ptz, "SetConfiguration", set("PT9S"))
	if cfgMgr.Get().ONVIF.PTZTimeout != "PT9S" {
		t.Error("PTZ timeout was not stored")
	}
	assertFault(t, rawCall(t, srv, ptz, "SetConfiguration", set("PT5M")), http.StatusBadRequest, "ter:InvalidArgVal")
	call(t, srv, ptz, "ContinuousMove", ref+`<x:Velocity><tt:PanTilt x="0.5" y="0"/></x:Velocity><x:Timeout>PT0.1S</x:Timeout>`)
	deadline := time.Now().Add(3 * time.Second)
	for strings.Contains(call(t, srv, ptz, "GetStatus", ref), "MOVING") {
		if time.Now().After(deadline) {
			t.Fatal("ContinuousMove did not stop after its timeout")
		}
		time.Sleep(20 * time.Millisecond)
	}

	const imaging = "/onvif/imaging_service"
	const source = "<x:VideoSourceToken>VideoSource_1</x:VideoSourceToken>"
	each(t, srv, imaging, source, "", "GetServiceCapabilities", "GetImagingSettings", "GetOptions", "GetMoveOptions")
	call(t, srv, imaging, "SetImagingSettings", source+`<x:ImagingSettings><tt:Brightness>95</tt:Brightness><tt:Contrast>40</tt:Contrast><tt:ColorSaturation>30</tt:ColorSaturation><tt:Sharpness>70</tt:Sharpness></x:ImagingSettings>`)
	if got := cfgMgr.Get().EffectiveImaging(); got != (config.ImagingSettings{Brightness: 95, Contrast: 40, ColorSaturation: 30, Sharpness: 70}) {
		t.Errorf("imaging = %+v", got)
	}
	assertFault(t, rawCall(t, srv, imaging, "SetImagingSettings", source+`<x:ImagingSettings><tt:Brightness>101</tt:Brightness></x:ImagingSettings>`),
		http.StatusBadRequest, "ter:InvalidArgVal")
	if rec := rawCall(t, srv, imaging, "GetImagingSettings", "<x:VideoSourceToken>nope</x:VideoSourceToken>"); rec.Code == http.StatusOK {
		t.Error("unknown video source accepted")
	}

	each(t, srv, "/onvif/deviceio_service", "", "", "GetServiceCapabilities", "GetVideoSources", "GetAudioSources",
		"GetAudioOutputs", "GetRelayOutputs", "GetDigitalInputs")
}

// subscribe returns the path of a new subscription.
func subscribe(t *testing.T, srv *Server, action, inner string) string {
	t.Helper()
	body := call(t, srv, "/onvif/event_service", action, inner)
	_, path, ok := strings.Cut(between(body, "<wsa5:Address>", "</wsa5:Address>"), ":8080")
	if !ok {
		t.Fatalf("%s: no subscription address in %s", action, body)
	}
	return path
}

func TestPullPointLifecycle(t *testing.T) {
	srv, _, _ := setupRecording(t)
	each(t, srv, "/onvif/event_service", "", "", "GetServiceCapabilities", "GetEventProperties")

	pull := subscribe(t, srv, "CreatePullPointSubscription",
		"<x:Filter><x:TopicExpression>tns1:VideoSource/MotionAlarm</x:TopicExpression></x:Filter><x:InitialTerminationTime>PT2M</x:InitialTerminationTime>")
	request := "<x:Timeout>PT0.05S</x:Timeout><x:MessageLimit>10</x:MessageLimit>"
	contains(t, call(t, srv, pull, "PullMessages", request), "MotionAlarm", `PropertyOperation="Initialized"`)
	if body := call(t, srv, pull, "PullMessages", request); strings.Contains(body, "NotificationMessage") {
		t.Errorf("queue was not drained: %s", body)
	}
	srv.Events().SetState(events.TopicMotionAlarm, true)
	contains(t, call(t, srv, pull, "PullMessages", request), `Value="true"`)
	call(t, srv, pull, "SetSynchronizationPoint", "")
	contains(t, call(t, srv, pull, "PullMessages", request), "MotionAlarm")
	contains(t, call(t, srv, pull, "Renew", "<x:TerminationTime>"+time.Now().Add(time.Hour).UTC().Format(time.RFC3339)+"</x:TerminationTime>"), "TerminationTime")
	call(t, srv, pull, "Unsubscribe", "")
	assertFault(t, rawCall(t, srv, pull, "PullMessages", request), http.StatusBadRequest, "ter:InvalidArgVal/wsrf-rw:ResourceUnknownFault")

	for _, inner := range []string{
		"<x:Filter><x:TopicExpression>tns1:Media//.</x:TopicExpression><x:MessageContent>not a filter</x:MessageContent></x:Filter>",
		"<x:InitialTerminationTime>yesterday</x:InitialTerminationTime>",
	} {
		if rec := rawCall(t, srv, "/onvif/event_service", "CreatePullPointSubscription", inner); rec.Code != http.StatusBadRequest {
			t.Errorf("%s: status %d", inner, rec.Code)
		}
	}
	for range maxSubscriptions {
		subscribe(t, srv, "CreatePullPointSubscription", "")
	}
	assertFault(t, rawCall(t, srv, "/onvif/event_service", "CreatePullPointSubscription", ""),
		http.StatusInternalServerError, "ter:Action/ter:TooManySubscriptions")
	srv.Close()
}

type roundTrip func(*http.Request) (*http.Response, error)

func (f roundTrip) RoundTrip(r *http.Request) (*http.Response, error) { return f(r) }

func TestPushSubscriptionDelivers(t *testing.T) {
	srv, _, _ := setupRecording(t)
	delivered := make(chan string, 8)
	// An in-memory transport stands in for the consumer.
	srv.subs.client.Transport = roundTrip(func(r *http.Request) (*http.Response, error) {
		body, _ := io.ReadAll(r.Body)
		delivered <- string(body)
		return &http.Response{StatusCode: http.StatusOK, Body: http.NoBody, Header: http.Header{}}, nil
	})
	defer srv.Close()

	assertFault(t, rawCall(t, srv, "/onvif/event_service", "Subscribe", "<x:ConsumerReference><x:Address>ftp://consumer</x:Address></x:ConsumerReference>"),
		http.StatusBadRequest, "ter:InvalidArgVal")
	path := subscribe(t, srv, "Subscribe", "<x:ConsumerReference><x:Address>http://consumer.test/notify</x:Address></x:ConsumerReference>")
	select {
	case body := <-delivered:
		contains(t, body, "wsnt:Notify", "MotionAlarm")
	case <-time.After(5 * time.Second):
		t.Fatal("no notification delivered")
	}
	assertFault(t, rawCall(t, srv, path, "PullMessages", ""), http.StatusBadRequest, "ter:InvalidArgVal")
	call(t, srv, path, "Unsubscribe", "")
}

func TestMetadataStream(t *testing.T) {
	srv, _, _ := setupRecording(t)
	docs := make(chan string, 64)
	ctx, cancel := context.WithCancel(context.Background())
	srv.StartMetadata(ctx, func(doc []byte) {
		select {
		case docs <- string(doc):
		default:
		}
	})
	defer func() {
		cancel()
		srv.Close()
	}()

	want := func(substring string) {
		t.Helper()
		deadline := time.After(5 * time.Second)
		for {
			select {
			case doc := <-docs:
				if strings.Contains(doc, substring) {
					return
				}
			case <-deadline:
				t.Fatalf("no metadata document containing %q", substring)
			}
		}
	}
	srv.Events().SetState(events.TopicMotionAlarm, true)
	want("MotionAlarm")
	// A synchronization point resends the PTZ status.
	call(t, srv, "/onvif/media2_service", "SetSynchronizationPoint", "<x:ProfileToken>Profile_1</x:ProfileToken>")
	call(t, srv, "/onvif/media2_service", "CreateProfile",
		"<x:Name>meta</x:Name><x:Configuration><x:Type>Metadata</x:Type><x:Token>"+config.MetadataConfigToken+"</x:Token></x:Configuration>")
	want("PTZStatus")
}

// With the UDP transport disabled (the container default) multicast must not be
// advertised, and the public ports replace the listening ones.
func TestAdvertisementsFollowTheDeployment(t *testing.T) {
	t.Setenv(config.RTPPortEnv, "0")
	t.Setenv(config.PublicRTSPPortEnv, "18554")
	srv, _, _ := setupRecording(t)

	for path, actions := range map[string][]string{
		"/onvif/media_service":  {"GetServiceCapabilities"},
		"/onvif/media2_service": {"GetServiceCapabilities"},
	} {
		each(t, srv, path, "", `RTPMulticast="false"`, actions...)
	}
	each(t, srv, "/onvif/device_service", "", "<tt:RTPMulticast>false</tt:RTPMulticast>", "GetCapabilities")
	each(t, srv, "/onvif/device_service", "<IncludeCapability>true</IncludeCapability>", `RTPMulticast="false"`, "GetServices")
	each(t, srv, "/onvif/media_service", "<ProfileToken>Profile_1</ProfileToken>", ":18554/live/Profile_1", "GetStreamUri")
	each(t, srv, "/onvif/media2_service", "<ProfileToken>Profile_1</ProfileToken>", ":18554/live/Profile_1", "GetStreamUri")
}
