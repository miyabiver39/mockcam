// Package onvifcheck is an independent ONVIF client and conformance check
// suite. It deliberately shares no code with internal/onvif: it speaks SOAP 1.2
// over real HTTP the way ONVIF Device Manager, VMS software or onvif-zeep do,
// so it can catch mistakes that tests written against the server's own types
// cannot. The same suite runs in-process from go test and, through
// cmd/onvifcheck, against any running ONVIF device.
package onvifcheck

import (
	"bytes"
	"context"
	"crypto/rand"
	"crypto/sha1"
	"encoding/base64"
	"encoding/xml"
	"fmt"
	"io"
	"net/http"
	"strings"
	"time"
)

// Namespaces used by the requests and expected in the responses.
const (
	NSEnvelope = "http://www.w3.org/2003/05/soap-envelope"
	NSDevice   = "http://www.onvif.org/ver10/device/wsdl"
	NSMedia    = "http://www.onvif.org/ver10/media/wsdl"
	NSMedia2   = "http://www.onvif.org/ver20/media/wsdl"
	NSPTZ      = "http://www.onvif.org/ver20/ptz/wsdl"
	NSImaging  = "http://www.onvif.org/ver20/imaging/wsdl"
	NSEvents   = "http://www.onvif.org/ver10/events/wsdl"
	NSSchema   = "http://www.onvif.org/ver10/schema"
	// NSWSNT is WS-BaseNotification, home of Renew and Unsubscribe.
	NSWSNT = "http://docs.oasis-open.org/wsn/b-2"

	wsseNS     = "http://docs.oasis-open.org/wss/2004/01/oasis-200401-wss-wssecurity-secext-1.0.xsd"
	wsuNS      = "http://docs.oasis-open.org/wss/2004/01/oasis-200401-wss-wssecurity-utility-1.0.xsd"
	pwDigest   = "http://docs.oasis-open.org/wss/2004/01/oasis-200401-wss-username-token-profile-1.0#PasswordDigest"
	pwText     = "http://docs.oasis-open.org/wss/2004/01/oasis-200401-wss-username-token-profile-1.0#PasswordText"
	nonceB64Ty = "http://docs.oasis-open.org/wss/2004/01/oasis-200401-wss-soap-message-security-1.0#Base64Binary"
)

// AuthMode selects how a request authenticates.
type AuthMode int

const (
	AuthNone      AuthMode = iota // no credentials
	AuthWSDigest                  // WS-UsernameToken with PasswordDigest (what ONVIF clients send)
	AuthWSText                    // WS-UsernameToken with PasswordText
	AuthHTTPBasic                 // HTTP Basic
)

// Node is a parsed XML element addressed by local name only.
type Node struct {
	Name     string
	NS       string
	Attrs    map[string]string // local attribute name -> value
	Text     string
	Children []*Node
}

// Child returns the first direct child with the given local name, or an empty
// node (never nil) so lookups can be chained.
func (n *Node) Child(name string) *Node {
	if n != nil {
		for _, c := range n.Children {
			if c.Name == name {
				return c
			}
		}
	}
	return &Node{}
}

// Kids returns every direct child with the given local name.
func (n *Node) Kids(name string) []*Node {
	var out []*Node
	if n != nil {
		for _, c := range n.Children {
			if c.Name == name {
				out = append(out, c)
			}
		}
	}
	return out
}

// Find returns the first descendant (depth first) with the given local name.
func (n *Node) Find(name string) *Node {
	if n == nil {
		return nil
	}
	for _, c := range n.Children {
		if c.Name == name {
			return c
		}
		if f := c.Find(name); f != nil {
			return f
		}
	}
	return nil
}

// FindAll returns every descendant with the given local name.
func (n *Node) FindAll(name string) []*Node {
	var out []*Node
	if n == nil {
		return nil
	}
	for _, c := range n.Children {
		if c.Name == name {
			out = append(out, c)
		}
		out = append(out, c.FindAll(name)...)
	}
	return out
}

// Str returns the trimmed text of the first descendant called name.
func (n *Node) Str(name string) string {
	if f := n.Find(name); f != nil {
		return strings.TrimSpace(f.Text)
	}
	return ""
}

// Attr returns an attribute by local name.
func (n *Node) Attr(name string) string {
	if n == nil {
		return ""
	}
	return n.Attrs[name]
}

// Exists reports whether the node is a real element.
func (n *Node) Exists() bool { return n != nil && n.Name != "" }

func parseXML(data []byte) (*Node, error) {
	dec := xml.NewDecoder(bytes.NewReader(data))
	var stack []*Node
	var root *Node
	for {
		tok, err := dec.Token()
		if err == io.EOF {
			break
		}
		if err != nil {
			return nil, err
		}
		switch t := tok.(type) {
		case xml.StartElement:
			n := &Node{Name: t.Name.Local, NS: t.Name.Space, Attrs: map[string]string{}}
			for _, a := range t.Attr {
				n.Attrs[a.Name.Local] = a.Value
			}
			if len(stack) > 0 {
				p := stack[len(stack)-1]
				p.Children = append(p.Children, n)
			} else if root == nil {
				root = n
			}
			stack = append(stack, n)
		case xml.CharData:
			if len(stack) > 0 {
				stack[len(stack)-1].Text += string(t)
			}
		case xml.EndElement:
			if len(stack) > 0 {
				stack = stack[:len(stack)-1]
			}
		}
	}
	if root == nil {
		return nil, fmt.Errorf("no root element")
	}
	return root, nil
}

// Response is the outcome of one SOAP call.
type Response struct {
	Status      int
	ContentType string
	Header      http.Header
	Raw         []byte
	Envelope    *Node // parsed Envelope, nil when the body was not XML
	Body        *Node // first element inside Body (the response or the Fault)
	Fault       *Fault
}

// Fault is a parsed SOAP 1.2 fault.
type Fault struct {
	Code     string   // Sender / Receiver / ...
	Subcodes []string // ordered, outermost first, e.g. ter:InvalidArgVal, ter:NoProfile
	Reason   string
}

// Subcode returns the subcodes joined with "/" and without prefixes.
func (f *Fault) Subcode() string {
	var parts []string
	for _, s := range f.Subcodes {
		if i := strings.LastIndex(s, ":"); i >= 0 {
			s = s[i+1:]
		}
		parts = append(parts, s)
	}
	return strings.Join(parts, "/")
}

func (f *Fault) String() string {
	return fmt.Sprintf("%s[%s] %s", f.Code, f.Subcode(), f.Reason)
}

// Client is a minimal ONVIF SOAP client.
type Client struct {
	Base     string // e.g. http://127.0.0.1:8080
	User     string
	Password string
	Auth     AuthMode
	HTTP     *http.Client

	// ClockOffset is device time minus local time, learned from
	// GetSystemDateAndTime. Real clients do this before building a token.
	ClockOffset time.Duration
}

// NewClient returns a client for the device at base using WS-Security digest.
func NewClient(base, user, pass string) *Client {
	return &Client{
		Base: strings.TrimRight(base, "/"), User: user, Password: pass, Auth: AuthWSDigest,
		HTTP: &http.Client{Timeout: 15 * time.Second},
	}
}

func (c *Client) securityHeader() string {
	created := time.Now().Add(c.ClockOffset).UTC().Format("2006-01-02T15:04:05.000Z")
	nonce := make([]byte, 16)
	_, _ = rand.Read(nonce)
	switch c.Auth {
	case AuthWSDigest:
		h := sha1.New()
		h.Write(nonce)
		h.Write([]byte(created))
		h.Write([]byte(c.Password))
		return fmt.Sprintf(`<s:Header><wsse:Security xmlns:wsse="%s" xmlns:wsu="%s"><wsse:UsernameToken><wsse:Username>%s</wsse:Username><wsse:Password Type="%s">%s</wsse:Password><wsse:Nonce EncodingType="%s">%s</wsse:Nonce><wsu:Created>%s</wsu:Created></wsse:UsernameToken></wsse:Security></s:Header>`,
			wsseNS, wsuNS, esc(c.User), pwDigest, base64.StdEncoding.EncodeToString(h.Sum(nil)), nonceB64Ty, base64.StdEncoding.EncodeToString(nonce), created)
	case AuthWSText:
		return fmt.Sprintf(`<s:Header><wsse:Security xmlns:wsse="%s"><wsse:UsernameToken><wsse:Username>%s</wsse:Username><wsse:Password Type="%s">%s</wsse:Password></wsse:UsernameToken></wsse:Security></s:Header>`,
			wsseNS, esc(c.User), pwText, esc(c.Password))
	}
	return ""
}

func esc(s string) string {
	var b bytes.Buffer
	_ = xml.EscapeText(&b, []byte(s))
	return b.String()
}

// Envelope wraps body (a complete element) in a SOAP 1.2 envelope.
func (c *Client) Envelope(body string) string {
	return `<?xml version="1.0" encoding="UTF-8"?><s:Envelope xmlns:s="` + NSEnvelope + `" xmlns:tt="` + NSSchema + `">` +
		c.securityHeader() + `<s:Body>` + body + `</s:Body></s:Envelope>`
}

// Call posts a SOAP request for the element name in namespace ns to url. inner
// is the element's content. The SOAPAction is sent as a Content-Type parameter,
// as SOAP 1.2 requires.
func (c *Client) Call(ctx context.Context, url, ns, name, inner string) (*Response, error) {
	body := fmt.Sprintf(`<%s xmlns="%s">%s</%s>`, name, ns, inner, name)
	return c.Raw(ctx, url, ns+"/"+name, c.Envelope(body))
}

// Raw posts an arbitrary payload.
func (c *Client) Raw(ctx context.Context, url, action, payload string) (*Response, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, url, strings.NewReader(payload))
	if err != nil {
		return nil, err
	}
	req.Header.Set("Content-Type", `application/soap+xml; charset=utf-8; action="`+action+`"`)
	if c.Auth == AuthHTTPBasic {
		req.SetBasicAuth(c.User, c.Password)
	}
	return c.do(req)
}

func (c *Client) do(req *http.Request) (*Response, error) {
	resp, err := c.HTTP.Do(req)
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()
	raw, err := io.ReadAll(io.LimitReader(resp.Body, 8<<20))
	if err != nil {
		return nil, err
	}
	r := &Response{Status: resp.StatusCode, ContentType: resp.Header.Get("Content-Type"), Header: resp.Header, Raw: raw}
	if env, err := parseXML(raw); err == nil && env.Name == "Envelope" {
		r.Envelope = env
		if body := env.Child("Body"); body.Exists() && len(body.Children) > 0 {
			r.Body = body.Children[0]
			if r.Body.Name == "Fault" {
				r.Fault = parseFault(r.Body)
			}
		}
	}
	return r, nil
}

func parseFault(f *Node) *Fault {
	out := &Fault{Reason: strings.TrimSpace(f.Child("Reason").Child("Text").Text)}
	code := f.Child("Code")
	out.Code = strings.TrimSpace(code.Child("Value").Text)
	if i := strings.LastIndex(out.Code, ":"); i >= 0 {
		out.Code = out.Code[i+1:]
	}
	for sub := code.Child("Subcode"); sub.Exists(); sub = sub.Child("Subcode") {
		out.Subcodes = append(out.Subcodes, strings.TrimSpace(sub.Child("Value").Text))
	}
	return out
}

// SyncClock sets ClockOffset from the unauthenticated GetSystemDateAndTime.
func (c *Client) SyncClock(ctx context.Context) error {
	r, err := c.CallAs(ctx, AuthNone, c.Base+"/onvif/device_service", NSDevice, "GetSystemDateAndTime", "")
	if err != nil {
		return err
	}
	if r.Body == nil || r.Fault != nil {
		return fmt.Errorf("GetSystemDateAndTime failed: status %d", r.Status)
	}
	u := r.Body.Find("UTCDateTime")
	if u == nil {
		return fmt.Errorf("no UTCDateTime")
	}
	var n [6]int
	for i, p := range [][2]string{{"Date", "Year"}, {"Date", "Month"}, {"Date", "Day"}, {"Time", "Hour"}, {"Time", "Minute"}, {"Time", "Second"}} {
		fmt.Sscanf(u.Child(p[0]).Str(p[1]), "%d", &n[i])
	}
	dev := time.Date(n[0], time.Month(n[1]), n[2], n[3], n[4], n[5], 0, time.UTC)
	c.ClockOffset = time.Until(dev)
	return nil
}

// CallAs is Call with a one-off auth mode.
func (c *Client) CallAs(ctx context.Context, mode AuthMode, url, ns, name, inner string) (*Response, error) {
	saved := c.Auth
	c.Auth = mode
	defer func() { c.Auth = saved }()
	return c.Call(ctx, url, ns, name, inner)
}
