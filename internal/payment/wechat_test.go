package payment

import (
	"bytes"
	"context"
	"crypto"
	"crypto/aes"
	"crypto/cipher"
	"crypto/rand"
	"crypto/rsa"
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"net/http/httptest"
	"strconv"
	"testing"
	"time"

	"github.com/wechatpay-apiv3/wechatpay-go/core/auth/verifiers"
	"github.com/wechatpay-apiv3/wechatpay-go/core/notify"
)

func TestVerifyNativeNotification(t *testing.T) {
	key, err := rsa.GenerateKey(rand.Reader, 2048)
	if err != nil {
		t.Fatal(err)
	}
	const keyID = "PUB_KEY_ID_TEST"
	const apiKey = "fixture-key-only-32-bytes-length"
	handler, err := notify.NewRSANotifyHandler(apiKey, verifiers.NewSHA256WithRSAPubkeyVerifier(keyID, key.PublicKey))
	if err != nil {
		t.Fatal(err)
	}
	wx := WeChat{notify: handler, config: WeChatConfig{MerchantID: "1000000001", AppID: "wx1234567890abcdef"}}
	block, err := aes.NewCipher([]byte(apiKey))
	if err != nil {
		t.Fatal(err)
	}
	gcm, err := cipher.NewGCM(block)
	if err != nil {
		t.Fatal(err)
	}
	now := time.Now().UTC()
	const order = "EXAM1234567890ABCDEF12345678"
	for _, test := range []struct {
		name, merchant   string
		signed, accepted bool
	}{
		{"signed", wx.config.MerchantID, true, true},
		{"different merchant", "1000000002", true, false},
		{"invalid signature", wx.config.MerchantID, false, false},
	} {
		t.Run(test.name, func(t *testing.T) {
			payload, err := json.Marshal(map[string]any{"appid": wx.config.AppID, "mchid": test.merchant, "out_trade_no": order,
				"trade_state": "SUCCESS", "trade_type": "NATIVE", "transaction_id": "fixture-transaction", "success_time": now.Format(time.RFC3339),
				"amount": map[string]any{"total": 1, "currency": "CNY"}})
			if err != nil {
				t.Fatal(err)
			}
			nonce := "fixture12345"
			seal := gcm.Seal(nil, []byte(nonce), payload, []byte("transaction"))
			body, err := json.Marshal(map[string]any{"id": "fixture-event", "event_type": "TRANSACTION.SUCCESS", "resource_type": "encrypt-resource",
				"resource": map[string]string{"algorithm": "AEAD_AES_256_GCM", "nonce": nonce, "associated_data": "transaction", "ciphertext": base64.StdEncoding.EncodeToString(seal)}})
			if err != nil {
				t.Fatal(err)
			}
			timestamp := strconv.FormatInt(now.Unix(), 10)
			hash := sha256.Sum256([]byte(timestamp + "\nfixture-header\n" + string(body) + "\n"))
			signature, err := rsa.SignPKCS1v15(rand.Reader, key, crypto.SHA256, hash[:])
			if err != nil {
				t.Fatal(err)
			}
			if !test.signed {
				signature[0] ^= 1
			}
			r := httptest.NewRequest("POST", "https://example.invalid/payments/wechat/notify", bytes.NewReader(body))
			r.Header.Set("Wechatpay-Timestamp", timestamp)
			r.Header.Set("Wechatpay-Nonce", "fixture-header")
			r.Header.Set("Wechatpay-Serial", keyID)
			r.Header.Set("Wechatpay-Signature", base64.StdEncoding.EncodeToString(signature))
			receipt, err := wx.Verify(context.Background(), r)
			if test.accepted {
				if err != nil || receipt.OrderID != order || receipt.Amount != 1 {
					t.Fatalf("有效通知验签失败: %+v %v", receipt, err)
				}
			} else if err == nil {
				t.Fatal("异常通知被接受")
			}
		})
	}
}
