package camera

import (
	"context"
	"errors"
	"path/filepath"
	"slices"
	"testing"
	"time"

	"mockcam/internal/config"
	"mockcam/internal/events"
	"mockcam/internal/onvif"
)

type refreshingSup struct {
	fakeSup
	refreshed []string
}

func (f *refreshingSup) RefreshProfile(t string) error {
	f.refreshed = append(f.refreshed, t)
	return nil
}

type multicastRTSP struct {
	fakeRTSP
	refreshes int
	multicast string
}

func (f *multicastRTSP) Refresh() { f.refreshes++ }
func (f *multicastRTSP) SetMulticast(token, ip string, _ int) error {
	f.multicast = token + " " + ip
	return nil
}

func newDeviceController(t *testing.T) (*Controller, *refreshingSup, *multicastRTSP, *events.Bus) {
	t.Helper()
	cfg, err := config.NewManager(filepath.Join(t.TempDir(), "settings.json"))
	if err != nil {
		t.Fatal(err)
	}
	ptz := onvif.NewPTZController(cfg)
	t.Cleanup(ptz.WaitSync)
	sup, rt, bus := &refreshingSup{}, &multicastRTSP{}, events.NewBus()
	c := New(cfg, sup, rt, ptz, nil, nil)
	c.SetEvents(bus)
	return c, sup, rt, bus
}

func TestSetAlarm(t *testing.T) {
	c, _, _, bus := newDeviceController(t)
	var topics []string
	bus.Subscribe(func(m events.Message) { topics = append(topics, m.Topic) })

	if err := c.SetAlarm(" Motion ", true); err != nil {
		t.Fatal(err)
	}
	if err := c.SetAlarm("fire", true); !errors.Is(err, ErrInvalid) {
		t.Fatalf("unknown alarm: %v", err)
	}
	if !slices.Contains(topics, events.TopicMotionAlarm) {
		t.Fatalf("topics = %v", topics)
	}
}

func TestMotionSimulator(t *testing.T) {
	c, _, _, bus := newDeviceController(t)
	p := c.cfg.Get().Profiles[0]
	p.Video.EnableMotionBox = true
	if err := c.cfg.UpdateProfile(p.Token, p); err != nil {
		t.Fatal(err)
	}
	states := make(chan string, 16)
	bus.Subscribe(func(m events.Message) {
		if m.Topic == events.TopicMotionAlarm {
			select {
			case states <- m.Data[0].Value:
			default:
			}
		}
	})
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan struct{})
	go func() {
		defer close(done)
		c.RunMotionSimulator(ctx, time.Millisecond, time.Millisecond)
	}()
	for _, want := range []string{"true", "false"} {
		select {
		case got := <-states:
			if got != want {
				t.Errorf("state = %s, want %s", got, want)
			}
		case <-time.After(5 * time.Second):
			t.Fatal("no motion event")
		}
	}
	cancel()
	<-done
}

func TestONVIFBackend(t *testing.T) {
	c, sup, rt, _ := newDeviceController(t)

	if err := c.SyncPoint("Profile_1"); err != nil {
		t.Fatal(err)
	}
	c.ApplyPicture()
	if len(sup.refreshed) != 3 {
		t.Fatalf("refreshed = %v", sup.refreshed)
	}
	c.RefreshStreams()
	if rt.refreshes != 1 {
		t.Fatal("streams not refreshed")
	}
	if err := c.SetMulticast("Profile_1", "239.0.0.1", 40000); err != nil || rt.multicast != "Profile_1 239.0.0.1" {
		t.Fatalf("multicast = %q, %v", rt.multicast, err)
	}

	p := c.cfg.Get().Profiles[0]
	p.Video.Framerate = 12
	if err := c.UpdateStreamProfile(p); err != nil {
		t.Fatal(err)
	}
	if got, _ := c.cfg.GetProfile(p.Token); got.Video.Framerate != 12 || !slices.Contains(sup.restarted, p.Token) {
		t.Fatal("profile change was not applied")
	}

	// The fake supervisor runs Profile_1; after it is removed from the
	// configuration a factory default must stop its worker.
	if err := c.cfg.DeleteProfile("Profile_1"); err != nil {
		t.Fatal(err)
	}
	c.ApplyFactoryDefault()
	if !slices.Contains(sup.stopped, "Profile_1") || !slices.Contains(rt.closed, "Profile_1") {
		t.Fatalf("stopped = %v, closed = %v", sup.stopped, rt.closed)
	}
}

func TestONVIFBackendWithoutOptionalAbilities(t *testing.T) {
	c, _, _, _ := newController(t)
	if err := c.SyncPoint("Profile_1"); err != nil {
		t.Fatal(err)
	}
	c.ApplyPicture()
	c.RefreshStreams()
	if err := c.SetMulticast("Profile_1", "", 0); err != nil {
		t.Fatal(err)
	}
	if err := c.SetMulticast("Profile_1", "239.0.0.1", 40000); !errors.Is(err, ErrInvalid) {
		t.Fatalf("err = %v", err)
	}
}
