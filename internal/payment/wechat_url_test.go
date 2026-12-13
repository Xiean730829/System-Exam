package payment

import "testing"

func TestWeChatURLs(t *testing.T) {
	for _, tc := range []struct {
		raw string
		ok  bool
	}{
		{"https://pay.example/payments/wechat/notify", true},
		{"https://pay.example:8443/payments/wechat/notify", true},
		{"https://pay.example/payments/wechat/%6eotify", false},
		{"https://pay.example/payments/wechat/notify?", false},
		{"https://pay.example/payments/wechat/notify#", false},
		{"https://pay.example:99999/payments/wechat/notify", false},
	} {
		if got := validNotifyURL(tc.raw); got != tc.ok {
			t.Errorf("notify %q = %v", tc.raw, got)
		}
	}
	for _, tc := range []struct {
		raw string
		ok  bool
	}{
		{"weixin://wxpay/bizpayurl?pr=abc123", true},
		{"weixin://wxpay/bizpayurl", false},
		{"weixin://wxpay/bizpayurl?pr=", false},
		{"weixin://wxpay/bizpayurl?pr=abc&pr=2", false},
		{"weixin://wxpay/bizpayurl?pr=abc&next=other", false},
		{"weixin://evil.example/bizpayurl?pr=abc", false},
		{"weixin://user@wxpay/bizpayurl?pr=abc", false},
		{"weixin://wxpay/other?pr=abc", false},
		{"weixin://wxpay/bizpayurl?pr=abc#x", false},
	} {
		if got := ValidCodeURL(tc.raw); got != tc.ok {
			t.Errorf("code %q = %v", tc.raw, got)
		}
	}
}
