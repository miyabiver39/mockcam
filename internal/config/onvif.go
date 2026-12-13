package config

import "slices"

// ONVIFConfig holds the state that ONVIF clients may change at runtime. The
// network settings are virtual: they are stored and reported back so clients
// can exercise the operations, but the host's network is never touched.
type ONVIFConfig struct {
	Users         []User           `json:"users,omitempty"` // accounts in addition to server.auth_user
	Scopes        []string         `json:"scopes,omitempty"`
	DiscoveryMode string           `json:"discovery_mode,omitempty"` // "Discoverable" or "NonDiscoverable"
	Profiles      []MediaProfile   `json:"profiles,omitempty"`       // profiles created or re-composed through ONVIF
	Network       NetworkSettings  `json:"network"`
	Time          TimeSettings     `json:"time"`
	Imaging       *ImagingSettings `json:"imaging,omitempty"`
	OSDs          []OSD            `json:"osds,omitempty"`
	Metadata      *MetadataConfig  `json:"metadata,omitempty"`
	// ConfigNames holds names given to configurations by ONVIF clients.
	ConfigNames map[string]string    `json:"config_names,omitempty"`
	Multicast   map[string]Multicast `json:"multicast,omitempty"` // by configuration token
	PTZTimeout  string               `json:"ptz_timeout,omitempty"`
}

// Multicast is the multicast destination of an encoder or metadata configuration.
type Multicast struct {
	Address string `json:"address"`
	Port    int    `json:"port"`
	TTL     int    `json:"ttl"`
}

// User is an ONVIF user account. Level is Administrator, Operator or User.
type User struct {
	Username string `json:"username"`
	Password string `json:"password"`
	Level    string `json:"level"`
}

// ONVIF user levels.
const (
	LevelAdministrator = "Administrator"
	LevelOperator      = "Operator"
	LevelUser          = "User"
)

// MediaProfile is the composition of one ONVIF media profile. Each field is a
// configuration token; an empty field means the configuration is not part of
// the profile. VideoEncoder "VEC_<token>" refers to the stream profile <token>.
type MediaProfile struct {
	Token        string `json:"token"`
	Name         string `json:"name"`
	VideoSource  string `json:"video_source,omitempty"`
	VideoEncoder string `json:"video_encoder,omitempty"`
	AudioSource  string `json:"audio_source,omitempty"`
	AudioEncoder string `json:"audio_encoder,omitempty"`
	Metadata     string `json:"metadata,omitempty"`
	PTZ          string `json:"ptz,omitempty"`
	Fixed        bool   `json:"-"` // backed by a stream profile; cannot be deleted
}

// NetworkSettings is the virtual network configuration.
type NetworkSettings struct {
	Hostname         string   `json:"hostname,omitempty"`
	HostnameFromDHCP bool     `json:"hostname_from_dhcp,omitempty"`
	DNSFromDHCP      bool     `json:"dns_from_dhcp,omitempty"`
	DNSServers       []string `json:"dns_servers,omitempty"`
	SearchDomains    []string `json:"search_domains,omitempty"`
	NTPFromDHCP      bool     `json:"ntp_from_dhcp,omitempty"`
	NTPServers       []string `json:"ntp_servers,omitempty"`
	Gateways         []string `json:"gateways,omitempty"`
	DHCP             bool     `json:"dhcp,omitempty"`
	Address          string   `json:"address,omitempty"`
	PrefixLength     int      `json:"prefix_length,omitempty"`
	MTU              int      `json:"mtu,omitempty"`
	HTTPEnabled      *bool    `json:"http_enabled,omitempty"`
	RTSPEnabled      *bool    `json:"rtsp_enabled,omitempty"`
}

// TimeSettings is the virtual device clock.
type TimeSettings struct {
	Type            string `json:"type,omitempty"` // "Manual" or "NTP"
	DaylightSavings bool   `json:"daylight_savings,omitempty"`
	TimeZone        string `json:"time_zone,omitempty"`
	OffsetSeconds   int64  `json:"offset_seconds,omitempty"`
}

// ImagingSettings are applied to the generated picture. 50 is neutral.
type ImagingSettings struct {
	Brightness      float64 `json:"brightness"`
	ColorSaturation float64 `json:"color_saturation"`
	Contrast        float64 `json:"contrast"`
	Sharpness       float64 `json:"sharpness"`
}

// DefaultImaging returns neutral imaging settings.
func DefaultImaging() ImagingSettings {
	return ImagingSettings{Brightness: 50, ColorSaturation: 50, Contrast: 50, Sharpness: 50}
}

// OSD is a text overlay created through ONVIF.
type OSD struct {
	Token       string  `json:"token"`
	VideoSource string  `json:"video_source"` // video source configuration token
	Position    string  `json:"position"`     // UpperLeft, UpperRight, LowerLeft, LowerRight, Custom
	X           float64 `json:"x,omitempty"`  // -1..1, only for Custom
	Y           float64 `json:"y,omitempty"`
	TextType    string  `json:"text_type"` // Plain, Date, Time, DateAndTime
	Text        string  `json:"text,omitempty"`
	FontSize    int     `json:"font_size,omitempty"`
}

// MetadataConfig is the single shared metadata configuration.
type MetadataConfig struct {
	PTZStatus   bool   `json:"ptz_status"`
	PTZPosition bool   `json:"ptz_position"`
	Events      bool   `json:"events"`
	TopicFilter string `json:"topic_filter,omitempty"`
}

// MetadataConfigToken is the token of the shared metadata configuration.
const MetadataConfigToken = "MetadataConfig_1"

// PTZConfigToken is the token of the shared PTZ configuration.
const PTZConfigToken = "PTZConfig_1"

// EffectiveImaging returns the stored imaging settings or the neutral ones.
func (c Config) EffectiveImaging() ImagingSettings {
	if c.ONVIF.Imaging != nil {
		return *c.ONVIF.Imaging
	}
	return DefaultImaging()
}

// EffectiveMetadata returns the stored metadata configuration or the default.
func (c Config) EffectiveMetadata() MetadataConfig {
	if c.ONVIF.Metadata != nil {
		return *c.ONVIF.Metadata
	}
	return MetadataConfig{PTZStatus: true, PTZPosition: true, Events: true}
}

// UserLevel returns the level and password of an account.
func (c Config) UserLevel(name string) (level, password string, ok bool) {
	if name == "" {
		return "", "", false
	}
	if name == c.Server.AuthUser {
		return LevelAdministrator, c.Server.AuthPass, true
	}
	for _, u := range c.ONVIF.Users {
		if u.Username == name {
			return u.Level, u.Password, true
		}
	}
	return "", "", false
}

// StreamProfile returns the stream profile with the given token.
func (c Config) StreamProfile(token string) (ProfileConfig, bool) {
	for _, p := range c.Profiles {
		if p.Token == token {
			return p, true
		}
	}
	return ProfileConfig{}, false
}

// DefaultMediaProfile is the composition of a stream profile's fixed ONVIF
// profile before any ONVIF client changes it.
func (c Config) DefaultMediaProfile(p ProfileConfig) MediaProfile {
	m := MediaProfile{
		Token:        p.Token,
		Name:         p.Name,
		VideoSource:  "VSC_" + p.Token,
		VideoEncoder: "VEC_" + p.Token,
		Fixed:        true,
	}
	if p.Audio.Enabled {
		m.AudioSource = "ASC_" + p.Token
		m.AudioEncoder = "AEC_" + p.Token
	}
	if c.PTZ.Enabled {
		m.PTZ = PTZConfigToken
	}
	return m
}

// MediaProfiles lists every ONVIF media profile: one fixed profile per stream
// profile (possibly re-composed) followed by the client-created ones. Tokens
// referring to removed or disabled stream profiles are dropped.
func (c Config) MediaProfiles() []MediaProfile {
	override := make(map[string]MediaProfile, len(c.ONVIF.Profiles))
	for _, m := range c.ONVIF.Profiles {
		override[m.Token] = m
	}
	out := make([]MediaProfile, 0, len(c.Profiles)+len(c.ONVIF.Profiles))
	for _, p := range c.Profiles {
		m, ok := override[p.Token]
		if !ok {
			m = c.DefaultMediaProfile(p)
		}
		m.Fixed = true
		m.Name = p.Name
		out = append(out, c.sanitize(m))
	}
	for _, m := range c.ONVIF.Profiles {
		if _, isStream := c.StreamProfile(m.Token); !isStream {
			m.Fixed = false
			out = append(out, c.sanitize(m))
		}
	}
	return out
}

// MediaProfile returns the composition of one media profile.
func (c Config) MediaProfile(token string) (MediaProfile, bool) {
	all := c.MediaProfiles()
	i := slices.IndexFunc(all, func(m MediaProfile) bool { return m.Token == token })
	if i < 0 {
		return MediaProfile{}, false
	}
	return all[i], true
}

// ConfigOwner resolves a "<prefix><stream token>" configuration token.
func (c Config) ConfigOwner(prefix, token string) (ProfileConfig, bool) {
	if len(token) <= len(prefix) || token[:len(prefix)] != prefix {
		return ProfileConfig{}, false
	}
	p, ok := c.StreamProfile(token[len(prefix):])
	if ok && (prefix == "AEC_" || prefix == "ASC_") && !p.Audio.Enabled {
		return ProfileConfig{}, false
	}
	return p, ok
}

func (c Config) sanitize(m MediaProfile) MediaProfile {
	keep := func(prefix string, token *string) {
		if _, ok := c.ConfigOwner(prefix, *token); !ok {
			*token = ""
		}
	}
	keep("VSC_", &m.VideoSource)
	keep("VEC_", &m.VideoEncoder)
	keep("ASC_", &m.AudioSource)
	keep("AEC_", &m.AudioEncoder)
	if !c.PTZ.Enabled {
		m.PTZ = ""
	}
	return m
}

// SetMediaProfile stores the composition of a media profile.
func (m *Manager) SetMediaProfile(p MediaProfile) error {
	return m.UpdateONVIF(func(c *Config) {
		i := slices.IndexFunc(c.ONVIF.Profiles, func(x MediaProfile) bool { return x.Token == p.Token })
		if i < 0 {
			c.ONVIF.Profiles = append(c.ONVIF.Profiles, p)
		} else {
			c.ONVIF.Profiles[i] = p
		}
	})
}

// UpdateONVIF applies fn to the live configuration and persists it. fn must
// only change the ONVIF section, server credentials or server settings.
func (m *Manager) UpdateONVIF(fn func(*Config)) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	fn(m.cfg)
	return m.saveLocked()
}
