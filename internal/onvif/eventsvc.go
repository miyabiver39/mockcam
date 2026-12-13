package onvif

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"fmt"
	"io"
	"log"
	"net/http"
	"net/url"
	"regexp"
	"strconv"
	"strings"
	"sync"
	"time"

	"mockcam/internal/config"
	"mockcam/internal/events"
)

const (
	nsWSNT   = "http://docs.oasis-open.org/wsn/b-2"
	nsTopics = "http://www.onvif.org/ver10/topics"
	nsWSA5   = "http://www.w3.org/2005/08/addressing"

	dialectConcrete    = "http://docs.oasis-open.org/wsn/t-1/TopicExpression/Concrete"
	dialectConcreteSet = "http://www.onvif.org/ver10/tev/topicExpression/ConcreteSet"
	dialectItemFilter  = "http://www.onvif.org/ver10/tev/messageContentFilter/ItemFilter"

	maxSubscriptions   = 32
	subscriptionQueue  = 256
	defaultTermination = time.Minute
	maxTermination     = 24 * time.Hour
	maxPullTimeout     = time.Minute
)

// subscription is one pull point or push (WS-BaseNotification) subscription.
type subscription struct {
	id       string
	filter   events.Filter
	consumer string // push address; "" for pull points

	mu      sync.Mutex
	queue   []events.Message
	expires time.Time
	signal  chan struct{}
	done    chan struct{}
}

func (sub *subscription) push(m events.Message) {
	if !sub.filter.Match(m) {
		return
	}
	sub.mu.Lock()
	if len(sub.queue) >= subscriptionQueue {
		sub.queue = sub.queue[1:]
	}
	sub.queue = append(sub.queue, m)
	sub.mu.Unlock()
	select {
	case sub.signal <- struct{}{}:
	default:
	}
}

func (sub *subscription) take(limit int) []events.Message {
	sub.mu.Lock()
	defer sub.mu.Unlock()
	n := min(limit, len(sub.queue))
	out := sub.queue[:n:n]
	sub.queue = sub.queue[n:]
	return out
}

// subscriptions manages every event subscription.
type subscriptions struct {
	bus    *events.Bus
	client *http.Client

	mu     sync.Mutex
	items  map[string]*subscription
	closed bool
}

func newSubscriptions(bus *events.Bus) *subscriptions {
	m := &subscriptions{
		bus:    bus,
		client: &http.Client{Timeout: 5 * time.Second, CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }},
		items:  make(map[string]*subscription),
	}
	bus.Subscribe(func(msg events.Message) {
		m.mu.Lock()
		defer m.mu.Unlock()
		for _, sub := range m.items {
			sub.push(msg)
		}
	})
	return m
}

func (m *subscriptions) expireLocked(now time.Time) {
	for id, sub := range m.items {
		sub.mu.Lock()
		expired := now.After(sub.expires)
		sub.mu.Unlock()
		if expired {
			m.removeLocked(id)
		}
	}
}

func (m *subscriptions) removeLocked(id string) {
	if sub, ok := m.items[id]; ok {
		close(sub.done)
		delete(m.items, id)
	}
}

func (m *subscriptions) add(filter events.Filter, consumer string, ttl time.Duration) (*subscription, error) {
	id := make([]byte, 16)
	if _, err := rand.Read(id); err != nil {
		return nil, err
	}
	sub := &subscription{
		id: hex.EncodeToString(id), filter: filter, consumer: consumer,
		expires: time.Now().Add(ttl), signal: make(chan struct{}, 1), done: make(chan struct{}),
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	m.expireLocked(time.Now())
	if m.closed || len(m.items) >= maxSubscriptions {
		return nil, &soapFault{status: http.StatusInternalServerError, code: "Receiver", subcode: "ter:Action/ter:TooManySubscriptions", reason: "Too many subscriptions"}
	}
	m.items[sub.id] = sub
	return sub, nil
}

func (m *subscriptions) get(id string) *subscription {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.expireLocked(time.Now())
	return m.items[id]
}

func (m *subscriptions) remove(id string) {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.removeLocked(id)
}

func (m *subscriptions) close() {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.closed = true
	for id := range m.items {
		m.removeLocked(id)
	}
}

// deliver posts queued notifications to a push consumer until it expires.
func (m *subscriptions) deliver(sub *subscription) {
	expiry := time.NewTicker(time.Second)
	defer expiry.Stop()
	for {
		select {
		case <-sub.done:
			return
		case <-expiry.C:
			m.get(sub.id) // expires stale subscriptions
		case <-sub.signal:
			msgs := sub.take(subscriptionQueue)
			if len(msgs) == 0 {
				continue
			}
			body := fmt.Sprintf(`<?xml version="1.0" encoding="UTF-8"?><s:Envelope xmlns:s="%s" xmlns:tt="%s" xmlns:wsnt="%s" xmlns:tns1="%s"><s:Body><wsnt:Notify>%s</wsnt:Notify></s:Body></s:Envelope>`,
				NamespaceSOAPEnv, NamespaceONVIFSchema, nsWSNT, nsTopics, notifications(msgs))
			ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
			req, err := http.NewRequestWithContext(ctx, http.MethodPost, sub.consumer, strings.NewReader(body))
			if err == nil {
				req.Header.Set("Content-Type", "application/soap+xml; charset=utf-8")
				var resp *http.Response
				if resp, err = m.client.Do(req); err == nil {
					_, _ = io.Copy(io.Discard, io.LimitReader(resp.Body, 4096))
					_ = resp.Body.Close()
				}
			}
			cancel()
			if err != nil {
				log.Printf("[onvif] Notify delivery failed: %v", err)
			}
		}
	}
}

func notifications(msgs []events.Message) string {
	var b strings.Builder
	for _, m := range msgs {
		b.WriteString(events.NotificationXML(m))
	}
	return b.String()
}

var durationPattern = regexp.MustCompile(`^P(?:(\d+)D)?(?:T(?:(\d+)H)?(?:(\d+)M)?(?:(\d+(?:\.\d+)?)S)?)?$`)

// parseDuration reads an xsd:duration (days and smaller units).
func parseDuration(v string) (time.Duration, bool) {
	match := durationPattern.FindStringSubmatch(v)
	if match == nil || strings.HasSuffix(v, "P") || strings.HasSuffix(v, "T") {
		return 0, false
	}
	var total float64
	for i, unit := range []float64{86400, 3600, 60, 1} {
		if match[i+1] != "" {
			f, err := strconv.ParseFloat(match[i+1], 64)
			if err != nil {
				return 0, false
			}
			total += f * unit
		}
	}
	total = min(total, maxTermination.Seconds())
	return time.Duration(total * float64(time.Second)), true
}

// termination reads an AbsoluteOrRelativeTime value as a time from now.
func (s *Server) termination(v string) (time.Duration, error) {
	if v == "" {
		return defaultTermination, nil
	}
	if d, ok := parseDuration(v); ok && d > 0 {
		return d, nil
	}
	if at, err := time.Parse(time.RFC3339Nano, v); err == nil {
		if d := at.Sub(s.deviceNow()); d > 0 {
			return min(d, maxTermination), nil
		}
	}
	return 0, senderFault("ter:InvalidArgVal/ter:InvalidTerminationTime", "Invalid termination time: "+v)
}

func filterFrom(req *node) (events.Filter, error) {
	f := req.child("Filter")
	filter, err := events.ParseFilter(f.str("TopicExpression"), f.str("MessageContent"))
	if err != nil {
		return filter, senderFault("ter:InvalidArgVal/ter:InvalidFilterFault", err.Error())
	}
	return filter, nil
}

func (s *Server) times(ttl time.Duration) (current, terminate string) {
	now := s.deviceNow().UTC()
	return now.Format(time.RFC3339), now.Add(ttl).Format(time.RFC3339)
}

func responseEvents(inner string) string {
	return inner
}

func eventCapabilities(element string) string {
	name, _, _ := strings.Cut(element, " ")
	_ = name
	return fmt.Sprintf(`<%s WSSubscriptionPolicySupport="true" WSPullPointSupport="true" WSPausableSubscriptionManagerInterfaceSupport="false" MaxNotificationProducers="%[2]d" MaxPullPoints="%[2]d" PersistentNotificationStorage="false"/>`,
		element, maxSubscriptions)
}

const tevAttrs = `xmlns:tev="` + namespaceEventsWSDL + `" xmlns:wsnt="` + nsWSNT + `" xmlns:wsa5="` + nsWSA5 + `" xmlns:tns1="` + nsTopics + `"`

// eventService handles the event service and the per-subscription endpoints
// (id != ""). ok is false for unknown actions.
func (s *Server) eventService(action string, req *node, host, id string, ctx context.Context) (resp string, ok bool, err error) {
	cfg := s.cfgMgr.Get()

	if id != "" {
		sub := s.subs.get(id)
		if sub == nil {
			return "", true, senderFault("ter:InvalidArgVal/wsrf-rw:ResourceUnknownFault", "The subscription does not exist")
		}
		switch action {
		case "PullMessages":
			return s.pullMessages(sub, req, ctx)
		case "Unsubscribe":
			s.subs.remove(id)
			return `<wsnt:UnsubscribeResponse xmlns:wsnt="` + nsWSNT + `"/>`, true, nil
		case "Renew":
			ttl, err := s.termination(req.str("TerminationTime"))
			if err != nil {
				return "", true, err
			}
			sub.mu.Lock()
			sub.expires = time.Now().Add(ttl)
			sub.mu.Unlock()
			current, terminate := s.times(ttl)
			return fmt.Sprintf(`<wsnt:RenewResponse xmlns:wsnt="%s"><wsnt:TerminationTime>%s</wsnt:TerminationTime><wsnt:CurrentTime>%s</wsnt:CurrentTime></wsnt:RenewResponse>`,
				nsWSNT, terminate, current), true, nil
		case "SetSynchronizationPoint":
			for _, m := range s.events.Properties() {
				sub.push(m)
			}
			return `<tev:SetSynchronizationPointResponse ` + tevAttrs + `/>`, true, nil
		}
		return "", false, nil
	}

	switch action {
	case "GetServiceCapabilities":
		resp = `<tev:GetServiceCapabilitiesResponse ` + tevAttrs + `>` + eventCapabilities("tev:Capabilities") + `</tev:GetServiceCapabilitiesResponse>`
	case "GetEventProperties":
		resp = eventProperties()
	case "CreatePullPointSubscription", "Subscribe":
		filter, ferr := filterFrom(req)
		if ferr != nil {
			return "", true, ferr
		}
		terminationElem := "InitialTerminationTime"
		ttl, terr := s.termination(req.str(terminationElem))
		if terr != nil {
			return "", true, terr
		}
		consumer := ""
		if action == "Subscribe" {
			consumer = req.str("ConsumerReference", "Address")
			u, uerr := url.Parse(consumer)
			if uerr != nil || u.Scheme != "http" || u.Host == "" {
				return "", true, senderFault("ter:InvalidArgVal", "ConsumerReference must be an http URL")
			}
		}
		sub, aerr := s.subs.add(filter, consumer, ttl)
		if aerr != nil {
			return "", true, aerr
		}
		// Subscribers start from the current property states.
		for _, m := range s.events.Properties() {
			sub.push(m)
		}
		address := fmt.Sprintf("http://%s:%d/onvif/subscription/%s", host, config.PublicHTTPPort(cfg.Server), sub.id)
		current, terminate := s.times(ttl)
		if action == "Subscribe" {
			go s.subs.deliver(sub)
			resp = fmt.Sprintf(`<wsnt:SubscribeResponse %s><wsnt:SubscriptionReference><wsa5:Address>%s</wsa5:Address></wsnt:SubscriptionReference><wsnt:CurrentTime>%s</wsnt:CurrentTime><wsnt:TerminationTime>%s</wsnt:TerminationTime></wsnt:SubscribeResponse>`,
				tevAttrs, address, current, terminate)
		} else {
			resp = fmt.Sprintf(`<tev:CreatePullPointSubscriptionResponse %s><tev:SubscriptionReference><wsa5:Address>%s</wsa5:Address></tev:SubscriptionReference><wsnt:CurrentTime>%s</wsnt:CurrentTime><wsnt:TerminationTime>%s</wsnt:TerminationTime></tev:CreatePullPointSubscriptionResponse>`,
				tevAttrs, address, current, terminate)
		}
	default:
		return "", false, nil
	}
	return resp, true, nil
}

// pullMessages long-polls a pull point. Each pull also extends its lifetime.
func (s *Server) pullMessages(sub *subscription, req *node, ctx context.Context) (string, bool, error) {
	if sub.consumer != "" {
		return "", true, senderFault("ter:InvalidArgVal", "Not a pull point")
	}
	timeout, ok := parseDuration(req.str("Timeout"))
	if !ok {
		timeout = time.Second
	}
	timeout = min(timeout, maxPullTimeout)
	limit, err := strconv.Atoi(req.str("MessageLimit"))
	if err != nil || limit <= 0 {
		limit = subscriptionQueue
	}

	ttl := max(timeout+10*time.Second, defaultTermination)
	sub.mu.Lock()
	if until := time.Now().Add(ttl); until.After(sub.expires) {
		sub.expires = until
	}
	remaining := time.Until(sub.expires)
	sub.mu.Unlock()

	timer := time.NewTimer(timeout)
	defer timer.Stop()
	msgs := sub.take(limit)
wait:
	for len(msgs) == 0 {
		select {
		case <-sub.signal:
			msgs = sub.take(limit)
		case <-timer.C:
			break wait
		case <-sub.done:
			break wait
		case <-ctx.Done():
			break wait
		}
	}
	current, terminate := s.times(remaining)
	return fmt.Sprintf(`<tev:PullMessagesResponse %s><tev:CurrentTime>%s</tev:CurrentTime><tev:TerminationTime>%s</tev:TerminationTime>%s</tev:PullMessagesResponse>`,
		tevAttrs, current, terminate, notifications(msgs)), true, nil
}

// eventProperties advertises the topic tree and filter dialects.
func eventProperties() string {
	state := func(name string) string {
		return fmt.Sprintf(`<%[1]s wstop:topic="true"><tt:MessageDescription IsProperty="true"><tt:Source><tt:SimpleItemDescription Name="Source" Type="tt:ReferenceToken"/></tt:Source><tt:Data><tt:SimpleItemDescription Name="State" Type="xs:boolean"/></tt:Data></tt:MessageDescription></%[1]s>`, name)
	}
	image := func(name string) string {
		return fmt.Sprintf(`<%[1]s>%[2]s</%[1]s>`, name, state("ImagingService"))
	}
	return `<tev:GetEventPropertiesResponse ` + tevAttrs + ` xmlns:wstop="http://docs.oasis-open.org/wsn/t-1" xmlns:xs="http://www.w3.org/2001/XMLSchema">` +
		`<tev:TopicNamespaceLocation>http://www.onvif.org/onvif/ver10/topics/topicns.xml</tev:TopicNamespaceLocation>` +
		`<wsnt:FixedTopicSet>true</wsnt:FixedTopicSet><wstop:TopicSet>` +
		`<tns1:Media>` +
		`<ProfileChanged wstop:topic="true"><tt:MessageDescription IsProperty="false"><tt:Data><tt:SimpleItemDescription Name="Token" Type="tt:ReferenceToken"/></tt:Data></tt:MessageDescription></ProfileChanged>` +
		`<ConfigurationChanged wstop:topic="true"><tt:MessageDescription IsProperty="false"><tt:Data><tt:SimpleItemDescription Name="Token" Type="tt:ReferenceToken"/><tt:SimpleItemDescription Name="Type" Type="xs:string"/></tt:Data></tt:MessageDescription></ConfigurationChanged>` +
		`</tns1:Media>` +
		`<tns1:VideoSource>` + state("MotionAlarm") + image("ImageTooDark") + image("ImageTooBright") + image("ImageTooBlurry") + image("GlobalSceneChange") + `</tns1:VideoSource>` +
		`</wstop:TopicSet>` +
		`<wsnt:TopicExpressionDialect>` + dialectConcreteSet + `</wsnt:TopicExpressionDialect>` +
		`<wsnt:TopicExpressionDialect>` + dialectConcrete + `</wsnt:TopicExpressionDialect>` +
		`<tev:MessageContentFilterDialect>` + dialectItemFilter + `</tev:MessageContentFilterDialect>` +
		`<tev:MessageContentSchemaLocation>http://www.onvif.org/onvif/ver10/schema/onvif.xsd</tev:MessageContentSchemaLocation>` +
		`</tev:GetEventPropertiesResponse>`
}

// metadataDocument wraps content in a tt:MetadataStream document.
func metadataDocument(content string) []byte {
	return []byte(`<?xml version="1.0" encoding="UTF-8"?><tt:MetadataStream xmlns:tt="` + NamespaceONVIFSchema + `" xmlns:wsnt="` + nsWSNT + `" xmlns:tns1="` + nsTopics + `">` + content + `</tt:MetadataStream>`)
}

func (s *Server) metadataEvent(cfg config.MetadataConfig, m events.Message) {
	if s.metadata == nil || !cfg.Events {
		return
	}
	filter, err := events.ParseFilter(cfg.TopicFilter, "")
	if err != nil || !filter.Match(m) {
		return
	}
	s.metadata(metadataDocument("<tt:Event>" + events.NotificationXML(m) + "</tt:Event>"))
}

func (s *Server) metadataPTZ(cfg config.Config) {
	mc := cfg.EffectiveMetadata()
	if s.metadata == nil || !cfg.PTZ.Enabled || !(mc.PTZStatus || mc.PTZPosition) {
		return
	}
	pan, tilt, zoom, moving := s.ptz.GetStatus()
	var b strings.Builder
	b.WriteString("<tt:PTZ><tt:PTZStatus>")
	if mc.PTZPosition {
		fmt.Fprintf(&b, "<tt:Position>"+ptzPositionSpaceFormat+"</tt:Position>", pan, tilt, zoom)
	}
	if mc.PTZStatus {
		status := "IDLE"
		if moving {
			status = "MOVING"
		}
		fmt.Fprintf(&b, "<tt:MoveStatus><tt:PanTilt>%[1]s</tt:PanTilt><tt:Zoom>%[1]s</tt:Zoom></tt:MoveStatus>", status)
	}
	fmt.Fprintf(&b, "<tt:UtcTime>%s</tt:UtcTime></tt:PTZStatus></tt:PTZ>", s.deviceNow().UTC().Format(time.RFC3339))
	s.metadata(metadataDocument(b.String()))
}

// sendMetadataSnapshot is the metadata "key frame": PTZ status and every
// current property state.
func (s *Server) sendMetadataSnapshot() {
	cfg := s.cfgMgr.Get()
	s.metadataPTZ(cfg)
	for _, m := range s.events.Properties() {
		s.metadataEvent(cfg.EffectiveMetadata(), m)
	}
}

// StartMetadata streams events and a periodic PTZ status through write until
// ctx is cancelled.
func (s *Server) StartMetadata(ctx context.Context, write func([]byte)) {
	s.metadata = write
	queue := make(chan events.Message, 64)
	cancel := s.events.Subscribe(func(m events.Message) {
		select {
		case queue <- m:
		default:
		}
	})
	s.wg.Add(1)
	go func() {
		defer s.wg.Done()
		defer cancel()
		ticker := time.NewTicker(time.Second)
		defer ticker.Stop()
		ticks := 0
		for {
			select {
			case <-ctx.Done():
				return
			case m := <-queue:
				s.metadataEvent(s.cfgMgr.Get().EffectiveMetadata(), m)
			case <-ticker.C:
				// Late joiners learn the property states every few seconds.
				if ticks++; ticks%5 == 0 {
					s.sendMetadataSnapshot()
				} else {
					s.metadataPTZ(s.cfgMgr.Get())
				}
			}
		}
	}()
}

// Close ends every subscription and waits for the metadata writer. The caller
// must cancel the context given to StartMetadata first.
func (s *Server) Close() {
	s.subs.close()
	s.wg.Wait()
}
