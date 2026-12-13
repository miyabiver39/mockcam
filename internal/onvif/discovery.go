package onvif

import (
	"bytes"
	"context"
	"encoding/xml"
	"fmt"
	"log"
	"net"
	"os"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/google/uuid"
	"golang.org/x/net/ipv4"

	"mockcam/internal/config"
)

// DiscoveryServer handles ONVIF WS-Discovery (UDP 3702).
type DiscoveryServer struct {
	cfgMgr *config.Manager
	conn   *net.UDPConn
	ctx    context.Context
	cancel context.CancelFunc
	wg     sync.WaitGroup

	instance int64
	sequence atomic.Uint64
}

// NewDiscoveryServer creates a new WS-Discovery listener.
func NewDiscoveryServer(cfgMgr *config.Manager) *DiscoveryServer {
	ctx, cancel := context.WithCancel(context.Background())
	return &DiscoveryServer{
		cfgMgr:   cfgMgr,
		ctx:      ctx,
		cancel:   cancel,
		instance: time.Now().Unix(),
	}
}

// Start begins listening on UDP 3702 multicast 239.255.255.250.
func (d *DiscoveryServer) Start() error {
	cfg := d.cfgMgr.Get()
	port := cfg.Server.ONVIFPort
	if port <= 0 {
		port = 3702
	}

	multicastAddr := &net.UDPAddr{
		IP:   net.ParseIP("239.255.255.250"),
		Port: port,
	}

	conn, err := net.ListenMulticastUDP("udp4", nil, multicastAddr)
	if err != nil {
		return fmt.Errorf("failed to listen on WS-Discovery multicast: %w", err)
	}

	d.conn = conn
	joinInterfaces(conn, multicastAddr.IP)
	d.wg.Add(1)
	go func() {
		defer d.wg.Done()
		d.listenLoop()
	}()

	log.Printf("[onvif] WS-Discovery listening on 239.255.255.250:%d", port)
	d.Announce(true)
	return nil
}

// joinInterfaces subscribes to the discovery group on every multicast
// interface. ListenMulticastUDP alone joins only the system default, which on a
// host with virtual adapters is often not the LAN the VMS probes from.
func joinInterfaces(conn *net.UDPConn, group net.IP) {
	interfaces, err := net.Interfaces()
	if err != nil {
		return
	}
	pc := ipv4.NewPacketConn(conn)
	for i := range interfaces {
		ifc := &interfaces[i]
		if ifc.Flags&net.FlagUp == 0 || ifc.Flags&net.FlagMulticast == 0 {
			continue
		}
		// The default interface is already joined; its error is expected.
		_ = pc.JoinGroup(ifc, &net.UDPAddr{IP: group})
	}
}

// Close says Bye and stops the WS-Discovery server.
func (d *DiscoveryServer) Close() {
	d.Announce(false)
	d.cancel()
	if d.conn != nil {
		_ = d.conn.Close()
	}
	d.wg.Wait()
	log.Println("[onvif] WS-Discovery listener stopped")
}

func (d *DiscoveryServer) listenLoop() {
	buf := make([]byte, 8192)
	for {
		select {
		case <-d.ctx.Done():
			return
		default:
		}

		n, src, err := d.conn.ReadFromUDP(buf)
		if err != nil {
			select {
			case <-d.ctx.Done():
				return
			default:
				continue
			}
		}

		payload := buf[:n]
		if d.isProbe(payload) || isResolve(payload) {
			// The read buffer is reused, so the handler gets its own copy.
			go d.handleProbe(bytes.Clone(payload), src)
		}
	}
}

func (d *DiscoveryServer) isProbe(data []byte) bool { return IsProbe(data) }

// IsProbe reports whether a UDP datagram looks like a WS-Discovery Probe.
func IsProbe(data []byte) bool {
	str := string(data)
	return strings.Contains(str, "http://schemas.xmlsoap.org/ws/2005/04/discovery/Probe") ||
		(strings.Contains(str, "Probe") && strings.Contains(str, "discovery"))
}

func (d *DiscoveryServer) handleProbe(data []byte, src *net.UDPAddr) {
	cfg := d.cfgMgr.Get()
	if !discoverable(cfg) {
		return
	}
	localIP := advertisedIP(src.IP)

	var fullPayload []byte
	var err error
	switch {
	case isResolve(data):
		if fullPayload = buildResolveMatches(data, localIP, cfg); fullPayload == nil {
			return
		}
	case probeMatches(data, cfg):
		fullPayload, err = BuildProbeMatches(data, localIP, cfg)
	default:
		return
	}
	if err != nil {
		log.Printf("[onvif] Failed to build ProbeMatches: %v", err)
		return
	}

	if _, err := d.conn.WriteToUDP(fullPayload, src); err != nil {
		log.Printf("[onvif] Failed to send ProbeMatches to %s: %v", src.String(), err)
		return
	}
	log.Printf("[onvif] Sent discovery reply to %s (XAddrs: http://%s:%d/onvif/device_service)", src.String(), localIP, config.PublicHTTPPort(cfg.Server))
}

// ProbeMessageID extracts the WS-Addressing MessageID from a Probe so the
// reply can reference it in RelatesTo. A placeholder is returned when the
// probe cannot be parsed, which keeps lenient clients working.
func ProbeMessageID(probe []byte) string {
	var env ProbeEnvelope
	if err := xml.Unmarshal(probe, &env); err == nil && env.Header.MessageID != "" {
		return env.Header.MessageID
	}
	return "urn:uuid:00000000-0000-0000-0000-000000000000"
}

// BuildProbeMatches renders the WS-Discovery ProbeMatches reply for a Probe
// received from a client, advertising the device service at localIP.
func BuildProbeMatches(probe []byte, localIP string, cfg config.Config) ([]byte, error) {
	xAddr := fmt.Sprintf("http://%s:%d/onvif/device_service", localIP, config.PublicHTTPPort(cfg.Server))

	resp := ProbeMatchesEnvelope{
		SoapAttr: "http://www.w3.org/2003/05/soap-envelope",
		WsaAttr:  "http://schemas.xmlsoap.org/ws/2004/08/addressing",
		DAttr:    "http://schemas.xmlsoap.org/ws/2005/04/discovery",
		// Types uses the dn:/tds: prefixes, so both must be declared.
		DnAttr:  NamespaceNetworkWSDL,
		TdsAttr: NamespaceDeviceWSDL,
	}
	resp.Header.WsaAction = "http://schemas.xmlsoap.org/ws/2005/04/discovery/ProbeMatches"
	resp.Header.WsaMessageID = fmt.Sprintf("urn:uuid:%s", uuid.New().String())
	resp.Header.WsaRelatesTo = ProbeMessageID(probe)
	resp.Header.WsaTo = "http://schemas.xmlsoap.org/ws/2004/08/addressing/role/anonymous"

	item := ProbeMatchItem{
		Types:           "dn:NetworkVideoTransmitter tds:Device",
		Scopes:          scopeList(cfg),
		XAddrs:          xAddr,
		MetadataVersion: 1,
	}
	item.EndpointReference.Address = "urn:uuid:" + DeviceUUID(cfg.Server.DeviceInfo.SerialNumber)
	resp.Body.ProbeMatches.ProbeMatch = []ProbeMatchItem{item}

	respBytes, err := xml.MarshalIndent(resp, "", "  ")
	if err != nil {
		return nil, err
	}
	return append([]byte(xml.Header), respBytes...), nil
}

const (
	nsDiscovery  = "http://schemas.xmlsoap.org/ws/2005/04/discovery"
	nsAddressing = "http://schemas.xmlsoap.org/ws/2004/08/addressing"
)

func discoverable(cfg config.Config) bool { return cfg.ONVIF.DiscoveryMode != "NonDiscoverable" }

func scopeList(cfg config.Config) string {
	fixed, configurable := scopes(cfg)
	return strings.Join(append(fixed, configurable...), " ")
}

func endpointAddress(cfg config.Config) string {
	return "urn:uuid:" + DeviceUUID(cfg.Server.DeviceInfo.SerialNumber)
}

func isResolve(data []byte) bool {
	return bytes.Contains(data, []byte(nsDiscovery+"/Resolve<"))
}

// scopeMatches applies RFC 3986 segment prefix matching.
func scopeMatches(wanted, have string) bool {
	wanted = strings.TrimSuffix(wanted, "/")
	return have == wanted || strings.HasPrefix(have, wanted+"/")
}

// probeMatches reports whether the device satisfies the Types and Scopes of a
// Probe. A probe that cannot be parsed matches, for lenient clients.
func probeMatches(probe []byte, cfg config.Config) bool {
	var env ProbeEnvelope
	if err := xml.Unmarshal(probe, &env); err != nil {
		return true
	}
	for _, t := range strings.Fields(env.Body.Probe.Types) {
		local := t[strings.LastIndex(t, ":")+1:]
		if local != "NetworkVideoTransmitter" && local != "Device" {
			return false
		}
	}
	have := strings.Fields(scopeList(cfg))
	for _, wanted := range strings.Fields(env.Body.Probe.Scopes) {
		if !slices.ContainsFunc(have, func(h string) bool { return scopeMatches(wanted, h) }) {
			return false
		}
	}
	return true
}

func discoveryMessage(action, to, relatesTo, sequence, body string) []byte {
	if relatesTo != "" {
		relatesTo = "<a:RelatesTo>" + xmlEscape(relatesTo) + "</a:RelatesTo>"
	}
	return []byte(fmt.Sprintf(`<?xml version="1.0" encoding="UTF-8"?><s:Envelope xmlns:s="%s" xmlns:a="%s" xmlns:d="%s" xmlns:dn="%s" xmlns:tds="%s"><s:Header><a:Action>%s/%s</a:Action><a:MessageID>urn:uuid:%s</a:MessageID><a:To>%s</a:To>%s%s</s:Header><s:Body>%s</s:Body></s:Envelope>`,
		NamespaceSOAPEnv, nsAddressing, nsDiscovery, NamespaceNetworkWSDL, NamespaceDeviceWSDL,
		nsDiscovery, action, uuid.New().String(), to, relatesTo, sequence, body))
}

func deviceDescription(cfg config.Config, localIP string) string {
	return fmt.Sprintf(`<a:EndpointReference><a:Address>%s</a:Address></a:EndpointReference><d:Types>dn:NetworkVideoTransmitter tds:Device</d:Types><d:Scopes>%s</d:Scopes><d:XAddrs>http://%s:%d/onvif/device_service</d:XAddrs><d:MetadataVersion>1</d:MetadataVersion>`,
		endpointAddress(cfg), xmlEscape(scopeList(cfg)), localIP, config.PublicHTTPPort(cfg.Server))
}

// buildResolveMatches answers a Resolve for this device, or returns nil.
func buildResolveMatches(data []byte, localIP string, cfg config.Config) []byte {
	if !bytes.Contains(data, []byte(endpointAddress(cfg))) {
		return nil
	}
	return discoveryMessage("ResolveMatches", nsAddressing+"/role/anonymous", ProbeMessageID(data), "",
		"<d:ResolveMatches><d:ResolveMatch>"+deviceDescription(cfg, localIP)+"</d:ResolveMatch></d:ResolveMatches>")
}

// Announce multicasts Hello (online) or Bye. Nothing is sent before Start or
// while the device is not discoverable.
func (d *DiscoveryServer) Announce(online bool) {
	cfg := d.cfgMgr.Get()
	if d.conn == nil || !discoverable(cfg) {
		return
	}
	port := cfg.Server.ONVIFPort
	if port <= 0 {
		port = 3702
	}
	dest := &net.UDPAddr{IP: net.ParseIP("239.255.255.250"), Port: port}
	action, body := "Bye", "<d:Bye><a:EndpointReference><a:Address>"+endpointAddress(cfg)+"</a:Address></a:EndpointReference></d:Bye>"
	if online {
		action, body = "Hello", "<d:Hello>"+deviceDescription(cfg, advertisedIP(dest.IP))+"</d:Hello>"
	}
	sequence := fmt.Sprintf(`<d:AppSequence InstanceId="%d" MessageNumber="%d"/>`, d.instance, d.sequence.Add(1))
	message := discoveryMessage(action, "urn:schemas-xmlsoap-org:ws:2005:04:discovery", "", sequence, body)
	if _, err := d.conn.WriteToUDP(message, dest); err != nil {
		log.Printf("[onvif] Failed to send %s: %v", action, err)
	}
}

// DeviceUUID derives the stable WS-Discovery endpoint UUID (RFC 4122 v5)
// from the configured serial number, so the address is a real UUID and
// survives restarts.
func DeviceUUID(serial string) string {
	return uuid.NewSHA1(uuid.NameSpaceOID, []byte("mockcam:"+serial)).String()
}

// advertisedIP is the host put into discovery messages sent to dest: the
// configured public host, or the local address that routes to dest.
func advertisedIP(dest net.IP) string {
	if host := os.Getenv(config.PublicHostEnv); host != "" {
		return host
	}
	return getOutboundIP(dest)
}

func getOutboundIP(dest net.IP) string {
	conn, err := net.Dial("udp", fmt.Sprintf("%s:80", dest.String()))
	if err != nil {
		return "127.0.0.1"
	}
	defer conn.Close()

	localAddr := conn.LocalAddr().(*net.UDPAddr)
	return localAddr.IP.String()
}
