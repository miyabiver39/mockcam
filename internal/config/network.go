package config

import (
	"os"
	"strconv"
)

// Environment variables describing how clients reach MockCam when that differs
// from what it listens on (port mapping in a container, NAT).
const (
	PublicHostEnv     = "MOCKCAM_PUBLIC_HOST"
	PublicHTTPPortEnv = "MOCKCAM_PUBLIC_HTTP_PORT"
	PublicRTSPPortEnv = "MOCKCAM_PUBLIC_RTSP_PORT"
)

func envPort(name string, fallback int) int {
	if v, err := strconv.Atoi(os.Getenv(name)); err == nil && validPort(v) {
		return v
	}
	return fallback
}

// PublicHTTPPort is the HTTP port advertised to clients.
func PublicHTTPPort(s ServerConfig) int { return envPort(PublicHTTPPortEnv, s.HTTPPort) }

// PublicRTSPPort is the RTSP port advertised to clients.
func PublicRTSPPort(s ServerConfig) int { return envPort(PublicRTSPPortEnv, s.RTSPPort) }
