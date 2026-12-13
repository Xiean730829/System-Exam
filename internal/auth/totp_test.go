package auth

import (
	"testing"
	"time"
)

func TestTOTPAndEncryption(t *testing.T) {
	secret := "GEZDGNBVGY3TQOJQGEZDGNBVGY3TQOJQ"
	step, ok := TOTP(secret, "287082", time.Unix(59, 0))
	if !ok || step != 1 {
		t.Fatal(step, ok)
	}
	if _, ok = TOTP(secret, "287083", time.Unix(59, 0)); ok {
		t.Fatal("invalid code accepted")
	}
	key := make([]byte, 32)
	cipher, err := EncryptTOTP(key, secret)
	if err != nil {
		t.Fatal(err)
	}
	plain, err := DecryptTOTP(key, cipher)
	if err != nil || plain != secret {
		t.Fatal(err)
	}
	cipher[len(cipher)-1] ^= 1
	if _, err = DecryptTOTP(key, cipher); err == nil {
		t.Fatal("tampering accepted")
	}
}
