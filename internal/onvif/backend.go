package onvif

import "mockcam/internal/config"

// Backend performs the side effects of ONVIF write operations. The camera core
// implements it; without one the configuration is only persisted.
type Backend interface {
	// UpdateStreamProfile validates, stores and applies a stream profile.
	UpdateStreamProfile(p config.ProfileConfig) error
	// SyncPoint makes the encoder of a stream profile emit a key frame.
	SyncPoint(token string) error
	// ApplyPicture re-renders every stream after imaging or OSD changes.
	ApplyPicture()
	// RefreshStreams re-reads the media profile composition.
	RefreshStreams()
	// SetMulticast starts (ip != "") or stops explicit multicast streaming.
	SetMulticast(token, ip string, port int) error
	// Reboot restarts the streaming pipeline.
	Reboot()
	// ApplyFactoryDefault restarts the pipeline after the configuration was reset.
	ApplyFactoryDefault()
}

type configBackend struct{ cfgMgr *config.Manager }

func (b configBackend) UpdateStreamProfile(p config.ProfileConfig) error {
	if err := config.ValidateProfile(p); err != nil {
		return err
	}
	return b.cfgMgr.UpdateProfile(p.Token, p)
}
func (configBackend) SyncPoint(string) error                 { return nil }
func (configBackend) ApplyPicture()                          {}
func (configBackend) RefreshStreams()                        {}
func (configBackend) SetMulticast(string, string, int) error { return nil }
func (configBackend) Reboot()                                {}
func (configBackend) ApplyFactoryDefault()                   {}
