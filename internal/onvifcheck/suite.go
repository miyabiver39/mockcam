package onvifcheck

import (
	"context"
	"fmt"
	"net"
	"net/url"
	"strings"
	"time"
)

// Options tunes a suite run.
type Options struct {
	// ReadOnly skips checks that change device state (PTZ moves, presets,
	// subscriptions are still created because they are transient).
	ReadOnly bool
	// RTSP additionally probes the RTSP URI returned by GetStreamUri.
	RTSP bool
	// Wrong password used for the negative authentication checks.
	BadPassword string
}

// Result is the outcome of one check.
type Result struct {
	Group   string
	Name    string
	Err     error
	Skipped string
	Elapsed time.Duration
}

// OK reports whether the check passed (a skip is not a failure).
func (r Result) OK() bool { return r.Err == nil }

type check struct {
	group, name string
	fn          func(ctx context.Context, s *Suite) error
}

// Suite holds the state shared between checks (discovered endpoints, tokens).
type Suite struct {
	C    *Client
	Opts Options

	services map[string]string // service namespace -> XAddr
	profiles []string          // Media (ver10) profile tokens
	ptzNode  string
	ptzProf  string
}

// NewSuite returns a suite using c.
func NewSuite(c *Client, o Options) *Suite {
	if o.BadPassword == "" {
		o.BadPassword = "definitely-not-the-password"
	}
	return &Suite{C: c, Opts: o, services: map[string]string{}}
}

// Run executes every check in order and returns the results.
func (s *Suite) Run(ctx context.Context) []Result {
	var out []Result
	for _, ch := range s.checks() {
		start := time.Now()
		r := Result{Group: ch.group, Name: ch.name}
		func() {
			defer func() {
				if p := recover(); p != nil {
					r.Err = fmt.Errorf("panic: %v", p)
				}
			}()
			err := ch.fn(ctx, s)
			if sk, ok := err.(skip); ok {
				r.Skipped = string(sk)
			} else {
				r.Err = err
			}
		}()
		r.Elapsed = time.Since(start)
		out = append(out, r)
	}
	return out
}

type skip string

func (e skip) Error() string { return string(e) }

func (s *Suite) url(ns string) (string, error) {
	if u := s.services[ns]; u != "" {
		return u, nil
	}
	return "", skip("service " + ns + " is not advertised")
}

func (s *Suite) device() string { return s.C.Base + "/onvif/device_service" }

// call performs an authenticated call and requires a non-fault 200 response
// whose body element is <name>Response in the same namespace as the request.
func (s *Suite) call(ctx context.Context, url, ns, name, inner string) (*Node, error) {
	r, err := s.C.Call(ctx, url, ns, name, inner)
	if err != nil {
		return nil, err
	}
	return expectOK(r, ns, name)
}

func expectOK(r *Response, ns, name string) (*Node, error) {
	if r.Fault != nil {
		return nil, fmt.Errorf("%s: unexpected fault %s (HTTP %d)", name, r.Fault, r.Status)
	}
	if r.Status != 200 {
		return nil, fmt.Errorf("%s: HTTP %d", name, r.Status)
	}
	if err := checkEnvelope(r); err != nil {
		return nil, fmt.Errorf("%s: %w", name, err)
	}
	if r.Body.Name != name+"Response" {
		return nil, fmt.Errorf("%s: body element is %q, want %sResponse", name, r.Body.Name, name)
	}
	if r.Body.NS != ns {
		return nil, fmt.Errorf("%s: response namespace %q, want %q", name, r.Body.NS, ns)
	}
	return r.Body, nil
}

// checkEnvelope verifies the SOAP 1.2 framing of a response.
func checkEnvelope(r *Response) error {
	if r.Envelope == nil || r.Body == nil {
		return fmt.Errorf("response is not a SOAP envelope (HTTP %d, %.80q)", r.Status, r.Raw)
	}
	if r.Envelope.NS != NSEnvelope {
		return fmt.Errorf("envelope namespace %q is not SOAP 1.2", r.Envelope.NS)
	}
	if !strings.Contains(r.ContentType, "application/soap+xml") {
		return fmt.Errorf("Content-Type %q is not application/soap+xml", r.ContentType)
	}
	return nil
}

// expectFault requires a SOAP 1.2 fault with the given code and subcode
// suffix (empty subcode = any).
func expectFault(r *Response, code, subcode string, statuses ...int) error {
	if r.Fault == nil {
		return fmt.Errorf("expected a SOAP fault, got HTTP %d body %.100q", r.Status, r.Raw)
	}
	if err := checkEnvelope(r); err != nil {
		return err
	}
	if r.Fault.Code != code {
		return fmt.Errorf("fault code %q, want %q", r.Fault.Code, code)
	}
	if r.Fault.Reason == "" {
		return fmt.Errorf("fault has no Reason text")
	}
	if subcode != "" && !strings.HasSuffix(r.Fault.Subcode(), subcode) {
		return fmt.Errorf("fault subcode %q, want ...%s", r.Fault.Subcode(), subcode)
	}
	if len(statuses) > 0 {
		for _, st := range statuses {
			if r.Status == st {
				return nil
			}
		}
		return fmt.Errorf("fault HTTP status %d, want one of %v", r.Status, statuses)
	}
	return nil
}

func want(cond bool, format string, args ...any) error {
	if cond {
		return nil
	}
	return fmt.Errorf(format, args...)
}

func firstErr(errs ...error) error {
	for _, e := range errs {
		if e != nil {
			return e
		}
	}
	return nil
}

// sameHost checks that an advertised URL points at the host the client used,
// not at 127.0.0.1 / a container-internal name (a classic NAT mistake).
func (s *Suite) reachableURL(raw, scheme string) error {
	u, err := url.Parse(raw)
	if err != nil || u.Host == "" {
		return fmt.Errorf("%q is not an absolute URL", raw)
	}
	if scheme != "" && u.Scheme != scheme {
		return fmt.Errorf("%q: scheme %q, want %q", raw, u.Scheme, scheme)
	}
	base, _ := url.Parse(s.C.Base)
	if base != nil && u.Hostname() != base.Hostname() {
		return fmt.Errorf("%q does not use the host %q the client connected to", raw, base.Hostname())
	}
	if _, _, err := net.SplitHostPort(u.Host); err != nil && u.Port() == "" && scheme == "rtsp" {
		return nil
	}
	return nil
}
