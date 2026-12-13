package camera

import (
	"context"
	"fmt"
	"log"
	"strings"
	"time"

	"mockcam/internal/config"
	"mockcam/internal/events"
)

// Optional abilities of the supervisor and the RTSP server. Fakes and reduced
// setups simply do not implement them.
type (
	pictureRefresher interface{ RefreshProfile(token string) error }
	streamRefresher  interface{ Refresh() }
	multicaster      interface {
		SetMulticast(token, ip string, port int) error
	}
)

// alarms maps the alarm names of the REST API to event topics.
var alarms = map[string]string{
	"motion":       events.TopicMotionAlarm,
	"too_dark":     events.TopicTooDark,
	"too_bright":   events.TopicTooBright,
	"too_blurry":   events.TopicTooBlurry,
	"scene_change": events.TopicGlobalSceneChange,
}

// SetEvents installs the device event bus. Call it before serving requests.
func (c *Controller) SetEvents(bus *events.Bus) { c.events = bus }

// SetAlarm raises or clears a motion or tamper alarm, which ONVIF subscribers
// and the metadata stream receive.
func (c *Controller) SetAlarm(name string, active bool) error {
	topic, ok := alarms[strings.ToLower(strings.TrimSpace(name))]
	if !ok {
		return fmt.Errorf("%w: unknown alarm %q", ErrInvalid, name)
	}
	c.events.SetState(topic, active)
	return nil
}

// RunMotionSimulator raises the motion alarm periodically while a profile
// draws the moving motion box. It returns when ctx is cancelled.
func (c *Controller) RunMotionSimulator(ctx context.Context, active, idle time.Duration) {
	moving := false
	timer := time.NewTimer(idle)
	defer timer.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-timer.C:
		}
		enabled := false
		for _, p := range c.cfg.Get().Profiles {
			enabled = enabled || p.Video.EnableMotionBox
		}
		next := idle
		switch {
		case moving:
			moving = false
			c.events.SetState(events.TopicMotionAlarm, false)
		case enabled:
			moving, next = true, active
			c.events.SetState(events.TopicMotionAlarm, true)
		}
		timer.Reset(next)
	}
}

func (c *Controller) publishProfileChanged(token string) {
	c.events.Publish(events.Message{Topic: events.TopicProfileChanged, Data: []events.Item{{Name: "Token", Value: token}}})
}

func (c *Controller) publishConfigurationChanged(before, after config.ProfileConfig) {
	publish := func(kind, prefix string) {
		c.events.Publish(events.Message{Topic: events.TopicConfigurationChanged,
			Data: []events.Item{{Name: "Token", Value: prefix + after.Token}, {Name: "Type", Value: kind}}})
	}
	if before.Video != after.Video {
		publish("VideoEncoder", "VEC_")
	}
	if before.Audio != after.Audio && after.Audio.Enabled {
		publish("AudioEncoder", "AEC_")
	}
}

// --- ONVIF backend (onvif.Backend) ------------------------------------------

// UpdateStreamProfile applies an encoder change requested over ONVIF.
func (c *Controller) UpdateStreamProfile(p config.ProfileConfig) error {
	return c.applyProfile(p.Token, p)
}

// SyncPoint makes a stream emit a key frame without interrupting it.
func (c *Controller) SyncPoint(token string) error {
	if r, ok := c.sup.(pictureRefresher); ok {
		return r.RefreshProfile(token)
	}
	return nil
}

// ApplyPicture re-renders every stream after imaging or OSD changes.
func (c *Controller) ApplyPicture() {
	r, ok := c.sup.(pictureRefresher)
	if !ok {
		return
	}
	for _, p := range c.cfg.Get().Profiles {
		if err := r.RefreshProfile(p.Token); err != nil {
			log.Printf("[camera] Warning: failed to refresh profile '%s': %v", p.Token, err)
		}
	}
}

// RefreshStreams re-reads the media profile composition of the RTSP server.
func (c *Controller) RefreshStreams() {
	if r, ok := c.rtsp.(streamRefresher); ok {
		r.Refresh()
	}
}

// SetMulticast starts or stops explicit multicast streaming of a profile.
func (c *Controller) SetMulticast(token, ip string, port int) error {
	m, ok := c.rtsp.(multicaster)
	if !ok {
		if ip == "" {
			return nil
		}
		return fmt.Errorf("%w: multicast streaming is not available", ErrInvalid)
	}
	return m.SetMulticast(token, ip, port)
}

// Reboot restarts every stream in the background, so that the ONVIF reply is
// sent first.
func (c *Controller) Reboot() {
	go func() {
		for _, p := range c.cfg.Get().Profiles {
			if c.rtsp != nil {
				c.rtsp.CloseStream(p.Token)
			}
			if c.sup != nil {
				_ = c.sup.RestartProfile(p.Token)
			}
		}
	}()
}

// ApplyFactoryDefault brings the pipeline in line with a reset configuration:
// workers of removed profiles stop and the others restart.
func (c *Controller) ApplyFactoryDefault() {
	current := map[string]bool{}
	for _, p := range c.cfg.Get().Profiles {
		current[p.Token] = true
	}
	if c.sup != nil {
		for _, w := range c.sup.Status() {
			if current[w.Token] {
				continue
			}
			c.sup.StopProfile(w.Token)
			if c.rtsp != nil {
				c.rtsp.CloseStream(w.Token)
			}
			if c.frames != nil {
				c.frames.Forget(w.Token)
			}
		}
		for token := range current {
			_ = c.sup.RestartProfile(token)
		}
	}
	for _, topic := range alarms {
		c.events.SetState(topic, false)
	}
	c.RefreshStreams()
}
