package urlguard

import "testing"

func TestOrigin(t *testing.T) {
	for _, tc := range []struct {
		raw string
		ok  bool
	}{
		{"http://127.0.0.1:8080", true}, {"https://exam.example", true}, {"https://[::1]:8443", true},
		{"https://example.com.", true}, {"https://example.com:", false}, {"https://example.com:65536", false},
		{"https://-bad.example", false}, {"https://example.com?", false}, {"https://example.com#", false},
		{"https://user@example.com", false}, {"https://example.com/", false}, {"https://example.com\\evil", false},
	} {
		_, ok := Origin(tc.raw)
		if ok != tc.ok {
			t.Errorf("Origin(%q) = %v", tc.raw, ok)
		}
	}
}
