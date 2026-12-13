package onvif

import (
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"mockcam/internal/config"
	"mockcam/internal/events"
)

// call posts one operation as the administrator and expects success.
func call(t *testing.T, srv *Server, path, action, inner string) string {
	t.Helper()
	return assertResponse(t, rawCall(t, srv, path, action, inner), action)
}

func rawCall(t *testing.T, srv *Server, path, action, inner string) *httptest.ResponseRecorder {
	t.Helper()
	body := `<x:` + action + ` xmlns:x="urn:test" xmlns:tt="` + NamespaceONVIFSchema + `">` + inner + `</x:` + action + `>`
	return postSOAP(t, srv, path, soapEnvelope(body), true)
}

func contains(t *testing.T, body string, want ...string) {
	t.Helper()
	for _, w := range want {
		if !strings.Contains(body, w) {
			t.Errorf("missing %q in\n%s", w, body)
		}
	}
}

func between(body, start, end string) string {
	_, rest, ok := strings.Cut(body, start)
	if !ok {
		return ""
	}
	value, _, _ := strings.Cut(rest, end)
	return value
}

func TestMedia2ProfileLifecycle(t *testing.T) {
	srv, _, cfgMgr := setupTestServer(t)
	const path = "/onvif/media2_service"

	contains(t, call(t, srv, path, "GetProfiles", "<x:Type>All</x:Type>"),
		`token="Profile_1" fixed="true"`, "<tr2:VideoSource ", "<tr2:VideoEncoder ", "<tr2:AudioEncoder ", "<tr2:PTZ ")

	created := call(t, srv, path, "CreateProfile", `<x:Name>nvr</x:Name><x:Configuration><x:Type>VideoSource</x:Type><x:Token>VSC_Profile_1</x:Token></x:Configuration>`)
	token := between(created, "<tr2:Token>", "</tr2:Token>")
	if token == "" {
		t.Fatalf("no token in %s", created)
	}
	ref := "<x:ProfileToken>" + token + "</x:ProfileToken>"
	for _, kind := range []string{"VideoEncoder", "Metadata"} {
		call(t, srv, path, "AddConfiguration", ref+"<x:Configuration><x:Type>"+kind+"</x:Type></x:Configuration>")
	}
	contains(t, call(t, srv, path, "GetProfiles", "<x:Token>"+token+"</x:Token><x:Type>All</x:Type>"),
		"VEC_Profile_1", config.MetadataConfigToken)
	contains(t, call(t, srv, path, "GetStreamUri", "<x:Protocol>RtspOverHttp</x:Protocol>"+ref), "http://", "/live/"+token)

	call(t, srv, path, "DeleteProfile", "<x:Token>"+token+"</x:Token>")
	assertFault(t, rawCall(t, srv, path, "DeleteProfile", "<x:Token>Profile_1</x:Token>"),
		http.StatusBadRequest, "ter:Action/ter:DeletionOfFixedProfile")
	if len(cfgMgr.Get().MediaProfiles()) != 2 {
		t.Fatal("client profile was not deleted")
	}
}

func TestMedia2VideoEncoderConfiguration(t *testing.T) {
	srv, _, cfgMgr := setupTestServer(t)
	const path = "/onvif/media2_service"
	set := func(encoding, width, height string) *httptest.ResponseRecorder {
		return rawCall(t, srv, path, "SetVideoEncoderConfiguration",
			`<x:Configuration token="VEC_Profile_1"><tt:Encoding>`+encoding+`</tt:Encoding><tt:Resolution><tt:Width>`+width+
				`</tt:Width><tt:Height>`+height+`</tt:Height></tt:Resolution></x:Configuration>`)
	}
	assertResponse(t, set("JPEG", "1280", "720"), "SetVideoEncoderConfiguration")
	p, _ := cfgMgr.GetProfile("Profile_1")
	if p.Video.Codec != "MJPEG" || p.Video.Resolution.Width != 1280 {
		t.Fatalf("not applied: %+v", p.Video)
	}
	assertFault(t, set("H264", "1234", "720"), http.StatusBadRequest, "ter:InvalidArgVal/ter:ConfigModify")
	assertFault(t, set("VP8", "1280", "720"), http.StatusBadRequest, "ter:InvalidArgVal/ter:ConfigModify")

	contains(t, call(t, srv, path, "GetVideoEncoderConfigurationOptions", ""), ">JPEG<", ">H264<", ">H265<")
}

func TestOSDLifecycle(t *testing.T) {
	srv, _, cfgMgr := setupTestServer(t)
	const path = "/onvif/media2_service"
	osd := func(token, position, text string) string {
		return `<x:OSD token="` + token + `"><tt:VideoSourceConfigurationToken>VSC_Profile_1</tt:VideoSourceConfigurationToken><tt:Type>Text</tt:Type><tt:Position><tt:Type>` +
			position + `</tt:Type></tt:Position><tt:TextString><tt:Type>Plain</tt:Type><tt:PlainText>` + text + `</tt:PlainText></tt:TextString></x:OSD>`
	}
	token := between(call(t, srv, path, "CreateOSD", osd("", "UpperLeft", "one")), "<tr2:OSDToken>", "<")
	call(t, srv, path, "SetOSD", osd(token, "LowerRight", "two &amp; three"))
	contains(t, call(t, srv, path, "GetOSDs", ""), "two &amp; three", "LowerRight")
	assertFault(t, rawCall(t, srv, path, "CreateOSD", osd("", "Middle", "x")), http.StatusBadRequest, "ter:InvalidArgVal")
	call(t, srv, path, "DeleteOSD", "<x:OSDToken>"+token+"</x:OSDToken>")
	if len(cfgMgr.Get().ONVIF.OSDs) != 0 {
		t.Fatal("OSD not deleted")
	}
}

func TestUserManagementAndAccessLevels(t *testing.T) {
	srv, _, _ := setupTestServer(t)
	const path = "/onvif/device_service"
	call(t, srv, path, "CreateUsers", `<x:User><tt:Username>viewer</tt:Username><tt:Password>viewer-pass</tt:Password><tt:UserLevel>User</tt:UserLevel></x:User>`)
	list := call(t, srv, path, "GetUsers", "")
	contains(t, list, "viewer")
	if strings.Contains(list, "viewer-pass") {
		t.Fatal("GetUsers must not return passwords")
	}

	as := func(action string) *httptest.ResponseRecorder {
		body := `<x:` + action + ` xmlns:x="urn:test"/>`
		return postRaw(t, srv, path, wsseEnvelope("viewer", "viewer-pass", time.Now(), body))
	}
	assertResponse(t, as("GetDeviceInformation"), "GetDeviceInformation")
	assertFault(t, as("SystemReboot"), http.StatusForbidden, "ter:NotAuthorized")
	assertFault(t, as("GetUsers"), http.StatusForbidden, "ter:NotAuthorized")

	assertFault(t, rawCall(t, srv, path, "DeleteUsers", "<x:Username>admin</x:Username>"),
		http.StatusBadRequest, "ter:InvalidArgVal/ter:FixedUser")
	call(t, srv, path, "DeleteUsers", "<x:Username>viewer</x:Username>")
	if rec := as("GetDeviceInformation"); rec.Code == http.StatusOK {
		t.Fatal("deleted user can still sign in")
	}
}

func TestDefaultAccessPolicy(t *testing.T) {
	srv, _, _ := setupTestServer(t)
	anonymous := func(path, action string) *httptest.ResponseRecorder {
		return postSOAP(t, srv, path, soapEnvelope(`<x:`+action+` xmlns:x="urn:test"/>`), false)
	}
	for _, action := range []string{"GetWsdlUrl", "GetServices", "GetServiceCapabilities", "GetCapabilities", "GetHostname", "GetSystemDateAndTime", "GetEndpointReference"} {
		assertResponse(t, anonymous("/onvif/device_service", action), action)
	}
	for _, service := range []string{"media_service", "media2_service", "ptz_service", "imaging_service", "deviceio_service", "event_service"} {
		assertResponse(t, anonymous("/onvif/"+service, "GetServiceCapabilities"), "GetServiceCapabilities")
	}
	for _, c := range []struct{ service, action string }{
		{"device_service", "GetDeviceInformation"},
		{"device_service", "GetUsers"},
		{"device_service", "SystemReboot"},
		{"media2_service", "GetProfiles"},
		{"event_service", "CreatePullPointSubscription"},
	} {
		assertFault(t, anonymous("/onvif/"+c.service, c.action), http.StatusUnauthorized, "ter:NotAuthorized")
	}

	for _, c := range []struct {
		level, service, action string
		want                   bool
	}{
		{config.LevelUser, "media", "GetProfiles", true},
		{config.LevelUser, "events", "SetSynchronizationPoint", true},
		{config.LevelUser, "media", "SetSynchronizationPoint", false},
		{config.LevelUser, "ptz", "ContinuousMove", false},
		{config.LevelUser, "device", "GetUsers", false},
		{config.LevelOperator, "ptz", "ContinuousMove", true},
		{config.LevelOperator, "device", "SetHostname", false},
		{config.LevelAdministrator, "device", "SystemReboot", true},
	} {
		if got := permitted(c.level, c.service, c.action); got != c.want {
			t.Errorf("permitted(%s, %s, %s) = %v, want %v", c.level, c.service, c.action, got, c.want)
		}
	}
}

func TestDeviceSettings(t *testing.T) {
	srv, _, _ := setupTestServer(t)
	const path = "/onvif/device_service"

	contains(t, call(t, srv, path, "GetServices", "<x:IncludeCapability>true</x:IncludeCapability>"),
		"ver20/media/wsdl", "ver10/events/wsdl", "ver20/imaging/wsdl", "ver10/deviceIO/wsdl", `MaxPullPoints="32"`)

	call(t, srv, path, "SetHostname", "<x:Name>lab-cam</x:Name>")
	contains(t, call(t, srv, path, "GetHostname", ""), "lab-cam")
	call(t, srv, path, "AddScopes", "<x:ScopeItem>onvif://www.onvif.org/location/lab</x:ScopeItem>")
	contains(t, call(t, srv, path, "GetScopes", ""), "Profile/T", "Profile/Streaming", "location/lab")
	assertFault(t, rawCall(t, srv, path, "RemoveScopes", "<x:ScopeItem>onvif://www.onvif.org/Profile/T</x:ScopeItem>"),
		http.StatusBadRequest, "ter:OperationProhibited/ter:FixedScope")

	call(t, srv, path, "SetSystemDateAndTime", `<x:DateTimeType>Manual</x:DateTimeType><x:TimeZone><tt:TZ>JST-9</tt:TZ></x:TimeZone><x:UTCDateTime><tt:Time><tt:Hour>1</tt:Hour><tt:Minute>2</tt:Minute><tt:Second>3</tt:Second></tt:Time><tt:Date><tt:Year>2030</tt:Year><tt:Month>4</tt:Month><tt:Day>5</tt:Day></tt:Date></x:UTCDateTime>`)
	contains(t, call(t, srv, path, "GetSystemDateAndTime", ""), "JST-9", "<tt:Year>2030</tt:Year>")
}

func TestImagingReportsTampering(t *testing.T) {
	srv, _, cfgMgr := setupTestServer(t)
	var topics []string
	srv.Events().Subscribe(func(m events.Message) { topics = append(topics, m.Topic+"="+m.Data[0].Value) })

	source := "<x:VideoSourceToken>VideoSource_1</x:VideoSourceToken>"
	call(t, srv, "/onvif/imaging_service", "SetImagingSettings", source+"<x:ImagingSettings><tt:Brightness>3</tt:Brightness></x:ImagingSettings>")
	if cfgMgr.Get().EffectiveImaging().Brightness != 3 {
		t.Fatal("brightness not stored")
	}
	if len(topics) != 1 || topics[0] != events.TopicTooDark+"=true" {
		t.Fatalf("events = %v", topics)
	}
	assertFault(t, rawCall(t, srv, "/onvif/imaging_service", "SetImagingSettings", source+"<x:ImagingSettings><tt:Contrast>NaN</tt:Contrast></x:ImagingSettings>"),
		http.StatusBadRequest, "ter:InvalidArgVal/ter:SettingsInvalid")
}

func TestPullPointSubscription(t *testing.T) {
	srv, _, _ := setupTestServer(t)
	t.Cleanup(srv.Close)

	created := call(t, srv, "/onvif/event_service", "CreatePullPointSubscription",
		`<x:Filter><x:TopicExpression>tns1:VideoSource/MotionAlarm</x:TopicExpression></x:Filter>`)
	address := between(created, "<wsa5:Address>", "</wsa5:Address>")
	_, path, ok := strings.Cut(address, "/onvif/")
	if !ok {
		t.Fatalf("no subscription address in %s", created)
	}
	path = "/onvif/" + path
	pull := func() string {
		return call(t, srv, path, "PullMessages", "<x:Timeout>PT0.05S</x:Timeout><x:MessageLimit>10</x:MessageLimit>")
	}

	contains(t, pull(), `PropertyOperation="Initialized"`, "MotionAlarm")
	if body := pull(); strings.Contains(body, "NotificationMessage") {
		t.Fatalf("queue should be empty: %s", body)
	}
	srv.Events().SetState(events.TopicMotionAlarm, true)
	srv.Events().SetState(events.TopicTooDark, true) // filtered out
	body := pull()
	contains(t, body, `PropertyOperation="Changed"`, `Value="true"`)
	if strings.Contains(body, "ImageTooDark") {
		t.Fatalf("topic filter ignored: %s", body)
	}
	call(t, srv, path, "SetSynchronizationPoint", "")
	contains(t, pull(), `PropertyOperation="Initialized"`)

	assertResponse(t, rawCall(t, srv, path, "Unsubscribe", ""), "Unsubscribe")
	assertFault(t, rawCall(t, srv, path, "PullMessages", ""), http.StatusBadRequest, "ter:InvalidArgVal/wsrf-rw:ResourceUnknownFault")
}

func TestDiscoveryScopeAndTypeMatching(t *testing.T) {
	cfg := *config.DefaultConfig()
	probe := func(types, scopeList string) []byte {
		return []byte(`<Envelope><Header/><Body><Probe><Types>` + types + `</Types><Scopes>` + scopeList + `</Scopes></Probe></Body></Envelope>`)
	}
	if !probeMatches(probe("dn:NetworkVideoTransmitter", "onvif://www.onvif.org/Profile"), cfg) {
		t.Error("segment prefix must match")
	}
	if probeMatches(probe("dn:NetworkVideoTransmitter", "onvif://www.onvif.org/Prof"), cfg) {
		t.Error("partial segments must not match")
	}
	if probeMatches(probe("tds:Printer", ""), cfg) {
		t.Error("foreign types must not match")
	}
	resolve := []byte(`<Envelope><Body><Resolve><EndpointReference><Address>` + endpointAddress(cfg) + `</Address></EndpointReference></Resolve></Body></Envelope>`)
	contains(t, string(buildResolveMatches(resolve, "192.0.2.1", cfg)), "ResolveMatches", "http://192.0.2.1:8080/onvif/device_service")
	if buildResolveMatches([]byte("<x/>"), "192.0.2.1", cfg) != nil {
		t.Error("Resolve for another endpoint must be ignored")
	}
}
