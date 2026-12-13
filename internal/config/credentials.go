package config

import (
	"crypto/rand"
	"os"
)

// Environment variables that seed the credentials of a new installation.
const (
	InitialUserEnv     = "MOCKCAM_USER"
	InitialPasswordEnv = "MOCKCAM_PASSWORD"
)

// FactoryPassword is the password of DefaultConfig. Installations that still
// use it are flagged in the dashboard.
const FactoryPassword = "admin1234"

// InitCredentials sets the credentials of a freshly created configuration from
// MOCKCAM_USER / MOCKCAM_PASSWORD. Without a password in the environment a
// random one is generated, so a new camera on a LAN never answers to a
// publicly known password. generated is that random password, or "".
func (m *Manager) InitCredentials() (user, generated string, err error) {
	srv := m.Get().Server
	if u := os.Getenv(InitialUserEnv); u != "" {
		srv.AuthUser = u
	}
	if p := os.Getenv(InitialPasswordEnv); p != "" {
		srv.AuthPass = p
	} else {
		// No look-alike characters: the password is typed from the console.
		const alphabet = "abcdefghijkmnpqrstuvwxyzABCDEFGHJKLMNPQRSTUVWXYZ23456789"
		buf := make([]byte, 16)
		if _, err := rand.Read(buf); err != nil {
			return "", "", err
		}
		for i := range buf {
			buf[i] = alphabet[int(buf[i])%len(alphabet)]
		}
		srv.AuthPass, generated = string(buf), string(buf)
	}
	return srv.AuthUser, generated, m.UpdateServerConfig(srv)
}
