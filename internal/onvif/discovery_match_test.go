package onvif

import (
	"strings"
	"testing"

	"mockcam/internal/config"
)

func probe(types, scopes string) []byte {
	return []byte(`<s:Envelope xmlns:s="http://www.w3.org/2003/05/soap-envelope" xmlns:a="http://schemas.xmlsoap.org/ws/2004/08/addressing" xmlns:d="` + nsDiscovery + `">` +
		`<s:Header><a:MessageID>urn:uuid:probe-1</a:MessageID></s:Header><s:Body><d:Probe><d:Types>` + types + `</d:Types><d:Scopes>` + scopes + `</d:Scopes></d:Probe></s:Body></s:Envelope>`)
}

func TestProbeTypeAndScopeMatching(t *testing.T) {
	cfg := *config.DefaultConfig()
	for _, c := range []struct {
		types, scopes string
		want          bool
	}{
		{"", "", true},
		{"dn:NetworkVideoTransmitter", "onvif://www.onvif.org/Profile", true},
		{"tds:Device", "onvif://www.onvif.org/Profile/T/", true},
		{"dn:NetworkVideoRecorder", "", false},
		{"", "onvif://www.onvif.org/Profile/G", false},
		{"", "onvif://www.onvif.org/Prof", false},
	} {
		if got := probeMatches(probe(c.types, c.scopes), cfg); got != c.want {
			t.Errorf("probeMatches(%q, %q) = %v, want %v", c.types, c.scopes, got, c.want)
		}
	}
}

func TestResolveAndDiscoveryMode(t *testing.T) {
	cfg := *config.DefaultConfig()
	resolve := []byte(`<d:Resolve xmlns:d="` + nsDiscovery + `"><a:MessageID>urn:uuid:r</a:MessageID><a:Address>` + endpointAddress(cfg) + `</a:Address></d:Resolve>`)
	got := string(buildResolveMatches(resolve, "192.0.2.10", cfg))
	for _, want := range []string{"ResolveMatches", "http://192.0.2.10:8080/onvif/device_service", "Profile/T"} {
		if !strings.Contains(got, want) {
			t.Errorf("missing %q in %s", want, got)
		}
	}
	if buildResolveMatches([]byte("urn:uuid:someone-else"), "192.0.2.10", cfg) != nil {
		t.Error("answered a Resolve for another device")
	}

	if !discoverable(cfg) {
		t.Error("discoverable by default")
	}
	cfg.ONVIF.DiscoveryMode = "NonDiscoverable"
	if discoverable(cfg) {
		t.Error("NonDiscoverable was ignored")
	}
}

func TestAnnounceBeforeStartSendsNothing(t *testing.T) {
	_, _, cfgMgr := setupTestServer(t)
	d := NewDiscoveryServer(cfgMgr)
	d.Announce(true)
	d.Close()
	if d.sequence.Load() != 0 {
		t.Error("announced without a socket")
	}
}
