package onvif

import (
	"encoding/xml"
)

// Standard ONVIF and SOAP namespaces
const (
	NamespaceSOAPEnv     = "http://www.w3.org/2003/05/soap-envelope"
	NamespaceONVIFSchema = "http://www.onvif.org/ver10/schema"
	NamespaceDeviceWSDL  = "http://www.onvif.org/ver10/device/wsdl"
	NamespaceMediaWSDL   = "http://www.onvif.org/ver10/media/wsdl"
	NamespacePTZWSDL     = "http://www.onvif.org/ver20/ptz/wsdl"
	NamespaceNetworkWSDL = "http://www.onvif.org/ver10/network/wsdl"
	NamespaceONVIFError  = "http://www.onvif.org/ver10/error"
)

// SOAPHeader represents the SOAP header.
type SOAPHeader struct {
	Action    string `xml:"Action"`
	MessageID string `xml:"MessageID"`
	To        string `xml:"To"`
	RelatesTo string `xml:"RelatesTo"`
}

// --- WS-Discovery types ---

// ProbeEnvelope represents an incoming probe envelope.
type ProbeEnvelope struct {
	XMLName xml.Name   `xml:"Envelope"`
	Header  SOAPHeader `xml:"Header"`
	Body    struct {
		Probe ProbeType `xml:"Probe"`
	} `xml:"Body"`
}

// ProbeType represents the Probe body.
type ProbeType struct {
	Types  string `xml:"Types"`
	Scopes string `xml:"Scopes"`
}

// ProbeMatchesEnvelope is the response sent to WS-Discovery Probes.
type ProbeMatchesEnvelope struct {
	XMLName  xml.Name `xml:"soap:Envelope"`
	SoapAttr string   `xml:"xmlns:soap,attr"`
	WsaAttr  string   `xml:"xmlns:wsa,attr"`
	DAttr    string   `xml:"xmlns:d,attr"`
	DnAttr   string   `xml:"xmlns:dn,attr"`
	TdsAttr  string   `xml:"xmlns:tds,attr"`
	Header   struct {
		WsaAction    string `xml:"wsa:Action"`
		WsaMessageID string `xml:"wsa:MessageID"`
		WsaRelatesTo string `xml:"wsa:RelatesTo"`
		WsaTo        string `xml:"wsa:To"`
	} `xml:"soap:Header"`
	Body struct {
		ProbeMatches struct {
			ProbeMatch []ProbeMatchItem `xml:"d:ProbeMatch"`
		} `xml:"d:ProbeMatches"`
	} `xml:"soap:Body"`
}

// ProbeMatchItem represents a single discovered device in ProbeMatches.
type ProbeMatchItem struct {
	EndpointReference struct {
		Address string `xml:"wsa:Address"`
	} `xml:"wsa:EndpointReference"`
	Types           string `xml:"d:Types"`
	Scopes          string `xml:"d:Scopes"`
	XAddrs          string `xml:"d:XAddrs"`
	MetadataVersion int    `xml:"d:MetadataVersion"`
}
