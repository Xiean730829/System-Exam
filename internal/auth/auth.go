package auth

import (
	"crypto/pbkdf2"
	"crypto/rand"
	"crypto/sha256"
	"crypto/subtle"
	"encoding/base64"
	"encoding/hex"
	"errors"
	"net/http"
	"strconv"
	"strings"
	"sync"
	"time"
)

const iterations = 600000
const SessionLifetime = 12 * time.Hour
const ResetLifetime = 20 * time.Minute
const DemoAdminPassword = "admin123"

func PasswordOK(password string) bool { return len(password) >= 12 && len(password) <= 128 }
func HashPassword(password string) (string, error) {
	if !PasswordOK(password) {
		return "", errors.New("密码须为 12–128 字节")
	}
	return hashPassword(password)
}
func HashDemoAdminPassword() (string, error) { return hashPassword(DemoAdminPassword) }
func hashPassword(password string) (string, error) {
	var salt [16]byte
	rand.Read(salt[:])
	key, err := pbkdf2.Key(sha256.New, password, salt[:], iterations, 32)
	if err != nil {
		return "", err
	}
	return "pbkdf2-sha256$" + strconv.Itoa(iterations) + "$" + hex.EncodeToString(salt[:]) + "$" + hex.EncodeToString(key), nil
}
func VerifyPassword(password, hash string) bool {
	return PasswordOK(password) && verifyPassword(password, hash)
}
func VerifyDemoAdminPassword(password, hash string) bool {
	return password == DemoAdminPassword && verifyPassword(password, hash)
}
func verifyPassword(password, hash string) bool {
	chunks := strings.Split(hash, "$")
	if len(chunks) != 4 || chunks[0] != "pbkdf2-sha256" || chunks[1] != strconv.Itoa(iterations) {
		return false
	}
	salt, e1 := hex.DecodeString(chunks[2])
	expected, e2 := hex.DecodeString(chunks[3])
	if e1 != nil || e2 != nil || len(salt) != 16 || len(expected) != 32 {
		return false
	}
	key, err := pbkdf2.Key(sha256.New, password, salt, iterations, 32)
	return err == nil && subtle.ConstantTimeCompare(expected, key) == 1
}
func Token() string {
	var bytes [32]byte
	rand.Read(bytes[:])
	return base64.RawURLEncoding.EncodeToString(bytes[:])
}
func TokenHash(v string) string { data := sha256.Sum256([]byte(v)); return hex.EncodeToString(data[:]) }
func ValidToken(v string) bool {
	data, err := base64.RawURLEncoding.Strict().DecodeString(v)
	return err == nil && len(data) == 32
}

type Cookies struct {
	Secure bool
	Origin string
}

func (c Cookies) name(v string) string {
	if c.Secure {
		return "__Host-exam_" + v
	}
	return "exam_" + v
}
func (c Cookies) Read(r *http.Request, name string) string {
	cookie, err := r.Cookie(c.name(name))
	if err == nil && ValidToken(cookie.Value) {
		return cookie.Value
	}
	return ""
}
func (c Cookies) Set(w http.ResponseWriter, name, value string, age int) {
	http.SetCookie(w, &http.Cookie{Name: c.name(name), Value: value, Path: "/", Secure: c.Secure, HttpOnly: true, SameSite: http.SameSiteLaxMode, MaxAge: age})
}
func (c Cookies) CSRF(w http.ResponseWriter, r *http.Request) string {
	token := c.Read(r, "csrf")
	if token == "" {
		token = Token()
		c.Set(w, "csrf", token, int(SessionLifetime.Seconds()))
	}
	return token
}
func (c Cookies) Check(w http.ResponseWriter, r *http.Request) bool {
	if origins := r.Header.Values("Origin"); len(origins) > 1 || (len(origins) == 1 && origins[0] != c.Origin) {
		return false
	}
	if site := r.Header.Get("Sec-Fetch-Site"); site == "cross-site" || site == "same-site" {
		return false
	}
	r.Body = http.MaxBytesReader(w, r.Body, 64<<10)
	if err := r.ParseForm(); err != nil {
		return false
	}
	got := r.PostForm.Get("csrf")
	expected := c.Read(r, "csrf")
	return expected != "" && ValidToken(got) && subtle.ConstantTimeCompare([]byte(got), []byte(expected)) == 1
}

type rate struct {
	n       int
	expires time.Time
}
type Limiter struct {
	mu      sync.Mutex
	buckets map[string]rate
	sweep   time.Time
}

func (l *Limiter) Allow(key string, limit int, window time.Duration, now time.Time) bool {
	l.mu.Lock()
	defer l.mu.Unlock()
	if l.buckets == nil {
		l.buckets = make(map[string]rate)
	}
	if now.After(l.sweep) {
		for key, b := range l.buckets {
			if !now.Before(b.expires) {
				delete(l.buckets, key)
			}
		}
		l.sweep = now.Add(time.Minute)
	}
	bucket, seen := l.buckets[key]
	if !seen && len(l.buckets) >= 4096 {
		return false
	}
	if !now.Before(bucket.expires) {
		bucket = rate{expires: now.Add(window)}
	}
	if bucket.n >= limit {
		return false
	}
	bucket.n++
	l.buckets[key] = bucket
	return true
}

// TokenBucket permits short bursts while bounding sustained requests per source.
type tokenBucket struct {
	tokens  float64
	updated time.Time
}
type BurstLimiter struct {
	mu      sync.Mutex
	buckets map[string]tokenBucket
}

func (l *BurstLimiter) Allow(key string, now time.Time) bool {
	l.mu.Lock()
	defer l.mu.Unlock()
	if l.buckets == nil {
		l.buckets = make(map[string]tokenBucket)
	}
	for k, v := range l.buckets {
		if now.Sub(v.updated) >= 10*time.Minute {
			delete(l.buckets, k)
		}
	}
	b, exists := l.buckets[key]
	if !exists {
		if len(l.buckets) >= 4096 {
			return false
		}
		b = tokenBucket{tokens: 60, updated: now}
	}
	elapsed := now.Sub(b.updated).Seconds()
	if elapsed < 0 {
		elapsed = 0
	}
	b.tokens = min(60, b.tokens+elapsed*2)
	b.updated = now
	if b.tokens < 1 {
		l.buckets[key] = b
		return false
	}
	b.tokens--
	l.buckets[key] = b
	return true
}
