package auth

import (
	"crypto/aes"
	"crypto/cipher"
	"crypto/hmac"
	"crypto/rand"
	"crypto/sha1"
	"crypto/subtle"
	"encoding/base32"
	"encoding/binary"
	"errors"
	"fmt"
	"io"
	"strings"
	"time"
)

func NewTOTPSecret() (string, error) {
	b := make([]byte, 20)
	if _, e := io.ReadFull(rand.Reader, b); e != nil {
		return "", e
	}
	return base32.StdEncoding.WithPadding(base32.NoPadding).EncodeToString(b), nil
}
func TOTP(secret, code string, now time.Time) (int64, bool) {
	b, e := base32.StdEncoding.WithPadding(base32.NoPadding).DecodeString(strings.ToUpper(secret))
	if e != nil || len(b) < 20 || len(code) != 6 {
		return 0, false
	}
	for _, c := range code {
		if c < '0' || c > '9' {
			return 0, false
		}
	}
	step := now.Unix() / 30
	for _, n := range []int64{step - 1, step, step + 1} {
		var ctr [8]byte
		binary.BigEndian.PutUint64(ctr[:], uint64(n))
		mac := hmac.New(sha1.New, b)
		mac.Write(ctr[:])
		sum := mac.Sum(nil)
		i := sum[len(sum)-1] & 15
		v := (binary.BigEndian.Uint32(sum[i:i+4]) & 0x7fffffff) % 1000000
		expected := fmt.Sprintf("%06d", v)
		if subtle.ConstantTimeCompare([]byte(expected), []byte(code)) == 1 {
			return n, true
		}
	}
	return 0, false
}
func EncryptTOTP(key []byte, secret string) ([]byte, error) {
	block, e := aes.NewCipher(key)
	if e != nil {
		return nil, e
	}
	g, e := cipher.NewGCM(block)
	if e != nil {
		return nil, e
	}
	nonce := make([]byte, g.NonceSize())
	if _, e = io.ReadFull(rand.Reader, nonce); e != nil {
		return nil, e
	}
	return g.Seal(nonce, nonce, []byte(secret), nil), nil
}
func DecryptTOTP(key, data []byte) (string, error) {
	block, e := aes.NewCipher(key)
	if e != nil {
		return "", e
	}
	g, e := cipher.NewGCM(block)
	if e != nil {
		return "", e
	}
	if len(data) < g.NonceSize() {
		return "", errors.New("invalid ciphertext")
	}
	b, e := g.Open(nil, data[:g.NonceSize()], data[g.NonceSize():], nil)
	return string(b), e
}
