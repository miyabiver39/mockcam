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

// RTPPortEnv overrides server.rtp_port; 0 disables RTP over UDP and multicast.
const RTPPortEnv = "MOCKCAM_RTP_PORT"

// RTPPort is the first of the four UDP ports used for RTP/RTCP (unicast, then
// multicast), or 0 when UDP transport is disabled.
func RTPPort(s ServerConfig) int {
	port := s.RTPPort
	if port <= 0 {
		port = 8000
	}
	if v := os.Getenv(RTPPortEnv); v != "" {
		n, err := strconv.Atoi(v)
		if err != nil {
			return 0
		}
		port = n
	}
	if port <= 0 || port > 65532 || port%2 != 0 {
		return 0
	}
	return port
}
