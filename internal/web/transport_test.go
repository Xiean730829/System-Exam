package web

import (
	"crypto/tls"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/Xiean730829/System-Exam/internal/auth"
)

func TestHTTPSAdmissionBehindProxy(t *testing.T) {
	for _, tc := range []struct {
		name, peer, host, path string
		proxy, tls             bool
		schemes                []string
		want                   int
	}{
		{"trusted local HTTPS", "127.0.0.1:1234", "exam.example", "/login", true, false, []string{"https"}, 204},
		{"TLS connection", "192.0.2.5:1234", "exam.example", "/login", false, true, nil, 204},
		{"plaintext", "127.0.0.1:1234", "exam.example", "/login", true, false, []string{"http"}, 400},
		{"unconfigured proxy", "127.0.0.1:1234", "exam.example", "/login", false, false, []string{"https"}, 400},
		{"untrusted peer", "192.0.2.5:1234", "exam.example", "/login", true, false, []string{"https"}, 400},
		{"ambiguous protocol", "127.0.0.1:1234", "exam.example", "/login", true, false, []string{"https", "http"}, 400},
		{"callback HTTPS", "[::1]:1234", "pay.example", "/payments/wechat/notify", true, false, []string{"https"}, 204},
		{"site host cannot receive separate callback", "[::1]:1234", "exam.example", "/payments/wechat/notify", true, false, []string{"https"}, 421},
		{"callback query rejected", "[::1]:1234", "pay.example", "/payments/wechat/notify?x=1", true, false, []string{"https"}, 400},
		{"callback encoding rejected", "[::1]:1234", "pay.example", "/payments/wechat/%6eotify", true, false, []string{"https"}, 400},
		{"callback host isolated", "[::1]:1234", "pay.example", "/login", true, false, []string{"https"}, 421},
	} {
		t.Run(tc.name, func(t *testing.T) {
			s := &Server{host: "exam.example", config: Config{TrustProxy: tc.proxy, NotifyHost: "pay.example"}, cookies: auth.Cookies{Secure: true}}
			r := httptest.NewRequest(http.MethodGet, "http://"+tc.host+tc.path, nil)
			r.RemoteAddr = tc.peer
			r.Header["X-Forwarded-Proto"] = tc.schemes
			if tc.tls {
				r.TLS = &tls.ConnectionState{}
			}
			w := httptest.NewRecorder()
			s.headers(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) { w.WriteHeader(204) })).ServeHTTP(w, r)
			if w.Code != tc.want || (tc.want == 204 && w.Header().Get("Strict-Transport-Security") == "") {
				t.Fatalf("status = %d, headers = %v", w.Code, w.Header())
			}
		})
	}
}

func TestDemoTransportConfiguration(t *testing.T) {
	for _, c := range []Config{
		{Origin: "http://exam.example"},
		{Origin: "https://exam.example", Demo: true},
		{Origin: "http://127.0.0.1:8080", Demo: true, TrustProxy: true},
	} {
		if _, err := New(c); err == nil {
			t.Fatalf("accepted unsafe configuration: %+v", c)
		}
	}
}
