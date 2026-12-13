package events

import "testing"

func TestFilterMatching(t *testing.T) {
	motion := Message{Topic: TopicMotionAlarm, Data: []Item{{"State", "true"}}}
	profile := Message{Topic: TopicProfileChanged, Data: []Item{{"Token", "p1"}}}

	cases := []struct {
		name, topic, content string
		motion, profile      bool
	}{
		{"empty matches all", "", "", true, true},
		{"subtree", "tns1:VideoSource//.", "", true, false},
		{"alternatives", "tns1:VideoSource/MotionAlarm|tns1:Media/ProfileChanged", "", true, true},
		{"content", "", `boolean(//tt:SimpleItem[@Name="State" and @Value="true"])`, true, false},
		{"negated content", "", `not(boolean(//tt:SimpleItem[@Name="State" and @Value="true"]))`, false, true},
		{"or", "", `boolean(//tt:SimpleItem[@Name="Token" and @Value="p1"]) or boolean(//tt:SimpleItem[@Name="State" and @Value="true"])`, true, true},
	}
	for _, c := range cases {
		f, err := ParseFilter(c.topic, c.content)
		if err != nil {
			t.Fatalf("%s: %v", c.name, err)
		}
		if got := f.Match(motion); got != c.motion {
			t.Errorf("%s: motion match = %v", c.name, got)
		}
		if got := f.Match(profile); got != c.profile {
			t.Errorf("%s: profile match = %v", c.name, got)
		}
	}
	for _, bad := range []string{"boolean(", "count(//x) > 1", "boolean(//tt:SimpleItem[@Name=\"a\"]) and"} {
		if _, err := ParseFilter("", bad); err == nil {
			t.Errorf("filter %q was accepted", bad)
		}
	}
}

func TestBusKeepsPropertyStates(t *testing.T) {
	bus := NewBus()
	var got []Message
	cancel := bus.Subscribe(func(m Message) { got = append(got, m) })

	if !bus.SetState(TopicMotionAlarm, true) {
		t.Fatal("motion is a known property")
	}
	bus.SetState(TopicMotionAlarm, true) // unchanged: not published
	if bus.SetState("tns1:Unknown", true) {
		t.Fatal("unknown topics must be rejected")
	}
	if len(got) != 1 || got[0].Operation != Changed || got[0].Data[0].Value != "true" {
		t.Fatalf("published = %+v", got)
	}

	found := false
	for _, m := range bus.Properties() {
		if m.Operation != Initialized {
			t.Fatalf("Properties must be Initialized: %+v", m)
		}
		found = found || (m.Topic == TopicMotionAlarm && m.Data[0].Value == "true")
	}
	if !found {
		t.Fatal("current motion state missing")
	}

	cancel()
	bus.SetState(TopicMotionAlarm, false)
	if len(got) != 1 {
		t.Fatal("cancelled subscriber was called")
	}
}
