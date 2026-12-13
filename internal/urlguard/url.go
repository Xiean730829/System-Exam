// Package urlguard validates URL authorities shared by configuration and web links.
package urlguard

import (
	"net"
	"net/url"
	"strconv"
	"strings"
)

// Authority accepts DNS names and IP literals, with an optional valid TCP port.
func Authority(u *url.URL) bool {
	if u == nil || u.Host == "" || u.User != nil || u.Opaque != "" {
		return false
	}
	host := u.Hostname()
	if host == "" {
		return false
	}
	if strings.Contains(u.Host, "%") {
		return false
	}
	if strings.Contains(u.Host, ":") {
		// IPv6 must be bracketed, and an explicitly supplied port must be nonempty.
		if strings.HasPrefix(u.Host, "[") {
			end := strings.IndexByte(u.Host, ']')
			if end < 0 || net.ParseIP(host) == nil || (len(u.Host) > end+1 && !strings.HasPrefix(u.Host[end+1:], ":")) {
				return false
			}
			if len(u.Host) > end+1 && u.Port() == "" {
				return false
			}
		} else if strings.Count(u.Host, ":") != 1 || u.Port() == "" {
			return false
		}
	}
	if port := u.Port(); port != "" {
		n, err := strconv.Atoi(port)
		if err != nil || n < 1 || n > 65535 {
			return false
		}
	}
	if net.ParseIP(host) != nil {
		return true
	}
	if len(host) > 253 {
		return false
	}
	for _, label := range strings.Split(strings.TrimSuffix(host, "."), ".") {
		if len(label) == 0 || len(label) > 63 || label[0] == '-' || label[len(label)-1] == '-' {
			return false
		}
		for _, ch := range label {
			if !(ch >= 'a' && ch <= 'z' || ch >= 'A' && ch <= 'Z' || ch >= '0' && ch <= '9' || ch == '-') {
				return false
			}
		}
	}
	return true
}

func Origin(raw string) (*url.URL, bool) {
	u, err := url.Parse(raw)
	if err != nil || !Authority(u) || (u.Scheme != "http" && u.Scheme != "https") || u.Path != "" || u.RawQuery != "" || u.ForceQuery || strings.Contains(raw, "#") {
		return nil, false
	}
	return u, true
}
