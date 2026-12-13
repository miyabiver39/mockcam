// Package events is the device's event bus. ONVIF pull points, push
// subscriptions and the RTSP metadata stream all consume the same messages.
package events

import (
	"encoding/xml"
	"sort"
	"strings"
	"sync"
	"time"
)

// Topics emitted by MockCam (tns1 = http://www.onvif.org/ver10/topics).
const (
	TopicProfileChanged       = "tns1:Media/ProfileChanged"
	TopicConfigurationChanged = "tns1:Media/ConfigurationChanged"
	TopicMotionAlarm          = "tns1:VideoSource/MotionAlarm"
	TopicTooDark              = "tns1:VideoSource/ImageTooDark/ImagingService"
	TopicTooBright            = "tns1:VideoSource/ImageTooBright/ImagingService"
	TopicTooBlurry            = "tns1:VideoSource/ImageTooBlurry/ImagingService"
	TopicGlobalSceneChange    = "tns1:VideoSource/GlobalSceneChange/ImagingService"
)

// Property operations.
const (
	Initialized = "Initialized"
	Changed     = "Changed"
)

// VideoSourceToken is the source item value of video source events.
const VideoSourceToken = "VideoSource_1"

// Item is one SimpleItem of a message.
type Item struct{ Name, Value string }

// Message is one notification. Operation is empty for plain (non-property)
// events.
type Message struct {
	Topic     string
	Time      time.Time
	Operation string
	Source    []Item
	Data      []Item
}

// Property reports whether the message describes a state that subscribers can
// ask for again (SetSynchronizationPoint).
func (m Message) Property() bool { return m.Operation != "" }

func (m Message) key() string {
	var b strings.Builder
	b.WriteString(m.Topic)
	for _, i := range m.Source {
		b.WriteString("|" + i.Name + "=" + i.Value)
	}
	return b.String()
}

// Bus keeps the current property states and fans messages out.
type Bus struct {
	mu     sync.Mutex
	state  map[string]Message
	subs   map[int]func(Message)
	nextID int
	now    func() time.Time
}

// stateTopics are the boolean properties that always have a value.
var stateTopics = []string{TopicMotionAlarm, TopicTooDark, TopicTooBright, TopicTooBlurry, TopicGlobalSceneChange}

// NewBus creates a bus with every alarm property initialised to false.
func NewBus() *Bus {
	b := &Bus{state: make(map[string]Message), subs: make(map[int]func(Message)), now: time.Now}
	for _, t := range stateTopics {
		m := stateMessage(t, false, b.now(), Initialized)
		b.state[m.key()] = m
	}
	return b
}

func stateMessage(topic string, active bool, at time.Time, op string) Message {
	value := "false"
	if active {
		value = "true"
	}
	return Message{
		Topic: topic, Time: at, Operation: op,
		Source: []Item{{"Source", VideoSourceToken}},
		Data:   []Item{{"State", value}},
	}
}

// Publish delivers m to every subscriber. Subscribers must not block.
func (b *Bus) Publish(m Message) {
	if b == nil {
		return
	}
	b.mu.Lock()
	defer b.mu.Unlock()
	if m.Time.IsZero() {
		m.Time = b.now()
	}
	if m.Property() {
		b.state[m.key()] = m
	}
	for _, fn := range b.subs {
		fn(m)
	}
}

// SetState changes a boolean alarm property; unchanged values are ignored.
// It reports whether topic is a known property.
func (b *Bus) SetState(topic string, active bool) bool {
	if b == nil {
		return false
	}
	m := stateMessage(topic, active, b.now(), Changed)
	b.mu.Lock()
	old, known := b.state[m.key()]
	b.mu.Unlock()
	if !known {
		return false
	}
	if old.Data[0].Value != m.Data[0].Value {
		b.Publish(m)
	}
	return true
}

// Properties returns the current property states marked Initialized.
func (b *Bus) Properties() []Message {
	if b == nil {
		return nil
	}
	b.mu.Lock()
	defer b.mu.Unlock()
	keys := make([]string, 0, len(b.state))
	for k := range b.state {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	out := make([]Message, 0, len(keys))
	for _, k := range keys {
		m := b.state[k]
		m.Operation = Initialized
		out = append(out, m)
	}
	return out
}

// Subscribe registers fn and returns a function that removes it.
func (b *Bus) Subscribe(fn func(Message)) func() {
	if b == nil {
		return func() {}
	}
	b.mu.Lock()
	defer b.mu.Unlock()
	id := b.nextID
	b.nextID++
	b.subs[id] = fn
	return func() {
		b.mu.Lock()
		defer b.mu.Unlock()
		delete(b.subs, id)
	}
}

func escape(s string) string {
	var b strings.Builder
	_ = xml.EscapeText(&b, []byte(s))
	return b.String()
}

func writeItems(b *strings.Builder, elem string, items []Item) {
	if len(items) == 0 {
		return
	}
	b.WriteString("<tt:" + elem + ">")
	for _, i := range items {
		b.WriteString(`<tt:SimpleItem Name="` + escape(i.Name) + `" Value="` + escape(i.Value) + `"/>`)
	}
	b.WriteString("</tt:" + elem + ">")
}

// NotificationXML renders the wsnt:NotificationMessage of m. The wsnt, tt and
// tns1 prefixes must be declared by the enclosing document.
func NotificationXML(m Message) string {
	var b strings.Builder
	b.WriteString(`<wsnt:NotificationMessage><wsnt:Topic Dialect="http://www.onvif.org/ver10/tev/topicExpression/ConcreteSet">`)
	b.WriteString(m.Topic)
	b.WriteString(`</wsnt:Topic><wsnt:Message><tt:Message UtcTime="` + m.Time.UTC().Format(time.RFC3339Nano) + `"`)
	if m.Operation != "" {
		b.WriteString(` PropertyOperation="` + m.Operation + `"`)
	}
	b.WriteString(">")
	writeItems(&b, "Source", m.Source)
	writeItems(&b, "Data", m.Data)
	b.WriteString("</tt:Message></wsnt:Message></wsnt:NotificationMessage>")
	return b.String()
}
