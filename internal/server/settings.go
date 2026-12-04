package server

import (
	"crypto/rand"
	"encoding/json"
	"errors"
	"fmt"
	"net"
	"net/url"
	"strconv"
	"strings"

	"go.laravel.com/web"
)

const (
	schemaVersion         = "1"
	runtimeIDKey          = "runtime.id"
	schemaVersionKey      = "schema.version"
	runtimeSettingsKey    = "runtime.settings"
	defaultListenHost     = "127.0.0.1"
	defaultListenPort     = 8790
	databaseFile          = "wip-server.sqlite"
	lockFile              = "owner.lock"
	runtimeMigrationTable = "runtime_metadata"
)

type settings struct {
	ListenHost     string   `json:"listen_host"`
	ListenPort     int      `json:"listen_port"`
	ExternalScheme string   `json:"external_scheme"`
	ExternalHost   string   `json:"external_host"`
	TrustedProxies []string `json:"trusted_proxies"`
}

func defaultSettings() settings {
	return settings{
		ListenHost:     defaultListenHost,
		ListenPort:     defaultListenPort,
		ExternalScheme: "http",
		ExternalHost:   net.JoinHostPort(defaultListenHost, strconv.Itoa(defaultListenPort)),
	}
}

func (s settings) externalURL() string {
	return s.ExternalScheme + "://" + s.ExternalHost
}

func (s settings) listenAddress() string {
	return net.JoinHostPort(s.ListenHost, strconv.Itoa(s.ListenPort))
}

func validateSettings(s settings) error {
	if strings.TrimSpace(s.ListenHost) == "" {
		return errors.New("listen host is required")
	}
	if s.ListenPort < 1 || s.ListenPort > 65535 {
		return fmt.Errorf("listen port %d is outside 1-65535", s.ListenPort)
	}
	if s.ExternalScheme != "http" && s.ExternalScheme != "https" {
		return fmt.Errorf("external scheme %q is not http or https", s.ExternalScheme)
	}
	if strings.TrimSpace(s.ExternalHost) == "" || strings.ContainsAny(s.ExternalHost, "/?#@") {
		return fmt.Errorf("external host %q is not a host[:port] authority", s.ExternalHost)
	}
	if len(s.TrustedProxies) > 0 {
		if _, err := web.ParseProxies(s.TrustedProxies...); err != nil {
			return fmt.Errorf("trusted proxy configuration: %w", err)
		}
	}
	return nil
}

func parseExternalURL(raw string, s *settings) error {
	if raw == "" {
		return nil
	}
	u, err := url.Parse(raw)
	if err != nil || u == nil || u.Scheme == "" || u.Host == "" {
		return fmt.Errorf("external URL %q is not an absolute http or https URL", raw)
	}
	if u.User != nil || u.Path != "" && u.Path != "/" || u.RawQuery != "" || u.Fragment != "" {
		return fmt.Errorf("external URL %q must contain only scheme and authority", raw)
	}
	if u.Scheme != "http" && u.Scheme != "https" {
		return fmt.Errorf("external URL scheme %q is not http or https", u.Scheme)
	}
	s.ExternalScheme = u.Scheme
	s.ExternalHost = u.Host
	return nil
}

func encodeSettings(s settings) (string, error) {
	encoded, err := json.Marshal(s)
	if err != nil {
		return "", err
	}
	return string(encoded), nil
}

func decodeSettings(encoded string) (settings, error) {
	var s settings
	if err := json.Unmarshal([]byte(encoded), &s); err != nil {
		return s, fmt.Errorf("decode runtime settings: %w", err)
	}
	return s, validateSettings(s)
}

func newRuntimeID() (string, error) {
	var b [16]byte
	if _, err := rand.Read(b[:]); err != nil {
		return "", fmt.Errorf("generate runtime identity: %w", err)
	}
	b[6] = (b[6] & 0x0f) | 0x40
	b[8] = (b[8] & 0x3f) | 0x80
	return fmt.Sprintf("%08x-%04x-%04x-%04x-%012x", b[0:4], b[4:6], b[6:8], b[8:10], b[10:16]), nil
}

func validRuntimeID(value string) bool {
	if len(value) != 36 {
		return false
	}
	for i, c := range value {
		switch {
		case i == 8 || i == 13 || i == 18 || i == 23:
			if c != '-' {
				return false
			}
		case c >= '0' && c <= '9' || c >= 'a' && c <= 'f' || c >= 'A' && c <= 'F':
		default:
			return false
		}
	}
	return true
}
