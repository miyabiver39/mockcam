package onvif

import (
	"fmt"
	"strconv"

	"mockcam/internal/config"
	"mockcam/internal/events"
)

func responseImaging(action, inner string) string {
	return fmt.Sprintf(`<timg:%[1]sResponse xmlns:timg="%[2]s">%[3]s</timg:%[1]sResponse>`, action, namespaceImagingWSDL, inner)
}

func noVideoSource() error {
	return senderFault("ter:InvalidArgVal/ter:NoSource", "The requested video source does not exist")
}

// imaging handles the Imaging service. ok is false for unknown actions.
func (s *Server) imaging(action string, req *node) (resp string, ok bool, err error) {
	cfg := s.cfgMgr.Get()
	if action != "GetServiceCapabilities" && req.str("VideoSourceToken") != videoSourceToken {
		switch action {
		case "GetImagingSettings", "SetImagingSettings", "GetOptions", "GetMoveOptions", "GetStatus":
			return "", true, noVideoSource()
		}
	}
	switch action {
	case "GetServiceCapabilities":
		resp = responseImaging(action, `<timg:Capabilities ImageStabilization="false" Presets="false" AdaptablePreset="false"/>`)
	case "GetImagingSettings":
		im := cfg.EffectiveImaging()
		resp = responseImaging(action, fmt.Sprintf(`<timg:ImagingSettings><tt:Brightness>%g</tt:Brightness><tt:ColorSaturation>%g</tt:ColorSaturation><tt:Contrast>%g</tt:Contrast><tt:Sharpness>%g</tt:Sharpness></timg:ImagingSettings>`,
			im.Brightness, im.ColorSaturation, im.Contrast, im.Sharpness))
	case "GetOptions":
		rng := `<tt:Min>0</tt:Min><tt:Max>100</tt:Max>`
		resp = responseImaging(action, `<timg:ImagingOptions><tt:Brightness>`+rng+`</tt:Brightness><tt:ColorSaturation>`+rng+`</tt:ColorSaturation><tt:Contrast>`+rng+`</tt:Contrast><tt:Sharpness>`+rng+`</tt:Sharpness></timg:ImagingOptions>`)
	case "GetMoveOptions":
		resp = responseImaging(action, `<timg:MoveOptions/>`)
	case "SetImagingSettings":
		next := cfg.EffectiveImaging()
		settings := req.child("ImagingSettings")
		for name, dst := range map[string]*float64{
			"Brightness": &next.Brightness, "ColorSaturation": &next.ColorSaturation,
			"Contrast": &next.Contrast, "Sharpness": &next.Sharpness,
		} {
			if v := settings.str(name); v != "" {
				f, convErr := strconv.ParseFloat(v, 64)
				if convErr != nil || !(f >= 0 && f <= 100) {
					return "", true, senderFault("ter:InvalidArgVal/ter:SettingsInvalid", name+" must be within 0..100")
				}
				*dst = f
			}
		}
		if next != cfg.EffectiveImaging() {
			if err = s.cfgMgr.UpdateONVIF(func(c *config.Config) { c.ONVIF.Imaging = &next }); err != nil {
				return "", true, err
			}
			s.backend.ApplyPicture()
			// Extreme exposure is reported as tampering.
			s.events.SetState(events.TopicTooDark, next.Brightness <= 10)
			s.events.SetState(events.TopicTooBright, next.Brightness >= 90)
		}
		resp = responseImaging(action, "")
	default:
		return "", false, nil
	}
	return resp, true, nil
}

// deviceIO handles the DeviceIO service: one video source, one audio source
// and no outputs, relays or digital inputs.
func (s *Server) deviceIO(action string, _ *node) (resp string, ok bool) {
	cfg := s.cfgMgr.Get()
	wrap := func(inner string) string {
		return fmt.Sprintf(`<tmd:%[1]sResponse xmlns:tmd="%[2]s">%[3]s</tmd:%[1]sResponse>`, action, namespaceDeviceIOWSDL, inner)
	}
	hasAudio := false
	for _, p := range cfg.Profiles {
		hasAudio = hasAudio || p.Audio.Enabled
	}
	switch action {
	case "GetServiceCapabilities":
		return wrap(`<tmd:Capabilities VideoSources="1" VideoOutputs="0" AudioSources="1" AudioOutputs="0" RelayOutputs="0" DigitalInputs="0" SerialPorts="0"/>`), true
	case "GetVideoSources":
		return wrap(`<tmd:Token>` + videoSourceToken + `</tmd:Token>`), true
	case "GetAudioSources":
		if !hasAudio {
			return wrap(""), true
		}
		return wrap(`<tmd:Token>` + audioSourceToken + `</tmd:Token>`), true
	case "GetVideoOutputs", "GetAudioOutputs", "GetRelayOutputs", "GetDigitalInputs":
		return wrap(""), true
	}
	return "", false
}
