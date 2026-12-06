package web

import (
	"net/http/httptest"
	"testing"
)

func TestOnlyConfiguredLoopbackProxySuppliesClientAddress(t *testing.T) {
	r := httptest.NewRequest("GET", "/", nil)
	r.Header.Set("X-Real-IP", "203.0.113.7")
	r.RemoteAddr = "127.0.0.1:6123"
	s := &Server{}
	if got := s.clientIP(r); got != "127.0.0.1" {
		t.Fatalf("unexpected trust in unconfigured proxy: %s", got)
	}
	s.config.TrustProxy = true
	if got := s.clientIP(r); got != "203.0.113.7" {
		t.Fatalf("loopback proxy lost observed address: %s", got)
	}
	r.Header.Add("X-Real-IP", "203.0.113.8")
	if got := s.clientIP(r); got != "127.0.0.1" {
		t.Fatalf("ambiguous address was trusted: %s", got)
	}
	r.Header.Set("X-Real-IP", "203.0.113.7")
	r.RemoteAddr = "192.0.2.1:6123"
	if got := s.clientIP(r); got != "192.0.2.1" {
		t.Fatalf("external peer can supply its own limit key: %s", got)
	}
}
