package web

import (
	"context"
	"crypto/hmac"
	"crypto/sha1"
	"encoding/base32"
	"encoding/binary"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"net/http/cookiejar"
	"net/http/httptest"
	"net/url"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/Xiean730829/System-Exam/internal/auth"
	"github.com/Xiean730829/System-Exam/internal/payment"
	"github.com/Xiean730829/System-Exam/internal/store"
)

func testTOTP(secret string, now time.Time) string {
	b, _ := base32.StdEncoding.WithPadding(base32.NoPadding).DecodeString(secret)
	var counter [8]byte
	binary.BigEndian.PutUint64(counter[:], uint64(now.Unix()/30))
	h := hmac.New(sha1.New, b)
	h.Write(counter[:])
	sum := h.Sum(nil)
	i := sum[len(sum)-1] & 15
	return fmt.Sprintf("%06d", (binary.BigEndian.Uint32(sum[i:i+4])&0x7fffffff)%1000000)
}
func TestTeacherTOTPHTTP(t *testing.T) {
	ctx := context.Background()
	db, e := store.Open(ctx, filepath.Join(t.TempDir(), "test.db"), "mock")
	if e != nil {
		t.Fatal(e)
	}
	defer db.DB.Close()
	password := "Password-long-2026!"
	passwordHash, e := auth.HashPassword(password)
	if e != nil {
		t.Fatal(e)
	}
	if e = db.CreateUser(ctx, store.User{Username: "teacher", Name: "Teacher", Email: "t@example.invalid", Role: "teacher", Password: passwordHash}); e != nil {
		t.Fatal(e)
	}
	user, e := db.UserByUsername(ctx, "teacher")
	if e != nil {
		t.Fatal(e)
	}
	key := make([]byte, 32)
	secret, e := auth.NewTOTPSecret()
	if e != nil {
		t.Fatal(e)
	}
	encrypted, e := auth.EncryptTOTP(key, secret)
	if e != nil {
		t.Fatal(e)
	}
	if e = db.BindTOTP(ctx, user.ID, encrypted, -1); e != nil {
		t.Fatal(e)
	}
	// Password hashing under -race can take longer than the one-second cooldown.
	fixed := time.Now()
	srv := httptest.NewUnstartedServer(nil)
	origin := "http://" + srv.Listener.Addr().String()
	srv.Config.Handler, e = New(Config{limitClock: func() time.Time { return fixed }, Origin: origin, Store: db, TOTPKey: key, Payments: &payment.Service{Store: db, Mode: "mock", MaxCents: 100000}, Logger: slog.New(slog.NewTextHandler(io.Discard, nil))})
	if e != nil {
		t.Fatal(e)
	}
	srv.Start()
	defer srv.Close()
	jar, _ := cookiejar.New(nil)
	client := &http.Client{Jar: jar, Timeout: 5 * time.Second, CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}
	root, _ := url.Parse(origin)
	request := func(method, path string, form url.Values) *http.Response {
		t.Helper()
		var req *http.Request
		if method == "POST" {
			csrf := ""
			for _, c := range jar.Cookies(root) {
				if c.Name == "exam_csrf" {
					csrf = c.Value
				}
			}
			form.Set("csrf", csrf)
			req, e = http.NewRequest(method, origin+path, strings.NewReader(form.Encode()))
			req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
			req.Header.Set("Origin", origin)
		} else {
			req, e = http.NewRequest(method, origin+path, nil)
		}
		if e != nil {
			t.Fatal(e)
		}
		resp, e := client.Do(req)
		if e != nil {
			t.Fatal(e)
		}
		io.Copy(io.Discard, resp.Body)
		resp.Body.Close()
		return resp
	}
	get := func(path string) *http.Response { return request("GET", path, nil) }
	post := func(path string, v url.Values) *http.Response { return request("POST", path, v) }
	login := func() {
		t.Helper()
		get("/teacher/login")
		r := post("/teacher/login", url.Values{"username": {"teacher"}, "password": {password}})
		if r.StatusCode != 303 || r.Header.Get("Location") != "/teacher/totp" {
			t.Fatalf("password login: %d %s", r.StatusCode, r.Header.Get("Location"))
		}
	}
	login()
	if r := get("/teacher/exams"); r.StatusCode != 303 {
		t.Fatalf("challenge accessed teacher page: %d", r.StatusCode)
	}
	get("/teacher/totp")
	code := testTOTP(secret, time.Now())
	if r := post("/teacher/totp", url.Values{"code": {code}}); r.StatusCode != 303 || r.Header.Get("Location") == "/teacher/login?expired=1" {
		t.Fatalf("otp login %d %s", r.StatusCode, r.Header.Get("Location"))
	}
	if r := get("/teacher/exams"); r.StatusCode != 200 {
		t.Fatalf("authorized %d", r.StatusCode)
	}
	// A newly issued challenge cannot reuse the accepted time step.
	login()
	get("/teacher/totp")
	if r := post("/teacher/totp", url.Values{"code": {code}}); r.StatusCode != 401 {
		t.Fatalf("replay %d", r.StatusCode)
	}
	// An expired challenge cannot be completed.
	if _, e = db.ExecContext(ctx, "UPDATE teacher_challenges SET expires_at=0 WHERE user_id=?", user.ID); e != nil {
		t.Fatal(e)
	}
	if r := post("/teacher/totp", url.Values{"code": {code}}); r.StatusCode != 303 || r.Header.Get("Location") != "/teacher/login?expired=1" {
		t.Fatalf("expired %d", r.StatusCode)
	}
	// Password change revokes challenges; rebinding revokes both challenges and sessions.
	login()
	if e = db.ChangePassword(ctx, user.ID, passwordHash, passwordHash); e != nil {
		t.Fatal(e)
	}
	if r := post("/teacher/totp", url.Values{"code": {code}}); r.StatusCode != 303 || r.Header.Get("Location") != "/teacher/login?expired=1" {
		t.Fatalf("reset %d", r.StatusCode)
	}
	login()
	now := time.Now()
	if e = db.SaveReset(ctx, user.ID, "reset-hash", now, now.Add(time.Minute)); e != nil {
		t.Fatal(e)
	}
	if _, e = db.Reset(ctx, "reset-hash", passwordHash, now); e != nil {
		t.Fatal(e)
	}
	if r := post("/teacher/totp", url.Values{"code": {code}}); r.StatusCode != 303 || r.Header.Get("Location") != "/teacher/login?expired=1" {
		t.Fatalf("password reset %d", r.StatusCode)
	}
	login()
	if e = db.BindTOTP(ctx, user.ID, encrypted, -1); e != nil {
		t.Fatal(e)
	}
	if r := post("/teacher/totp", url.Values{"code": {code}}); r.StatusCode != 303 || r.Header.Get("Location") != "/teacher/login?expired=1" {
		t.Fatalf("rebind %d", r.StatusCode)
	}
	// Re-entering a correct password must not reset account-level OTP failures.
	for i := 0; i < 4; i++ {
		login()
		get("/teacher/totp")
		if r := post("/teacher/totp", url.Values{"code": {"nototp"}}); r.StatusCode != 401 {
			t.Fatalf("failure %d: %d", i, r.StatusCode)
		}
	}
	login()
	get("/teacher/totp")
	if r := post("/teacher/totp", url.Values{"code": {"nototp"}}); r.StatusCode != 429 {
		t.Fatalf("account cooldown: %d", r.StatusCode)
	}
}
