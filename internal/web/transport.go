package web

import (
	"net"
	"net/http"
)

func (s *Server) proxyPeer(r *http.Request) bool {
	host, _, err := net.SplitHostPort(r.RemoteAddr)
	return s.config.TrustProxy && err == nil && net.ParseIP(host).IsLoopback()
}

func (s *Server) secureTransport(r *http.Request) bool {
	if r.TLS != nil {
		return true
	}
	values := r.Header.Values("X-Forwarded-Proto")
	return s.proxyPeer(r) && len(values) == 1 && values[0] == "https"
}

func (s *Server) clientIP(r *http.Request) string {
	host, _, err := net.SplitHostPort(r.RemoteAddr)
	if err != nil {
		return r.RemoteAddr
	}
	if s.proxyPeer(r) {
		// The loopback proxy replaces X-Real-IP with the single observed address.
		if values := r.Header.Values("X-Real-IP"); len(values) == 1 {
			if client := net.ParseIP(values[0]); client != nil {
				return client.String()
			}
		}
	}
	return host
}
