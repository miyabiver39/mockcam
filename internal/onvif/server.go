package onvif

import (
	"bytes"
	"encoding/xml"
	"errors"
	"fmt"
	"io"
	"log"
	"net"
	"net/http"
	"strconv"
	"strings"
	"sync"
	"time"

	"mockcam/internal/auth"
	"mockcam/internal/config"
	"mockcam/internal/events"
)

// Server coordinates the ONVIF SOAP services.
type Server struct {
	cfgMgr        *config.Manager
	auth          *auth.Authenticator
	ptz           *PTZController
	deviceHandler *DeviceHandler
	mediaHandler  *MediaHandler
	ptzHandler    *PTZHandler
	now           func() time.Time

	events    *events.Bus
	backend   Backend
	subs      *subscriptions
	announcer func(online bool)
	metadata  func([]byte)
	wg        sync.WaitGroup
}

// NewServer creates a new ONVIF SOAP Server.
func NewServer(cfgMgr *config.Manager, authenticator *auth.Authenticator, ptz *PTZController) *Server {
	bus := events.NewBus()
	return &Server{
		events:        bus,
		backend:       configBackend{cfgMgr},
		subs:          newSubscriptions(bus),
		cfgMgr:        cfgMgr,
		auth:          authenticator,
		ptz:           ptz,
		deviceHandler: NewDeviceHandler(cfgMgr),
		mediaHandler:  NewMediaHandler(cfgMgr),
		ptzHandler:    NewPTZHandler(cfgMgr, ptz),
		now:           time.Now,
	}
}

// Events returns the device event bus.
func (s *Server) Events() *events.Bus { return s.events }

// SetBackend installs the implementation of write side effects. Call it before
// serving requests.
func (s *Server) SetBackend(b Backend) { s.backend = b }

// SetAnnouncer installs the WS-Discovery Hello / Bye sender.
func (s *Server) SetAnnouncer(fn func(online bool)) { s.announcer = fn }

func (s *Server) announce(online bool) {
	if s.announcer != nil {
		s.announcer(online)
	}
}

// RegisterRoutes registers ONVIF SOAP endpoints on an http.ServeMux.
func (s *Server) RegisterRoutes(mux *http.ServeMux) {
	mux.HandleFunc("/onvif/device_service", s.handleDeviceService)
	mux.HandleFunc("/onvif/media_service", s.handleMediaService)
	mux.HandleFunc("/onvif/ptz_service", s.handlePTZService)
	mux.HandleFunc("/onvif/media2_service", s.handleMedia2Service)
	mux.HandleFunc("/onvif/imaging_service", s.handleImagingService)
	mux.HandleFunc("/onvif/deviceio_service", s.handleDeviceIOService)
	mux.HandleFunc("/onvif/event_service", s.handleEventService)
	mux.HandleFunc("/onvif/subscription/{id}", s.handleEventService)
}

// adminActions change or reveal accounts, system and network settings.
var adminActions = map[string]bool{
	"GetUsers": true, "CreateUsers": true, "DeleteUsers": true, "SetUser": true,
	"SetSystemFactoryDefault": true, "SystemReboot": true, "SetSystemDateAndTime": true,
	"SetScopes": true, "AddScopes": true, "RemoveScopes": true, "SetDiscoveryMode": true,
	"SetHostname": true, "SetHostnameFromDHCP": true, "SetDNS": true, "SetNTP": true,
	"SetNetworkInterfaces": true, "SetNetworkProtocols": true, "SetNetworkDefaultGateway": true,
}

// userEventActions are the non-Get operations available to the User level, all
// on the event service: they only read notifications.
var userEventActions = map[string]bool{
	"CreatePullPointSubscription": true, "Subscribe": true, "PullMessages": true,
	"Renew": true, "Unsubscribe": true, "SetSynchronizationPoint": true,
}

// permitted applies the access classes: User reads, Operator also controls the
// media, PTZ and imaging services, Administrator does everything.
func permitted(level, service, action string) bool {
	switch {
	case level == config.LevelAdministrator:
		return true
	case adminActions[action]:
		return false
	case level == config.LevelOperator:
		return true
	}
	return strings.HasPrefix(action, "Get") || (service == "events" && userEventActions[action])
}

// preAuthDeviceActions are the Device operations of access class PRE_AUTH in
// the ONVIF Core specification. ONVIF clients use them to synchronise their
// clock before they can build a WS-UsernameToken and to locate the services.
var preAuthDeviceActions = map[string]bool{
	"GetWsdlUrl":           true,
	"GetServices":          true,
	"GetCapabilities":      true,
	"GetHostname":          true,
	"GetSystemDateAndTime": true,
	"GetEndpointReference": true,
}

// preAuth reports whether an operation needs no credentials. Every service
// classes its GetServiceCapabilities as PRE_AUTH.
func preAuth(service, action string) bool {
	return action == "GetServiceCapabilities" || (service == "device" && preAuthDeviceActions[action])
}

// soapFault is an ONVIF-style SOAP 1.2 fault: env:Sender / env:Receiver with a
// ter:* subcode. It is returned by handlers that validate request arguments.
type soapFault struct {
	status  int
	code    string // "Sender" or "Receiver"
	subcode string // e.g. "ter:NoProfile"
	reason  string
}

func (f *soapFault) Error() string { return f.subcode + ": " + f.reason }

func senderFault(subcode, reason string) *soapFault {
	return &soapFault{status: http.StatusBadRequest, code: "Sender", subcode: subcode, reason: reason}
}

func (s *Server) getRequestHost(r *http.Request) string {
	host := r.Host
	if h, _, err := net.SplitHostPort(host); err == nil {
		return h
	}
	return host
}

// authorize enforces the configured authentication on a SOAP request. It
// accepts HTTP Basic/Digest (Authorization header) as well as a WS-Security
// UsernameToken in the SOAP header, which is what ONVIF clients send. Without
// any credentials it answers 401 with a WWW-Authenticate challenge (so HTTP
// clients retry) and a ter:NotAuthorized fault body (so SOAP clients get XML).
func (s *Server) authorize(w http.ResponseWriter, r *http.Request, body []byte, service, action string) bool {
	cfg := s.cfgMgr.Get()
	if !auth.IsAuthEnabled(cfg.Server.AuthType) {
		return true
	}
	allowed := func(user string) bool {
		level, _, ok := cfg.UserLevel(user)
		if ok && permitted(level, service, action) {
			return true
		}
		s.writeSOAPFault(w, http.StatusForbidden, "Sender", "ter:NotAuthorized", "The user level does not permit "+action)
		return false
	}
	if r.Header.Get("Authorization") != "" {
		return s.auth.CheckHTTP(w, r) && allowed(auth.RequestUser(r))
	}
	if tok, ok := auth.ParseUsernameToken(body); ok {
		// Clients derive Created from GetSystemDateAndTime, so the virtual
		// device clock applies.
		if s.auth.ValidateUsernameToken(tok, s.deviceNow()) {
			return allowed(tok.Username)
		}
		log.Printf("[onvif] Rejected WS-UsernameToken for user %q from %s", tok.Username, r.RemoteAddr)
		s.writeSOAPFault(w, http.StatusBadRequest, "Sender", "ter:NotAuthorized", "The credentials in the WS-UsernameToken are not valid")
		return false
	}
	w.Header().Set("WWW-Authenticate", s.auth.Challenge())
	s.writeSOAPFault(w, http.StatusUnauthorized, "Sender", "ter:NotAuthorized", "Authentication required (HTTP Basic/Digest or WS-UsernameToken)")
	return false
}

// readRequest validates the method, reads the envelope and resolves the action.
func (s *Server) readRequest(w http.ResponseWriter, r *http.Request) (body []byte, action string, ok bool) {
	if r.Method != http.MethodPost {
		http.Error(w, "Method Not Allowed", http.StatusMethodNotAllowed)
		return nil, "", false
	}
	r.Body = http.MaxBytesReader(w, r.Body, 1<<20)
	body, action, err := s.readSOAPRequest(r)
	if err != nil {
		s.writeSOAPFault(w, http.StatusBadRequest, "Sender", "ter:WellFormed", "Invalid XML: "+err.Error())
		return nil, "", false
	}
	return body, action, true
}

// finish writes either the handler's response or the fault it returned.
func (s *Server) finish(w http.ResponseWriter, service, action, respXML string, err error) {
	var f *soapFault
	switch {
	case err == nil:
		s.writeSOAPResponse(w, respXML)
	case errors.As(err, &f):
		s.writeSOAPFault(w, f.status, f.code, f.subcode, f.reason)
	default:
		log.Printf("[onvif] %s %s failed: %v", service, action, err)
		s.writeSOAPFault(w, http.StatusInternalServerError, "Receiver", "ter:Action", err.Error())
	}
}

func (s *Server) notSupported(w http.ResponseWriter, service, action string) {
	log.Printf("[onvif] Unhandled %s action: %s", service, action)
	s.writeSOAPFault(w, http.StatusInternalServerError, "Receiver", "ter:ActionNotSupported", "Action not supported: "+action)
}

// serve runs the common request pipeline of a service. handle reports ok=false
// for actions it does not implement.
func (s *Server) serve(w http.ResponseWriter, r *http.Request, service string, handle func(action string, body []byte, host string) (string, bool, error)) {
	body, action, ok := s.readRequest(w, r)
	if !ok {
		return
	}
	if !preAuth(service, action) && !s.authorize(w, r, body, service, action) {
		return
	}
	resp, ok, err := handle(action, body, s.getRequestHost(r))
	if !ok {
		s.notSupported(w, service, action)
		return
	}
	s.finish(w, service, action, resp, err)
}

func (s *Server) handleDeviceService(w http.ResponseWriter, r *http.Request) {
	s.serve(w, r, "device", func(action string, body []byte, host string) (string, bool, error) {
		if action == "GetDeviceInformation" {
			return s.deviceHandler.HandleGetDeviceInformation(), true, nil
		}
		return s.device(action, requestNode(body), host)
	})
}

func (s *Server) handleMedia2Service(w http.ResponseWriter, r *http.Request) {
	s.serve(w, r, "media2", func(action string, body []byte, host string) (string, bool, error) {
		return s.media2(action, requestNode(body), host)
	})
}

func (s *Server) handleImagingService(w http.ResponseWriter, r *http.Request) {
	s.serve(w, r, "imaging", func(action string, body []byte, _ string) (string, bool, error) {
		return s.imaging(action, requestNode(body))
	})
}

func (s *Server) handleDeviceIOService(w http.ResponseWriter, r *http.Request) {
	s.serve(w, r, "deviceio", func(action string, body []byte, _ string) (string, bool, error) {
		resp, ok := s.deviceIO(action, requestNode(body))
		return resp, ok, nil
	})
}

func (s *Server) handleEventService(w http.ResponseWriter, r *http.Request) {
	id := r.PathValue("id")
	s.serve(w, r, "events", func(action string, body []byte, host string) (string, bool, error) {
		return s.eventService(action, requestNode(body), host, id, r.Context())
	})
}

func (s *Server) handleMediaService(w http.ResponseWriter, r *http.Request) {
	s.serve(w, r, "media", func(action string, body []byte, host string) (resp string, ok bool, err error) {
		if resp, ok, err = s.media1(action, requestNode(body)); ok {
			return resp, ok, err
		}
		h := s.mediaHandler
		switch action {
		case "GetProfiles":
			resp = h.HandleGetProfiles()
		case "GetProfile":
			resp, err = h.HandleGetProfile(body)
		case "GetStreamUri":
			resp, err = h.HandleGetStreamUri(body, host)
		case "GetSnapshotUri":
			resp, err = h.HandleGetSnapshotUri(body, host)
		case "GetVideoSources":
			resp = h.HandleGetVideoSources()
		case "GetVideoSourceConfigurations":
			resp = h.HandleGetVideoSourceConfigurations()
		case "GetVideoSourceConfiguration":
			resp, err = h.HandleGetVideoSourceConfiguration(body)
		case "GetVideoEncoderConfigurations":
			resp = h.HandleGetVideoEncoderConfigurations()
		case "GetVideoEncoderConfiguration":
			resp, err = h.HandleGetVideoEncoderConfiguration(body)
		case "GetVideoEncoderConfigurationOptions":
			resp, err = h.HandleGetVideoEncoderConfigurationOptions(body)
		case "GetAudioSources":
			resp = h.HandleGetAudioSources()
		case "GetAudioSourceConfigurations":
			resp = h.HandleGetAudioSourceConfigurations()
		case "GetAudioEncoderConfigurations":
			resp = h.HandleGetAudioEncoderConfigurations()
		case "GetAudioEncoderConfiguration":
			resp, err = h.HandleGetAudioEncoderConfiguration(body)
		case "GetServiceCapabilities":
			resp = h.HandleGetServiceCapabilities()
		default:
			return "", false, nil
		}
		return resp, true, err
	})
}

func (s *Server) handlePTZService(w http.ResponseWriter, r *http.Request) {
	s.serve(w, r, "ptz", func(action string, body []byte, _ string) (resp string, ok bool, err error) {
		h := s.ptzHandler
		switch action {
		case "GetStatus":
			resp = h.HandleGetStatus(s.deviceNow())
		case "ContinuousMove":
			resp = h.HandleContinuousMove(body)
		case "AbsoluteMove":
			resp = h.HandleAbsoluteMove(body)
		case "RelativeMove":
			resp = h.HandleRelativeMove(body)
		case "Stop":
			resp = h.HandleStop()
		case "GotoHomePosition":
			resp = h.HandleGotoHomePosition()
		case "SetHomePosition":
			resp = h.HandleSetHomePosition()
		case "GetPresets":
			resp = h.HandleGetPresets()
		case "SetPreset":
			resp, err = h.HandleSetPreset(body)
		case "GotoPreset":
			resp, err = h.HandleGotoPreset(body)
		case "RemovePreset":
			resp, err = h.HandleRemovePreset(body)
		case "GetNodes":
			resp = h.HandleGetNodes()
		case "GetNode":
			resp, err = h.HandleGetNode(body)
		case "GetConfigurations":
			resp = h.HandleGetConfigurations()
		case "GetConfiguration":
			resp, err = h.HandleGetConfiguration(body)
		case "GetConfigurationOptions":
			resp, err = h.HandleGetConfigurationOptions(body)
		case "GetServiceCapabilities":
			resp = h.HandleGetServiceCapabilities()
		case "GetCompatibleConfigurations":
			token := extractTagValue(body, "ProfileToken")
			if _, exists := s.cfgMgr.Get().MediaProfile(token); !exists {
				return "", true, noProfile(token)
			}
			resp = h.HandleGetCompatibleConfigurations()
		case "SetConfiguration":
			resp, err = s.setPTZConfiguration(requestNode(body))
		default:
			return "", false, nil
		}
		return resp, true, err
	})
}

func (s *Server) setPTZConfiguration(req *node) (string, error) {
	c := req.child("PTZConfiguration")
	if token := c.attr("token"); token != config.PTZConfigToken {
		return "", noConfig(token)
	}
	cfg := s.cfgMgr.Get()
	if node := c.str("NodeToken"); node != "" && node != cfg.PTZ.NodeToken {
		return "", invalidConfig("Unknown PTZ node: " + node)
	}
	timeout := c.str("DefaultPTZTimeout")
	if timeout != "" {
		d, ok := parseDuration(timeout)
		if !ok || d < time.Second || d > time.Minute {
			return "", invalidConfig("DefaultPTZTimeout must be within PT1S..PT60S")
		}
	}
	if err := s.setConfigName(config.PTZConfigToken, c.str("Name")); err != nil {
		return "", err
	}
	if timeout != "" {
		if err := s.cfgMgr.UpdateONVIF(func(c *config.Config) { c.ONVIF.PTZTimeout = timeout }); err != nil {
			return "", err
		}
	}
	s.configurationChanged("PTZ", config.PTZConfigToken)
	return fmt.Sprintf(`<tptz:SetConfigurationResponse xmlns:tptz="%s"/>`, NamespacePTZWSDL), nil
}

// parsePTZCoords returns the x/y of the PanTilt element and x of the Zoom
// element found under parentTag (Position, Velocity or Translation).
func parsePTZCoords(data []byte, parentTag string) (pan, tilt, zoom float64) {
	pan, tilt, zoom, _, _ = parsePTZVector(data, parentTag)
	return pan, tilt, zoom
}

// parsePTZVector is parsePTZCoords that also reports whether the PanTilt and
// Zoom elements were present, so callers can distinguish "0" from "omitted".
func parsePTZVector(data []byte, parentTag string) (pan, tilt, zoom float64, hasPanTilt, hasZoom bool) {
	decoder := xml.NewDecoder(bytes.NewReader(data))
	inParent := false

	for {
		token, err := decoder.Token()
		if err != nil {
			break
		}
		switch elem := token.(type) {
		case xml.StartElement:
			if elem.Name.Local == parentTag {
				inParent = true
			}
			if inParent {
				if elem.Name.Local == "PanTilt" {
					hasPanTilt = true
					for _, a := range elem.Attr {
						if a.Name.Local == "x" {
							pan, _ = strconv.ParseFloat(a.Value, 64)
						} else if a.Name.Local == "y" {
							tilt, _ = strconv.ParseFloat(a.Value, 64)
						}
					}
				} else if elem.Name.Local == "Zoom" {
					hasZoom = true
					for _, a := range elem.Attr {
						if a.Name.Local == "x" {
							zoom, _ = strconv.ParseFloat(a.Value, 64)
						}
					}
				}
			}
		case xml.EndElement:
			if elem.Name.Local == parentTag {
				inParent = false
			}
		}
	}
	return pan, tilt, zoom, hasPanTilt, hasZoom
}

// readSOAPRequest reads the envelope and resolves the action name from the
// first element inside the SOAP Body. The SOAPAction header / Content-Type
// action parameter is only a fallback: several ONVIF WSDLs declare
// malformed soapAction URIs (e.g. ".../wsdlGetVideoSources/"), so the body
// element is the reliable source.
func (s *Server) readSOAPRequest(r *http.Request) ([]byte, string, error) {
	body, err := io.ReadAll(r.Body)
	if err != nil {
		return nil, "", err
	}

	if action := bodyAction(body); action != "" {
		return body, action, nil
	}

	// No Body element: reject documents that are not well-formed XML (ONVIF
	// Core: env:Sender / ter:WellFormed). This runs only on the fallback path.
	if err := checkWellFormed(body); err != nil {
		return nil, "", err
	}

	soapAction := strings.Trim(strings.TrimSpace(r.Header.Get("SOAPAction")), `"`)
	soapAction = strings.TrimRight(soapAction, "/")
	if idx := strings.LastIndex(soapAction, "/"); idx != -1 {
		soapAction = soapAction[idx+1:]
	}
	return body, soapAction, nil
}

// checkWellFormed reports the first XML syntax error in body. An empty body is
// accepted so the SOAPAction header can still select an operation.
func checkWellFormed(body []byte) error {
	if len(bytes.TrimSpace(body)) == 0 {
		return nil
	}
	dec := xml.NewDecoder(bytes.NewReader(body))
	for {
		if _, err := dec.Token(); err != nil {
			if err == io.EOF {
				return nil
			}
			return err
		}
	}
}

// bodyAction returns the local name of the first element inside the SOAP
// Body, or "" when the envelope has none.
func bodyAction(body []byte) string {
	decoder := xml.NewDecoder(bytes.NewReader(body))
	inBody := false
	for {
		t, err := decoder.Token()
		if err != nil {
			return ""
		}
		if elem, ok := t.(xml.StartElement); ok {
			if elem.Name.Local == "Body" {
				inBody = true
				continue
			}
			if inBody {
				return elem.Name.Local
			}
		}
	}
}

func (s *Server) writeSOAPResponse(w http.ResponseWriter, innerXML string) {
	envelope := fmt.Sprintf(`<?xml version="1.0" encoding="UTF-8"?>
<s:Envelope xmlns:s="%s" xmlns:tt="%s">
	<s:Body>
		%s
	</s:Body>
</s:Envelope>`,
		NamespaceSOAPEnv,
		NamespaceONVIFSchema,
		strings.TrimSpace(innerXML),
	)

	w.Header().Set("Content-Type", "application/soap+xml; charset=utf-8")
	w.WriteHeader(http.StatusOK)
	_, _ = w.Write([]byte(envelope))
}

// writeSOAPFault emits a SOAP 1.2 fault. code is "Sender" or "Receiver";
// subcode is an ONVIF error code such as "ter:NotAuthorized". A two-level
// code such as "ter:InvalidArgVal/ter:NoProfile" is rendered as nested
// Subcode elements, as the ONVIF core specification requires.
func (s *Server) writeSOAPFault(w http.ResponseWriter, status int, code, subcode, reason string) {
	fault := fmt.Sprintf(`<?xml version="1.0" encoding="UTF-8"?>
<s:Envelope xmlns:s="%s" xmlns:ter="%s">
	<s:Body>
		<s:Fault>
			<s:Code>
				<s:Value>s:%s</s:Value>
				%s
			</s:Code>
			<s:Reason><s:Text xml:lang="en">%s</s:Text></s:Reason>
		</s:Fault>
	</s:Body>
</s:Envelope>`,
		NamespaceSOAPEnv,
		NamespaceONVIFError,
		code,
		renderSubcodes(strings.Split(subcode, "/")),
		xmlEscape(reason),
	)

	w.Header().Set("Content-Type", "application/soap+xml; charset=utf-8")
	w.WriteHeader(status)
	_, _ = w.Write([]byte(fault))
}

// renderSubcodes nests the given codes as s:Subcode elements.
func renderSubcodes(codes []string) string {
	if len(codes) == 0 || codes[0] == "" {
		return ""
	}
	return "<s:Subcode><s:Value>" + xmlEscape(codes[0]) + "</s:Value>" + renderSubcodes(codes[1:]) + "</s:Subcode>"
}

// xmlEscape escapes s for use as XML text or attribute content.
func xmlEscape(s string) string {
	var buf bytes.Buffer
	_ = xml.EscapeText(&buf, []byte(s))
	return buf.String()
}
