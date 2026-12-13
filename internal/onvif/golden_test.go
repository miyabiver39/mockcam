package onvif

// Characterisation tests for refactoring: the complete SOAP response of every
// operation, and who may call it, are compared with files under testdata.
// After an intended change, rewrite them with
//
//	go test ./internal/onvif -run Golden -update

import (
	"flag"
	"fmt"
	"go/ast"
	"go/parser"
	"go/token"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"testing"
	"time"

	"mockcam/internal/config"
)

var updateGolden = flag.Bool("update", false, "rewrite the golden files")

var servicePaths = map[string]string{
	"device":   "/onvif/device_service",
	"media":    "/onvif/media_service",
	"media2":   "/onvif/media2_service",
	"ptz":      "/onvif/ptz_service",
	"imaging":  "/onvif/imaging_service",
	"deviceio": "/onvif/deviceio_service",
	"events":   "/onvif/event_service",
}

type operation struct {
	service, action, inner string
	// subscription sends the request to a freshly created subscription.
	subscription bool
}

const (
	profileRef = "<x:ProfileToken>Profile_1</x:ProfileToken>"
	sourceRef  = "<x:VideoSourceToken>VideoSource_1</x:VideoSourceToken>"
	newUser    = "<x:User><tt:Username>new</tt:Username><tt:Password>new-password</tt:Password><tt:UserLevel>User</tt:UserLevel></x:User>"
)

func ref(token string) string {
	return "<x:ConfigurationToken>" + token + "</x:ConfigurationToken>"
}

func goldenOperations() []operation {
	var ops []operation
	add := func(service, action, inner string) {
		ops = append(ops, operation{service: service, action: action, inner: inner})
	}
	each := func(service, inner string, actions ...string) {
		for _, a := range actions {
			add(service, a, inner)
		}
	}

	// Device
	each("device", "", "GetDeviceInformation", "GetCapabilities", "GetServiceCapabilities", "GetEndpointReference",
		"GetSystemDateAndTime", "GetScopes", "GetDiscoveryMode", "GetHostname", "GetDNS", "GetNTP",
		"GetNetworkInterfaces", "GetNetworkProtocols", "GetNetworkDefaultGateway", "GetUsers", "GetWsdlUrl", "SystemReboot")
	add("device", "GetServices", "<x:IncludeCapability>true</x:IncludeCapability>")
	add("device", "SetSystemDateAndTime", "<x:DateTimeType>NTP</x:DateTimeType><x:DaylightSavings>false</x:DaylightSavings>")
	add("device", "SetSystemFactoryDefault", "<x:FactoryDefault>Soft</x:FactoryDefault>")
	add("device", "SetScopes", "<x:Scopes>onvif://www.onvif.org/location/lab</x:Scopes>")
	add("device", "AddScopes", "<x:ScopeItem>onvif://www.onvif.org/name/extra</x:ScopeItem>")
	add("device", "RemoveScopes", "<x:ScopeItem>onvif://www.onvif.org/location/any</x:ScopeItem>")
	add("device", "SetDiscoveryMode", "<x:DiscoveryMode>Discoverable</x:DiscoveryMode>")
	add("device", "SetHostname", "<x:Name>lab-cam</x:Name>")
	add("device", "SetHostnameFromDHCP", "<x:FromDHCP>false</x:FromDHCP>")
	add("device", "SetDNS", "<x:FromDHCP>false</x:FromDHCP><x:DNSManual><tt:IPv4Address>192.0.2.53</tt:IPv4Address></x:DNSManual>")
	add("device", "SetNTP", "<x:FromDHCP>false</x:FromDHCP><x:NTPManual><tt:DNSname>ntp.example.org</tt:DNSname></x:NTPManual>")
	add("device", "SetNetworkInterfaces", "<x:InterfaceToken>eth0</x:InterfaceToken><x:NetworkInterface><tt:MTU>1400</tt:MTU></x:NetworkInterface>")
	add("device", "SetNetworkProtocols", "<x:NetworkProtocols><tt:Name>RTSP</tt:Name><tt:Enabled>true</tt:Enabled><tt:Port>8554</tt:Port></x:NetworkProtocols>")
	add("device", "SetNetworkDefaultGateway", "<x:IPv4Address>192.0.2.1</x:IPv4Address>")
	add("device", "CreateUsers", newUser)
	add("device", "SetUser", strings.ReplaceAll(newUser, ">new<", ">viewer<"))
	add("device", "DeleteUsers", "<x:Username>viewer</x:Username>")

	// Media (ver10)
	each("media", profileRef, "GetProfiles", "GetProfile", "GetStreamUri", "GetSnapshotUri", "GetVideoSources",
		"GetAudioSources", "GetServiceCapabilities", "SetSynchronizationPoint",
		"StartMulticastStreaming", "StopMulticastStreaming")
	add("media", "CreateProfile", "<x:Name>s</x:Name><x:Token>S_Profile</x:Token>")
	add("media", "DeleteProfile", "<x:ProfileToken>client</x:ProfileToken>")
	add("media", "GetGuaranteedNumberOfVideoEncoderInstances", ref("VSC_Profile_1"))
	for kind, token := range map[string]string{
		"VideoSource": "VSC_Profile_1", "VideoEncoder": "VEC_Profile_1", "AudioSource": "ASC_Profile_1",
		"AudioEncoder": "AEC_Profile_1", "Metadata": config.MetadataConfigToken,
	} {
		add("media", "Get"+kind+"Configurations", "")
		add("media", "Get"+kind+"Configuration", ref(token))
		add("media", "Get"+kind+"ConfigurationOptions", profileRef+ref(token))
		add("media", "GetCompatible"+kind+"Configurations", profileRef)
		add("media", "Add"+kind+"Configuration", profileRef+ref(token))
		add("media", "Remove"+kind+"Configuration", profileRef)
		add("media", "Set"+kind+"Configuration", `<x:Configuration token="`+token+`"><tt:Name>renamed</tt:Name></x:Configuration>`)
	}
	add("media", "AddPTZConfiguration", profileRef+ref(config.PTZConfigToken))
	add("media", "RemovePTZConfiguration", profileRef)

	// Media2
	each("media2", "", "GetServiceCapabilities", "GetVideoSourceConfigurations", "GetVideoEncoderConfigurations",
		"GetAudioSourceConfigurations", "GetAudioEncoderConfigurations", "GetMetadataConfigurations",
		"GetAudioOutputConfigurations", "GetAudioDecoderConfigurations",
		"GetVideoSourceConfigurationOptions", "GetVideoEncoderConfigurationOptions",
		"GetAudioSourceConfigurationOptions", "GetAudioEncoderConfigurationOptions",
		"GetMetadataConfigurationOptions", "GetOSDs", "GetOSDOptions")
	add("media2", "GetProfiles", "<x:Type>All</x:Type>")
	add("media2", "CreateProfile", "<x:Name>nvr</x:Name>")
	add("media2", "AddConfiguration", profileRef+"<x:Configuration><x:Type>Metadata</x:Type></x:Configuration>")
	add("media2", "RemoveConfiguration", profileRef+"<x:Configuration><x:Type>PTZ</x:Type></x:Configuration>")
	add("media2", "DeleteProfile", "<x:Token>client</x:Token>")
	add("media2", "SetVideoSourceConfiguration", `<x:Configuration token="VSC_Profile_1"><tt:Name>renamed</tt:Name><tt:SourceToken>VideoSource_1</tt:SourceToken></x:Configuration>`)
	add("media2", "SetAudioSourceConfiguration", `<x:Configuration token="ASC_Profile_1"><tt:Name>renamed</tt:Name><tt:SourceToken>AudioSource_1</tt:SourceToken></x:Configuration>`)
	add("media2", "SetVideoEncoderConfiguration", `<x:Configuration token="VEC_Profile_1"><tt:Encoding>H265</tt:Encoding></x:Configuration>`)
	add("media2", "SetAudioEncoderConfiguration", `<x:Configuration token="AEC_Profile_1"><tt:Encoding>PCMU</tt:Encoding></x:Configuration>`)
	add("media2", "SetMetadataConfiguration", `<x:Configuration token="`+config.MetadataConfigToken+`"><tt:Events/></x:Configuration>`)
	add("media2", "GetVideoEncoderInstances", ref("VSC_Profile_1"))
	add("media2", "GetStreamUri", "<x:Protocol>RtspUnicast</x:Protocol>"+profileRef)
	each("media2", profileRef, "GetSnapshotUri", "SetSynchronizationPoint", "StartMulticastStreaming", "StopMulticastStreaming")
	add("media2", "CreateOSD", `<x:OSD token=""><tt:VideoSourceConfigurationToken>VSC_Profile_1</tt:VideoSourceConfigurationToken><tt:Type>Text</tt:Type><tt:Position><tt:Type>UpperLeft</tt:Type></tt:Position><tt:TextString><tt:Type>Plain</tt:Type><tt:PlainText>hello</tt:PlainText></tt:TextString></x:OSD>`)
	add("media2", "SetOSD", `<x:OSD token="OSD_1"><tt:VideoSourceConfigurationToken>VSC_Profile_1</tt:VideoSourceConfigurationToken><tt:Type>Text</tt:Type><tt:Position><tt:Type>LowerRight</tt:Type></tt:Position><tt:TextString><tt:Type>Plain</tt:Type><tt:PlainText>changed</tt:PlainText></tt:TextString></x:OSD>`)
	add("media2", "DeleteOSD", "<x:OSDToken>OSD_1</x:OSDToken>")

	// PTZ
	each("ptz", profileRef, "GetStatus", "Stop", "GotoHomePosition", "SetHomePosition", "GetPresets",
		"GetCompatibleConfigurations", "GetServiceCapabilities")
	add("ptz", "ContinuousMove", profileRef+`<x:Velocity><tt:PanTilt x="0.5" y="0"/></x:Velocity>`)
	add("ptz", "AbsoluteMove", profileRef+`<x:Position><tt:PanTilt x="0.25" y="-0.25"/><tt:Zoom x="0.5"/></x:Position>`)
	add("ptz", "RelativeMove", profileRef+`<x:Translation><tt:PanTilt x="0.1" y="0.1"/></x:Translation>`)
	add("ptz", "SetPreset", profileRef+"<x:PresetName>door</x:PresetName>")
	add("ptz", "GotoPreset", profileRef+"<x:PresetToken>gate</x:PresetToken>")
	add("ptz", "RemovePreset", profileRef+"<x:PresetToken>gate</x:PresetToken>")
	add("ptz", "GetNodes", "")
	add("ptz", "GetNode", "<x:NodeToken>PTZNode_1</x:NodeToken>")
	add("ptz", "GetConfigurations", "")
	add("ptz", "GetConfiguration", "<x:PTZConfigurationToken>"+config.PTZConfigToken+"</x:PTZConfigurationToken>")
	add("ptz", "GetConfigurationOptions", ref(config.PTZConfigToken))
	add("ptz", "SetConfiguration", `<x:PTZConfiguration token="`+config.PTZConfigToken+`"><tt:DefaultPTZTimeout>PT10S</tt:DefaultPTZTimeout></x:PTZConfiguration>`)

	// Imaging
	each("imaging", sourceRef, "GetImagingSettings", "GetOptions", "GetMoveOptions", "GetStatus", "GetServiceCapabilities")
	add("imaging", "SetImagingSettings", sourceRef+"<x:ImagingSettings><tt:Brightness>60</tt:Brightness></x:ImagingSettings>")

	// DeviceIO
	each("deviceio", "", "GetServiceCapabilities", "GetVideoSources", "GetAudioSources", "GetVideoOutputs",
		"GetAudioOutputs", "GetRelayOutputs", "GetDigitalInputs")

	// Events
	each("events", "", "GetServiceCapabilities", "GetEventProperties", "CreatePullPointSubscription")
	add("events", "Subscribe", "<x:ConsumerReference><x:Address>http://127.0.0.1:1/notify</x:Address></x:ConsumerReference>")
	for action, inner := range map[string]string{
		"PullMessages": "<x:Timeout>PT1S</x:Timeout><x:MessageLimit>10</x:MessageLimit>",
		"Renew":        "<x:TerminationTime>PT60S</x:TerminationTime>", "Unsubscribe": "",
		"SetSynchronizationPoint": "",
	} {
		ops = append(ops, operation{service: "events", action: action, inner: inner, subscription: true})
	}

	slices.SortStableFunc(ops, func(a, b operation) int {
		return strings.Compare(a.service+" "+a.action, b.service+" "+b.action)
	})
	return ops
}

// run sends the operation to a new server. user "" sends no credentials.
func (op operation) run(t *testing.T, user, password string) (int, string) {
	t.Helper()
	srv, ptz, cfgMgr := setupTestServer(t)
	t.Cleanup(ptz.WaitSync)
	t.Cleanup(srv.Close)
	srv.now = func() time.Time { return time.Date(2030, 1, 2, 3, 4, 5, 0, time.UTC) }
	err := cfgMgr.UpdateONVIF(func(c *config.Config) {
		c.ONVIF.Users = []config.User{
			{Username: "viewer", Password: "viewer-password", Level: config.LevelUser},
			{Username: "operator", Password: "operator-password", Level: config.LevelOperator},
		}
	})
	if err != nil {
		t.Fatal(err)
	}
	seed(t, cfgMgr)

	path := servicePaths[op.service]
	if op.subscription {
		created := call(t, srv, path, "CreatePullPointSubscription", "")
		id := between(created, "/onvif/subscription/", "<")
		if id == "" {
			t.Fatalf("no subscription in %s", created)
		}
		path = "/onvif/subscription/" + id
	}

	envelope := soapEnvelope(`<x:` + op.action + ` xmlns:x="urn:test" xmlns:tt="` + NamespaceONVIFSchema + `">` + op.inner + `</x:` + op.action + `>`)
	mux := http.NewServeMux()
	srv.RegisterRoutes(mux)
	req := httptest.NewRequest(http.MethodPost, path, strings.NewReader(envelope))
	req.Host = "camera.local:8080"
	if user != "" {
		req.SetBasicAuth(user, password)
	}
	rec := httptest.NewRecorder()
	mux.ServeHTTP(rec, req)
	return rec.Code, rec.Body.String()
}

// seed adds a client profile, an OSD and a PTZ preset, so that the operations
// reading, changing and deleting them succeed.
func seed(t *testing.T, cfgMgr *config.Manager) {
	t.Helper()
	if err := cfgMgr.SetMediaProfile(config.MediaProfile{Token: "client", Name: "client", VideoSource: "VSC_Profile_1"}); err != nil {
		t.Fatal(err)
	}
	err := cfgMgr.UpdateONVIF(func(c *config.Config) {
		c.ONVIF.OSDs = []config.OSD{{Token: "OSD_1", VideoSource: "VSC_Profile_1", Position: "UpperLeft", TextType: "Plain", Text: "seeded"}}
	})
	if err != nil {
		t.Fatal(err)
	}
	if err := cfgMgr.UpdatePTZPresets([]config.PTZPreset{{Name: "gate", Pan: 0.5, Tilt: 0.25, Zoom: 0.1}}); err != nil {
		t.Fatal(err)
	}
}

var volatile = []struct {
	pattern *regexp.Regexp
	with    string
}{
	{regexp.MustCompile(`\d{4}-\d{2}-\d{2}T\d{2}:\d{2}:\d{2}(\.\d+)?Z`), "TIME"},
	{regexp.MustCompile(`/onvif/subscription/[^<"]+`), "/onvif/subscription/ID"},
	{regexp.MustCompile(regexp.QuoteMeta(config.AppVersion)), "VERSION"},
}

func compareGolden(t *testing.T, name, got string) {
	t.Helper()
	path := filepath.Join("testdata", name)
	if *updateGolden {
		if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(path, []byte(got), 0o644); err != nil {
			t.Fatal(err)
		}
		return
	}
	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	want := strings.ReplaceAll(string(data), "\r\n", "\n")
	got = strings.ReplaceAll(got, "\r\n", "\n")
	if want == got {
		return
	}
	wantLines, gotLines := strings.Split(want, "\n"), strings.Split(got, "\n")
	section := ""
	for i := range max(len(wantLines), len(gotLines)) {
		var w, g string
		if i < len(wantLines) {
			w = wantLines[i]
		}
		if i < len(gotLines) {
			g = gotLines[i]
		}
		if strings.HasPrefix(w, "=== ") {
			section = w
		}
		if w != g {
			t.Fatalf("%s differs at line %d %s\nwant: %s\n got: %s", path, i+1, section, w, g)
		}
	}
}

// hermetic removes the deployment settings of the machine running the test.
func hermetic(t *testing.T) {
	t.Helper()
	for _, name := range []string{config.RTPPortEnv, config.PublicHostEnv, config.PublicHTTPPortEnv, config.PublicRTSPPortEnv} {
		t.Setenv(name, "")
	}
}

func TestGoldenResponses(t *testing.T) {
	hermetic(t)
	files := map[string]*strings.Builder{}
	for _, op := range goldenOperations() {
		status, body := op.run(t, "admin", "admin1234")
		for _, v := range volatile {
			body = v.pattern.ReplaceAllString(body, v.with)
		}
		if files[op.service] == nil {
			files[op.service] = &strings.Builder{}
		}
		fmt.Fprintf(files[op.service], "=== %s %s\n%s\n", op.action, strconv.Itoa(status), strings.TrimSpace(body))
	}
	for service, content := range files {
		t.Run(service, func(t *testing.T) { compareGolden(t, "golden/"+service+".txt", content.String()) })
	}
}

// TestGoldenPermissions records, for every operation, who gets past
// authentication and authorisation. It goes through HTTP only, so it stays
// valid however the access rules are implemented.
func TestGoldenPermissions(t *testing.T) {
	hermetic(t)
	callers := []struct{ label, user, password string }{
		{"anonymous", "", ""},
		{"user", "viewer", "viewer-password"},
		{"operator", "operator", "operator-password"},
		{"administrator", "admin", "admin1234"},
	}
	var out strings.Builder
	seen := map[string]bool{}
	for _, op := range goldenOperations() {
		if key := op.service + " " + op.action; seen[key] {
			continue
		} else {
			seen[key] = true
			out.WriteString(key)
		}
		for _, c := range callers {
			status, _ := op.run(t, c.user, c.password)
			result := "allowed"
			if status == http.StatusUnauthorized || status == http.StatusForbidden {
				result = strconv.Itoa(status)
			}
			fmt.Fprintf(&out, " %s=%s", c.label, result)
		}
		out.WriteString("\n")
	}
	compareGolden(t, "permissions.txt", out.String())
}

// dispatched lists the action names in the "switch action" statements.
func dispatched(t *testing.T) []string {
	t.Helper()
	files, err := filepath.Glob("*.go")
	if err != nil {
		t.Fatal(err)
	}
	var actions []string
	for _, file := range files {
		if strings.HasSuffix(file, "_test.go") {
			continue
		}
		parsed, err := parser.ParseFile(token.NewFileSet(), file, nil, 0)
		if err != nil {
			t.Fatal(err)
		}
		ast.Inspect(parsed, func(n ast.Node) bool {
			sw, ok := n.(*ast.SwitchStmt)
			if !ok {
				return true
			}
			if tag, ok := sw.Tag.(*ast.Ident); !ok || tag.Name != "action" {
				return true
			}
			for _, stmt := range sw.Body.List {
				for _, expr := range stmt.(*ast.CaseClause).List {
					if lit, ok := expr.(*ast.BasicLit); ok && lit.Kind == token.STRING {
						name, err := strconv.Unquote(lit.Value)
						if err == nil {
							actions = append(actions, name)
						}
					}
				}
			}
			return true
		})
	}
	return actions
}

func TestGoldenCoversEveryOperation(t *testing.T) {
	covered := map[string]bool{}
	for _, op := range goldenOperations() {
		covered[op.action] = true
	}
	actions := dispatched(t)
	if len(actions) < 100 {
		t.Fatalf("only %d dispatched actions found; has the dispatch changed shape?", len(actions))
	}
	for _, action := range actions {
		if !covered[action] {
			t.Errorf("%s is dispatched but has no golden case", action)
		}
	}
}
