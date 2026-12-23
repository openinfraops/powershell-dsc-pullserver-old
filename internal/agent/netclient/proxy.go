package netclient

import (
	"net"
	"net/http"
	"net/url"
	"strings"
)

// proxyFunc builds a proxy function from the config. An empty URL means "no
// proxy". Bypass entries may be exact hostnames, `*`-wildcards, or the special
// `<local>` token that bypasses loopback/no-dot hostnames. VERIFY(WP3): whether
// the LCM honours `<local>` and wildcards the same way.
func proxyFunc(rawURL string, bypass []string) func(*http.Request) (*url.URL, error) {
	if rawURL == "" {
		return nil
	}
	u, err := url.Parse(rawURL)
	if err != nil {
		// Config validation should have caught this; return no proxy rather
		// than route traffic through a malformed URL.
		return nil
	}
	return func(req *http.Request) (*url.URL, error) {
		if bypassHost(req.URL.Hostname(), bypass) {
			return nil, nil
		}
		return u, nil
	}
}

func bypassHost(host string, bypass []string) bool {
	for _, b := range bypass {
		switch b {
		case "<local>":
			if isLocal(host) {
				return true
			}
		default:
			if wildcardMatch(host, b) {
				return true
			}
		}
	}
	return false
}

func isLocal(host string) bool {
	if host == "localhost" {
		return true
	}
	if ip := net.ParseIP(host); ip != nil {
		return ip.IsLoopback()
	}
	return !strings.Contains(host, ".")
}

// wildcardMatch matches host against a pattern that may start with `*` (e.g.
// "*.example.com"); otherwise it does an exact, case-insensitive match.
func wildcardMatch(host, pattern string) bool {
	host = strings.ToLower(host)
	pattern = strings.ToLower(pattern)
	if strings.HasPrefix(pattern, "*") {
		return strings.HasSuffix(host, strings.TrimPrefix(pattern, "*"))
	}
	return host == pattern
}
