package bootstrap

import (
	"errors"
	"net"
	"net/url"
	"strings"
)

// NormalizeServerURL validates and canonicalizes a direct-mode API server URL.
// The gateway proxies the URL host and drops any path, so paths, queries and
// userinfo are rejected rather than silently ignored.
func NormalizeServerURL(raw string) (string, error) {
	value := strings.TrimSpace(raw)
	if value == "" {
		return "", errors.New("API server URL is required")
	}
	parsed, err := url.Parse(value)
	if err != nil {
		return "", errors.New("API server URL is invalid")
	}
	if !strings.EqualFold(parsed.Scheme, "https") {
		return "", errors.New("API server URL must use https")
	}
	if parsed.Opaque != "" || parsed.Host == "" || parsed.Hostname() == "" {
		return "", errors.New("API server URL must include a host")
	}
	if parsed.User != nil {
		return "", errors.New("API server URL must not include userinfo")
	}
	if (parsed.Path != "" && parsed.Path != "/") || (parsed.RawPath != "" && parsed.RawPath != "/") {
		return "", errors.New("API server URL must not include a path")
	}
	if parsed.RawQuery != "" || parsed.ForceQuery || parsed.Fragment != "" {
		return "", errors.New("API server URL must not include a query or fragment")
	}
	return "https://" + parsed.Host, nil
}

// NormalizeTLSServerName validates the optional TLS server-name override. An
// empty value means the TLS client derives the name from the URL host.
func NormalizeTLSServerName(raw string) (string, error) {
	value := strings.TrimSpace(raw)
	if value == "" {
		return "", nil
	}
	if len(value) > 253 {
		return "", errors.New("TLS server name is too long")
	}
	for _, r := range value {
		if r <= 0x20 || r == 0x7f || r == '/' || r == '\\' || r == '@' || r == '?' || r == '#' {
			return "", errors.New("TLS server name contains invalid characters")
		}
	}
	if net.ParseIP(value) != nil {
		return value, nil
	}
	if strings.Contains(value, ":") {
		return "", errors.New("TLS server name must not include a port")
	}
	if strings.HasPrefix(value, ".") || strings.HasSuffix(value, ".") {
		return "", errors.New("TLS server name is invalid")
	}
	for _, label := range strings.Split(value, ".") {
		if label == "" || len(label) > 63 || strings.HasPrefix(label, "-") || strings.HasSuffix(label, "-") {
			return "", errors.New("TLS server name is invalid")
		}
		for _, r := range label {
			if !(r >= 'a' && r <= 'z' || r >= 'A' && r <= 'Z' || r >= '0' && r <= '9' || r == '-' || r == '_') {
				return "", errors.New("TLS server name contains invalid characters")
			}
		}
	}
	return value, nil
}
