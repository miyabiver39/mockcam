package onvif

import (
	"fmt"
	"log"
	"net"
	"slices"
	"strconv"
	"strings"
	"time"

	"mockcam/internal/config"
)

const (
	namespaceImagingWSDL  = "http://www.onvif.org/ver20/imaging/wsdl"
	namespaceEventsWSDL   = "http://www.onvif.org/ver10/events/wsdl"
	namespaceDeviceIOWSDL = "http://www.onvif.org/ver10/deviceIO/wsdl"

	maxUsers = 16
)

func responseTDS(action, inner string) string {
	return fmt.Sprintf(`<tds:%[1]sResponse xmlns:tds="%[2]s">%[3]s</tds:%[1]sResponse>`, action, NamespaceDeviceWSDL, inner)
}

// deviceNow is the virtual device clock.
func (s *Server) deviceNow() time.Time {
	return s.now().Add(time.Duration(s.cfgMgr.Get().ONVIF.Time.OffsetSeconds) * time.Second)
}

// scopes returns the fixed and the client-configurable discovery scopes.
func scopes(cfg config.Config) (fixed, configurable []string) {
	const root = "onvif://www.onvif.org/"
	fixed = []string{
		root + "Profile/Streaming", // Profile S
		root + "Profile/T",
		root + "type/NetworkVideoTransmitter",
		root + "type/video_encoder",
		root + "type/audio_encoder",
		root + "name/MockCam",
		root + "hardware/" + strings.ReplaceAll(cfg.Server.DeviceInfo.Model, " ", "%20"),
	}
	if cfg.PTZ.Enabled {
		fixed = append(fixed, root+"type/ptz")
	}
	configurable = cfg.ONVIF.Scopes
	if configurable == nil {
		configurable = []string{root + "location/any"}
	}
	return fixed, configurable
}

type serviceInfo struct{ namespace, path, capabilities string }

func (s *Server) services(cfg config.Config) []serviceInfo {
	list := []serviceInfo{
		{NamespaceDeviceWSDL, "device_service", deviceCapabilities()},
		{NamespaceMediaWSDL, "media_service", `<trt:Capabilities xmlns:trt="` + NamespaceMediaWSDL + `" SnapshotUri="true" Rotation="false" VideoSourceMode="false" OSD="false"><trt:ProfileCapabilities MaximumNumberOfProfiles="32"/><trt:StreamingCapabilities RTPMulticast="` + strconv.FormatBool(multicastAdvertised(cfg)) + `" RTP_TCP="true" RTP_RTSP_TCP="true" NonAggregateControl="false"/></trt:Capabilities>`},
		{NamespaceMedia2WSDL, "media2_service", strings.Replace(media2Capabilities(cfg), "<tr2:Capabilities ", `<tr2:Capabilities xmlns:tr2="`+NamespaceMedia2WSDL+`" `, 1)},
		{namespaceEventsWSDL, "event_service", eventCapabilities("tev:Capabilities xmlns:tev=\"" + namespaceEventsWSDL + "\"")},
		{namespaceImagingWSDL, "imaging_service", `<timg:Capabilities xmlns:timg="` + namespaceImagingWSDL + `" ImageStabilization="false" Presets="false" AdaptablePreset="false"/>`},
		{namespaceDeviceIOWSDL, "deviceio_service", `<tmd:Capabilities xmlns:tmd="` + namespaceDeviceIOWSDL + `" VideoSources="1" VideoOutputs="0" AudioSources="1" AudioOutputs="0" RelayOutputs="0" DigitalInputs="0" SerialPorts="0"/>`},
	}
	if cfg.PTZ.Enabled {
		list = append(list, serviceInfo{NamespacePTZWSDL, "ptz_service", `<tptz:Capabilities xmlns:tptz="` + NamespacePTZWSDL + `" EFlip="false" Reverse="false" GetCompatibleConfigurations="true" MoveStatus="true" StatusPosition="true"/>`})
	}
	return list
}

func deviceCapabilities() string {
	return `<tds:Capabilities xmlns:tds="` + NamespaceDeviceWSDL + `"><tds:Network IPFilter="false" ZeroConfiguration="false" IPVersion6="false" DynDNS="false" Dot11Configuration="false" HostnameFromDHCP="false" NTP="1"/><tds:Security TLS1.0="false" TLS1.1="false" TLS1.2="false" OnboardKeyGeneration="false" AccessPolicyConfig="false" DefaultAccessPolicy="false" Dot1X="false" RemoteUserHandling="false" X.509Token="false" SAMLToken="false" KerberosToken="false" UsernameToken="true" HttpDigest="true" RELToken="false" MaxUsers="16"/><tds:System DiscoveryResolve="true" DiscoveryBye="true" RemoteDiscovery="false" SystemBackup="false" SystemLogging="false" FirmwareUpgrade="false" HttpFirmwareUpgrade="false" HttpSystemBackup="false" HttpSystemLogging="false" HttpSupportInformation="false"/></tds:Capabilities>`
}

func (s *Server) getServices(cfg config.Config, host string, includeCapability bool) string {
	var b strings.Builder
	for _, svc := range s.services(cfg) {
		fmt.Fprintf(&b, `<tds:Service><tds:Namespace>%s</tds:Namespace><tds:XAddr>http://%s:%d/onvif/%s</tds:XAddr>`,
			svc.namespace, host, config.PublicHTTPPort(cfg.Server), svc.path)
		if includeCapability {
			b.WriteString("<tds:Capabilities>" + svc.capabilities + "</tds:Capabilities>")
		}
		major, minor := 2, 0
		switch svc.namespace {
		case NamespaceMedia2WSDL, namespaceEventsWSDL, NamespaceDeviceWSDL:
			major, minor = 18, 6
		}
		fmt.Fprintf(&b, `<tds:Version><tt:Major>%d</tt:Major><tt:Minor>%d</tt:Minor></tds:Version></tds:Service>`, major, minor)
	}
	return responseTDS("GetServices", b.String())
}

// getCapabilities answers the legacy GetCapabilities used by Profile S.
func (s *Server) getCapabilities(cfg config.Config, host string) string {
	addr := func(path string) string {
		return fmt.Sprintf("<tt:XAddr>http://%s:%d/onvif/%s</tt:XAddr>", host, config.PublicHTTPPort(cfg.Server), path)
	}
	ptz := ""
	if cfg.PTZ.Enabled {
		ptz = "<tt:PTZ>" + addr("ptz_service") + "</tt:PTZ>"
	}
	return responseTDS("GetCapabilities", `<tds:Capabilities>`+
		`<tt:Device>`+addr("device_service")+
		`<tt:Network><tt:IPFilter>false</tt:IPFilter><tt:ZeroConfiguration>false</tt:ZeroConfiguration><tt:IPVersion6>false</tt:IPVersion6><tt:DynDNS>false</tt:DynDNS></tt:Network>`+
		`<tt:System><tt:DiscoveryResolve>true</tt:DiscoveryResolve><tt:DiscoveryBye>true</tt:DiscoveryBye><tt:RemoteDiscovery>false</tt:RemoteDiscovery><tt:SystemBackup>false</tt:SystemBackup><tt:SystemLogging>false</tt:SystemLogging><tt:FirmwareUpgrade>false</tt:FirmwareUpgrade><tt:SupportedVersions><tt:Major>18</tt:Major><tt:Minor>6</tt:Minor></tt:SupportedVersions></tt:System>`+
		`<tt:IO><tt:InputConnectors>0</tt:InputConnectors><tt:RelayOutputs>0</tt:RelayOutputs></tt:IO>`+
		`</tt:Device>`+
		`<tt:Events>`+addr("event_service")+`<tt:WSSubscriptionPolicySupport>true</tt:WSSubscriptionPolicySupport><tt:WSPullPointSupport>true</tt:WSPullPointSupport><tt:WSPausableSubscriptionManagerInterfaceSupport>false</tt:WSPausableSubscriptionManagerInterfaceSupport></tt:Events>`+
		`<tt:Imaging>`+addr("imaging_service")+`</tt:Imaging>`+
		`<tt:Media>`+addr("media_service")+`<tt:StreamingCapabilities><tt:RTPMulticast>`+strconv.FormatBool(multicastAdvertised(cfg))+`</tt:RTPMulticast><tt:RTP_TCP>true</tt:RTP_TCP><tt:RTP_RTSP_TCP>true</tt:RTP_RTSP_TCP></tt:StreamingCapabilities></tt:Media>`+
		ptz+
		`<tt:Extension><tt:DeviceIO>`+addr("deviceio_service")+`<tt:VideoSources>1</tt:VideoSources><tt:VideoOutputs>0</tt:VideoOutputs><tt:AudioSources>1</tt:AudioSources><tt:AudioOutputs>0</tt:AudioOutputs><tt:RelayOutputs>0</tt:RelayOutputs></tt:DeviceIO></tt:Extension>`+
		`</tds:Capabilities>`)
}

func dateTimeXML(elem string, t time.Time) string {
	return fmt.Sprintf(`<tt:%[1]s><tt:Time><tt:Hour>%d</tt:Hour><tt:Minute>%d</tt:Minute><tt:Second>%d</tt:Second></tt:Time><tt:Date><tt:Year>%d</tt:Year><tt:Month>%d</tt:Month><tt:Day>%d</tt:Day></tt:Date></tt:%[1]s>`,
		elem, t.Hour(), t.Minute(), t.Second(), t.Year(), int(t.Month()), t.Day())
}

// device handles the Device service operations beyond the static ones. ok is
// false for unknown actions.
func (s *Server) device(action string, req *node, host string) (resp string, ok bool, err error) {
	cfg := s.cfgMgr.Get()
	update := func(fn func(c *config.Config)) {
		err = s.cfgMgr.UpdateONVIF(fn)
		resp = responseTDS(action, "")
	}
	net1 := cfg.ONVIF.Network
	invalid := func(reason string) error { return senderFault("ter:InvalidArgVal", reason) }

	switch action {
	case "GetServices":
		resp = s.getServices(cfg, host, req.boolean("IncludeCapability"))
	case "GetCapabilities":
		resp = s.getCapabilities(cfg, host)
	case "GetServiceCapabilities":
		resp = responseTDS(action, strings.Replace(deviceCapabilities(), ` xmlns:tds="`+NamespaceDeviceWSDL+`"`, "", 1))
	case "GetEndpointReference":
		resp = responseTDS(action, "<tds:GUID>urn:uuid:"+DeviceUUID(cfg.Server.DeviceInfo.SerialNumber)+"</tds:GUID>")

	case "GetSystemDateAndTime":
		t := s.deviceNow().UTC()
		ts := cfg.ONVIF.Time
		kind, zone := ts.Type, ts.TimeZone
		if kind == "" {
			kind = "Manual"
		}
		if zone == "" {
			zone = "UTC0"
		}
		resp = responseTDS(action, fmt.Sprintf(`<tds:SystemDateAndTime><tt:DateTimeType>%s</tt:DateTimeType><tt:DaylightSavings>%t</tt:DaylightSavings><tt:TimeZone><tt:TZ>%s</tt:TZ></tt:TimeZone>%s%s</tds:SystemDateAndTime>`,
			kind, ts.DaylightSavings, xmlEscape(zone), dateTimeXML("UTCDateTime", t), dateTimeXML("LocalDateTime", t)))
	case "SetSystemDateAndTime":
		kind := req.str("DateTimeType")
		if kind != "Manual" && kind != "NTP" {
			return "", true, invalid("DateTimeType must be Manual or NTP")
		}
		zone := req.str("TimeZone", "TZ")
		if zone != "" && !validTimeZone(zone) {
			return "", true, senderFault("ter:InvalidArgVal/ter:InvalidTimeZone", "Not a POSIX time zone: "+zone)
		}
		offset := int64(0)
		if kind == "Manual" {
			utc := req.child("UTCDateTime")
			if utc != nil {
				part := func(group, name string) int {
					v, convErr := strconv.Atoi(utc.str(group, name))
					if convErr != nil {
						return -1
					}
					return v
				}
				y, mo, d := part("Date", "Year"), part("Date", "Month"), part("Date", "Day")
				h, mi, sec := part("Time", "Hour"), part("Time", "Minute"), part("Time", "Second")
				if y < 1970 || y > 9999 || mo < 1 || mo > 12 || d < 1 || d > 31 || h < 0 || h > 23 || mi < 0 || mi > 59 || sec < 0 || sec > 61 {
					return "", true, senderFault("ter:InvalidArgVal/ter:InvalidDateTime", "Invalid date or time")
				}
				set := time.Date(y, time.Month(mo), d, h, mi, sec, 0, time.UTC)
				offset = int64(set.Sub(s.now()).Round(time.Second) / time.Second)
			}
		}
		update(func(c *config.Config) {
			c.ONVIF.Time = config.TimeSettings{Type: kind, DaylightSavings: req.boolean("DaylightSavings"), TimeZone: zone, OffsetSeconds: offset}
		})

	case "SystemReboot":
		log.Printf("[onvif] SystemReboot requested")
		s.announce(false)
		s.backend.Reboot()
		s.announce(true)
		resp = responseTDS(action, "<tds:Message>Rebooting</tds:Message>")
	case "SetSystemFactoryDefault":
		kind := req.str("FactoryDefault")
		if kind != "Hard" && kind != "Soft" {
			return "", true, invalid("FactoryDefault must be Hard or Soft")
		}
		if err = s.cfgMgr.ResetToDefaults(); err == nil && kind == "Soft" {
			// A soft reset keeps the network-related and account settings.
			previous := cfg
			err = s.cfgMgr.UpdateONVIF(func(c *config.Config) {
				c.Server = previous.Server
				c.ONVIF.Network = previous.ONVIF.Network
				c.ONVIF.Users = previous.ONVIF.Users
			})
		}
		if err == nil {
			s.backend.ApplyFactoryDefault()
		}
		resp = responseTDS(action, "")

	case "GetScopes":
		fixed, configurable := scopes(cfg)
		var b strings.Builder
		for _, group := range []struct {
			def   string
			items []string
		}{{"Fixed", fixed}, {"Configurable", configurable}} {
			for _, item := range group.items {
				fmt.Fprintf(&b, `<tds:Scopes><tt:ScopeDef>%s</tt:ScopeDef><tt:ScopeItem>%s</tt:ScopeItem></tds:Scopes>`, group.def, xmlEscape(item))
			}
		}
		resp = responseTDS(action, b.String())
	case "SetScopes", "AddScopes", "RemoveScopes":
		tag := map[string]string{"SetScopes": "Scopes", "AddScopes": "ScopeItem", "RemoveScopes": "ScopeItem"}[action]
		items := req.strs(tag)
		fixed, current := scopes(cfg)
		for _, item := range items {
			if slices.Contains(fixed, item) {
				if action == "RemoveScopes" {
					return "", true, senderFault("ter:OperationProhibited/ter:FixedScope", "Fixed scopes cannot be removed")
				}
				return "", true, senderFault("ter:OperationProhibited/ter:ScopeOverwrite", "Fixed scopes cannot be overwritten")
			}
			if item == "" || len(item) > 256 || strings.ContainsAny(item, " \t\r\n<>") {
				return "", true, invalid("Invalid scope")
			}
		}
		next := slices.Clone(current)
		switch action {
		case "SetScopes":
			next = slices.Clone(items)
		case "AddScopes":
			for _, item := range items {
				if !slices.Contains(next, item) {
					next = append(next, item)
				}
			}
		case "RemoveScopes":
			for _, item := range items {
				if !slices.Contains(current, item) {
					return "", true, senderFault("ter:InvalidArgVal/ter:NoScope", "No such scope: "+item)
				}
			}
			next = slices.DeleteFunc(next, func(x string) bool { return slices.Contains(items, x) })
		}
		if len(next) > 32 {
			return "", true, senderFault("ter:Action/ter:TooManyScopes", "Too many scopes")
		}
		if next == nil {
			next = []string{}
		}
		update(func(c *config.Config) { c.ONVIF.Scopes = next })
		s.announce(true)
		if action == "RemoveScopes" {
			var b strings.Builder
			for _, item := range items {
				b.WriteString("<tds:ScopeItem>" + xmlEscape(item) + "</tds:ScopeItem>")
			}
			resp = responseTDS(action, b.String())
		}

	case "GetDiscoveryMode":
		mode := cfg.ONVIF.DiscoveryMode
		if mode == "" {
			mode = "Discoverable"
		}
		resp = responseTDS(action, "<tds:DiscoveryMode>"+mode+"</tds:DiscoveryMode>")
	case "SetDiscoveryMode":
		mode := req.str("DiscoveryMode")
		if mode != "Discoverable" && mode != "NonDiscoverable" {
			return "", true, invalid("Unknown discovery mode")
		}
		update(func(c *config.Config) { c.ONVIF.DiscoveryMode = mode })
		s.announce(true)

	case "GetHostname":
		name := net1.Hostname
		if name == "" {
			name = "MockCam"
		}
		resp = responseTDS(action, fmt.Sprintf(`<tds:HostnameInformation><tt:FromDHCP>%t</tt:FromDHCP><tt:Name>%s</tt:Name></tds:HostnameInformation>`, net1.HostnameFromDHCP, xmlEscape(name)))
	case "SetHostname":
		name := req.str("Name")
		if !validHostname(name) {
			return "", true, senderFault("ter:InvalidArgVal/ter:InvalidHostname", "Invalid hostname: "+name)
		}
		update(func(c *config.Config) { c.ONVIF.Network.Hostname, c.ONVIF.Network.HostnameFromDHCP = name, false })
	case "SetHostnameFromDHCP":
		from := req.boolean("FromDHCP")
		update(func(c *config.Config) { c.ONVIF.Network.HostnameFromDHCP = from })
		resp = responseTDS(action, "<tds:RebootNeeded>false</tds:RebootNeeded>")

	case "GetDNS":
		var b strings.Builder
		fmt.Fprintf(&b, `<tds:DNSInformation><tt:FromDHCP>%t</tt:FromDHCP>`, net1.DNSFromDHCP)
		for _, d := range net1.SearchDomains {
			b.WriteString("<tt:SearchDomain>" + xmlEscape(d) + "</tt:SearchDomain>")
		}
		elem := "DNSManual"
		if net1.DNSFromDHCP {
			elem = "DNSFromDHCP"
		}
		for _, addr := range net1.DNSServers {
			fmt.Fprintf(&b, `<tt:%[1]s><tt:Type>IPv4</tt:Type><tt:IPv4Address>%[2]s</tt:IPv4Address></tt:%[1]s>`, elem, addr)
		}
		b.WriteString("</tds:DNSInformation>")
		resp = responseTDS(action, b.String())
	case "SetDNS":
		servers, ipErr := ipv4List(req.all("DNSManual"))
		if ipErr != nil {
			return "", true, senderFault("ter:InvalidArgVal/ter:InvalidIPv4Address", ipErr.Error())
		}
		domains := req.strs("SearchDomain")
		from := req.boolean("FromDHCP")
		update(func(c *config.Config) {
			c.ONVIF.Network.DNSFromDHCP, c.ONVIF.Network.DNSServers, c.ONVIF.Network.SearchDomains = from, servers, domains
		})

	case "GetNTP":
		var b strings.Builder
		fmt.Fprintf(&b, `<tds:NTPInformation><tt:FromDHCP>%t</tt:FromDHCP>`, net1.NTPFromDHCP)
		for _, server := range net1.NTPServers {
			if ip := net.ParseIP(server); ip != nil {
				fmt.Fprintf(&b, `<tt:NTPManual><tt:Type>IPv4</tt:Type><tt:IPv4Address>%s</tt:IPv4Address></tt:NTPManual>`, server)
			} else {
				fmt.Fprintf(&b, `<tt:NTPManual><tt:Type>DNS</tt:Type><tt:DNSname>%s</tt:DNSname></tt:NTPManual>`, xmlEscape(server))
			}
		}
		b.WriteString("</tds:NTPInformation>")
		resp = responseTDS(action, b.String())
	case "SetNTP":
		var servers []string
		for _, n := range req.all("NTPManual") {
			if v := n.str("IPv4Address"); v != "" {
				if ip := net.ParseIP(v); ip == nil || ip.To4() == nil {
					return "", true, senderFault("ter:InvalidArgVal/ter:InvalidIPv4Address", "Invalid address: "+v)
				}
				servers = append(servers, v)
			} else if v := n.str("DNSname"); v != "" {
				if !validHostname(v) {
					return "", true, senderFault("ter:InvalidArgVal/ter:InvalidDnsName", "Invalid name: "+v)
				}
				servers = append(servers, v)
			}
		}
		from := req.boolean("FromDHCP")
		update(func(c *config.Config) { c.ONVIF.Network.NTPFromDHCP, c.ONVIF.Network.NTPServers = from, servers })

	case "GetNetworkInterfaces":
		address := net1.Address
		if address == "" {
			address = "0.0.0.0"
			if ip := net.ParseIP(host); ip != nil && ip.To4() != nil {
				address = ip.String()
			}
		}
		prefix, mtu := net1.PrefixLength, net1.MTU
		if prefix == 0 {
			prefix = 24
		}
		if mtu == 0 {
			mtu = 1500
		}
		resp = responseTDS(action, fmt.Sprintf(`<tds:NetworkInterfaces token="eth0"><tt:Enabled>true</tt:Enabled><tt:Info><tt:Name>eth0</tt:Name><tt:HwAddress>02:4d:4f:43:4b:01</tt:HwAddress><tt:MTU>%d</tt:MTU></tt:Info><tt:IPv4><tt:Enabled>true</tt:Enabled><tt:Config><tt:Manual><tt:Address>%s</tt:Address><tt:PrefixLength>%d</tt:PrefixLength></tt:Manual><tt:DHCP>%t</tt:DHCP></tt:Config></tt:IPv4></tds:NetworkInterfaces>`,
			mtu, address, prefix, net1.DHCP))
	case "SetNetworkInterfaces":
		if token := req.str("InterfaceToken"); token != "eth0" {
			return "", true, senderFault("ter:InvalidArgVal/ter:InvalidNetworkInterface", "No such interface: "+token)
		}
		iface := req.child("NetworkInterface")
		next := net1
		if mtu, has := iface.num("MTU"); has {
			if mtu < 576 || mtu > 9000 {
				return "", true, senderFault("ter:InvalidArgVal/ter:InvalidMtuValue", "MTU out of range")
			}
			next.MTU = int(mtu)
		}
		if ipv4 := iface.child("IPv4"); ipv4 != nil {
			if ipv4.has("DHCP") {
				next.DHCP = ipv4.boolean("DHCP")
			}
			if manual := ipv4.child("Manual"); manual != nil {
				addr := manual.str("Address")
				if ip := net.ParseIP(addr); ip == nil || ip.To4() == nil {
					return "", true, senderFault("ter:InvalidArgVal/ter:InvalidIPv4Address", "Invalid address: "+addr)
				}
				prefix, has := manual.num("PrefixLength")
				if !has || prefix < 1 || prefix > 32 {
					return "", true, invalid("Invalid prefix length")
				}
				next.Address, next.PrefixLength = addr, int(prefix)
			}
		}
		update(func(c *config.Config) { c.ONVIF.Network = next })
		resp = responseTDS(action, "<tds:RebootNeeded>false</tds:RebootNeeded>")

	case "GetNetworkProtocols":
		enabled := func(b *bool) bool { return b == nil || *b }
		var b strings.Builder
		for _, p := range []struct {
			name    string
			enabled bool
			port    int
		}{
			{"HTTP", enabled(net1.HTTPEnabled), config.PublicHTTPPort(cfg.Server)},
			{"HTTPS", false, 443},
			{"RTSP", enabled(net1.RTSPEnabled), config.PublicRTSPPort(cfg.Server)},
		} {
			fmt.Fprintf(&b, `<tds:NetworkProtocols><tt:Name>%s</tt:Name><tt:Enabled>%t</tt:Enabled><tt:Port>%d</tt:Port></tds:NetworkProtocols>`, p.name, p.enabled, p.port)
		}
		resp = responseTDS(action, b.String())
	case "SetNetworkProtocols":
		// The listeners are fixed by the server settings, so only requests that
		// describe the running state are accepted.
		for _, p := range req.all("NetworkProtocols") {
			name, on := p.str("Name"), p.boolean("Enabled")
			port, hasPort := p.num("Port")
			want := map[string]int{"HTTP": config.PublicHTTPPort(cfg.Server), "RTSP": config.PublicRTSPPort(cfg.Server), "HTTPS": 443}[name]
			switch {
			case want == 0:
				return "", true, senderFault("ter:InvalidArgVal/ter:ServiceNotSupported", "Unknown protocol: "+name)
			case name == "HTTPS" && on:
				return "", true, senderFault("ter:InvalidArgVal/ter:ServiceNotSupported", "HTTPS is not supported")
			case name != "HTTPS" && (!on || (hasPort && int(port) != want)):
				return "", true, senderFault("ter:InvalidArgVal/ter:PortAlreadyInUse", "HTTP and RTSP ports are set in the server configuration")
			}
		}
		resp = responseTDS(action, "")

	case "GetNetworkDefaultGateway":
		var b strings.Builder
		b.WriteString("<tds:NetworkGateway>")
		for _, g := range net1.Gateways {
			b.WriteString("<tt:IPv4Address>" + g + "</tt:IPv4Address>")
		}
		b.WriteString("</tds:NetworkGateway>")
		resp = responseTDS(action, b.String())
	case "SetNetworkDefaultGateway":
		var gateways []string
		for _, v := range req.strs("IPv4Address") {
			if ip := net.ParseIP(v); ip == nil || ip.To4() == nil {
				return "", true, senderFault("ter:InvalidArgVal/ter:InvalidGatewayAddress", "Invalid address: "+v)
			}
			gateways = append(gateways, v)
		}
		update(func(c *config.Config) { c.ONVIF.Network.Gateways = gateways })

	case "GetUsers":
		var b strings.Builder
		user := func(name, level string) {
			fmt.Fprintf(&b, `<tds:User><tt:Username>%s</tt:Username><tt:UserLevel>%s</tt:UserLevel></tds:User>`, xmlEscape(name), level)
		}
		user(cfg.Server.AuthUser, config.LevelAdministrator)
		for _, u := range cfg.ONVIF.Users {
			user(u.Username, u.Level)
		}
		resp = responseTDS(action, b.String())
	case "CreateUsers", "SetUser", "DeleteUsers":
		resp = responseTDS(action, "")
		err = s.changeUsers(cfg, action, req)

	case "GetWsdlUrl":
		resp = responseTDS(action, "<tds:WsdlUrl>http://www.onvif.org/</tds:WsdlUrl>")
	default:
		return "", false, nil
	}
	return resp, true, err
}

func (s *Server) changeUsers(cfg config.Config, action string, req *node) error {
	users := slices.Clone(cfg.ONVIF.Users)
	admin := cfg.Server.AuthUser
	adminPass := cfg.Server.AuthPass
	find := func(name string) int {
		return slices.IndexFunc(users, func(u config.User) bool { return u.Username == name })
	}
	fault := func(subcode, reason string) error { return senderFault(subcode, reason) }

	if action == "DeleteUsers" {
		for _, name := range req.strs("Username") {
			if name == admin {
				return fault("ter:InvalidArgVal/ter:FixedUser", "The administrator account cannot be deleted")
			}
			i := find(name)
			if i < 0 {
				return fault("ter:InvalidArgVal/ter:UsernameMissing", "No such user: "+name)
			}
			users = slices.Delete(users, i, i+1)
		}
	} else {
		for _, n := range req.all("User") {
			u := config.User{Username: n.str("Username"), Password: n.str("Password"), Level: n.str("UserLevel")}
			if u.Username == "" || len(u.Username) > 32 || strings.ContainsAny(u.Username, "\":<>&") {
				return fault("ter:OperationProhibited/ter:UsernameTooLong", "Invalid username")
			}
			if len(u.Password) > 64 {
				return fault("ter:OperationProhibited/ter:PasswordTooLong", "Password is too long")
			}
			if u.Level != config.LevelAdministrator && u.Level != config.LevelOperator && u.Level != config.LevelUser {
				return fault("ter:OperationProhibited/ter:UserLevelNotAllowed", "Unsupported user level: "+u.Level)
			}
			i := find(u.Username)
			switch {
			case action == "CreateUsers":
				if i >= 0 || u.Username == admin {
					return fault("ter:OperationProhibited/ter:UsernameClash", "The user already exists: "+u.Username)
				}
				if len(u.Password) < 4 {
					return fault("ter:OperationProhibited/ter:PasswordTooWeak", "Password is too short")
				}
				if len(users)+1 >= maxUsers {
					return fault("ter:Action/ter:TooManyUsers", "Too many users")
				}
				users = append(users, u)
			case u.Username == admin:
				if u.Level != config.LevelAdministrator {
					return fault("ter:InvalidArgVal/ter:FixedUser", "The administrator level cannot be changed")
				}
				if u.Password != "" {
					adminPass = u.Password
				}
			case i >= 0:
				if u.Password == "" {
					u.Password = users[i].Password
				}
				users[i] = u
			default:
				return fault("ter:InvalidArgVal/ter:UsernameMissing", "No such user: "+u.Username)
			}
		}
	}
	return s.cfgMgr.UpdateONVIF(func(c *config.Config) {
		c.ONVIF.Users = users
		c.Server.AuthPass = adminPass
	})
}

func ipv4List(nodes []*node) ([]string, error) {
	var out []string
	for _, n := range nodes {
		v := n.str("IPv4Address")
		if ip := net.ParseIP(v); ip == nil || ip.To4() == nil {
			return nil, fmt.Errorf("invalid IPv4 address: %q", v)
		}
		out = append(out, v)
	}
	return out, nil
}

func validHostname(name string) bool {
	if name == "" || len(name) > 253 {
		return false
	}
	for _, label := range strings.Split(name, ".") {
		if label == "" || len(label) > 63 || label[0] == '-' || label[len(label)-1] == '-' {
			return false
		}
		for _, r := range label {
			if !(r == '-' || r >= '0' && r <= '9' || r >= 'a' && r <= 'z' || r >= 'A' && r <= 'Z') {
				return false
			}
		}
	}
	return true
}

// validTimeZone does a light check of a POSIX TZ string such as "JST-9".
func validTimeZone(tz string) bool {
	if len(tz) < 3 || len(tz) > 64 {
		return false
	}
	letters := 0
	for _, r := range tz {
		if r >= 'a' && r <= 'z' || r >= 'A' && r <= 'Z' {
			letters++
			continue
		}
		break
	}
	return letters >= 3 || tz[0] == '<'
}
