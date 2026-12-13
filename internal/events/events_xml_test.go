package events

import (
	"encoding/xml"
	"strings"
	"testing"
	"time"
)

func TestNotificationXMLEscapesItems(t *testing.T) {
	got := NotificationXML(Message{
		Topic: TopicMotionAlarm, Operation: Changed, Time: time.Date(2026, 1, 2, 3, 4, 5, 0, time.UTC),
		Source: []Item{{Name: "Source", Value: VideoSourceToken}},
		Data:   []Item{{Name: "State", Value: `a<b&"c`}},
	})
	for _, want := range []string{TopicMotionAlarm, `PropertyOperation="Changed"`, "2026-01-02T03:04:05Z", "<tt:Source>", "a&lt;b&amp;&#34;c"} {
		if !strings.Contains(got, want) {
			t.Errorf("missing %q in %s", want, got)
		}
	}
	plain := NotificationXML(Message{Topic: TopicProfileChanged})
	if strings.Contains(plain, "PropertyOperation") || strings.Contains(plain, "<tt:Data>") {
		t.Errorf("plain event = %s", plain)
	}
	if err := xml.Unmarshal([]byte(got), new(struct{})); err != nil {
		t.Fatal(err)
	}
}

func TestNilBusSubscribe(t *testing.T) {
	var b *Bus
	b.Subscribe(func(Message) {})()
}
