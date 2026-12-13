package web

import (
	"context"
	"io"
	"log/slog"
	"net/http"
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

func TestLoginNormalizesAndCountsOnlyFailures(t *testing.T) {
	ctx := context.Background()
	db, err := store.Open(ctx, filepath.Join(t.TempDir(), "login.db"), "mock")
	if err != nil {
		t.Fatal(err)
	}
	defer db.DB.Close()
	hash, err := auth.HashPassword("Password-long-2026!")
	if err != nil {
		t.Fatal(err)
	}
	if err = db.CreateUser(ctx, store.User{Username: "student", Name: "学生", Email: "test@example.invalid", StudentNo: "S01", Role: "student", Password: hash}); err != nil {
		t.Fatal(err)
	}
	// Password hashing under -race can take longer than the one-second cooldown.
	fixed := time.Now()
	srv := httptest.NewUnstartedServer(nil)
	origin := "http://" + srv.Listener.Addr().String()
	srv.Config.Handler, err = New(Config{limitClock: func() time.Time { return fixed }, Origin: origin, Store: db, Payments: &payment.Service{Store: db, Mode: "mock", MaxCents: 100000}, Logger: slog.New(slog.NewTextHandler(io.Discard, nil))})
	if err != nil {
		t.Fatal(err)
	}
	srv.Start()
	defer srv.Close()
	csrf := auth.Token()
	call := func(name, password string) int {
		form := url.Values{"username": {name}, "password": {password}, "csrf": {csrf}}
		req, _ := http.NewRequest("POST", srv.URL+"/login", strings.NewReader(form.Encode()))
		req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
		req.Header.Set("Origin", origin)
		req.AddCookie(&http.Cookie{Name: "exam_csrf", Value: csrf})
		client := &http.Client{Timeout: 5 * time.Second, CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}
		resp, err := client.Do(req)
		if err != nil {
			t.Fatal(err)
		}
		defer resp.Body.Close()
		io.Copy(io.Discard, resp.Body)
		return resp.StatusCode
	}
	for range 4 {
		if got := call(" STUDENT ", "wrong-password"); got != 401 {
			t.Fatalf("错误密码 %d", got)
		}
	}
	var failures int
	if err = db.QueryRowContext(ctx, "SELECT failures FROM login_attempts WHERE account_hash=?", auth.TokenHash("student")).Scan(&failures); err != nil || failures != 4 {
		t.Fatal(failures, err)
	}
	if got := call("student", "Password-long-2026!"); got != 303 {
		t.Fatalf("正确密码 %d", got)
	}
	var count int
	if err = db.QueryRowContext(ctx, "SELECT COUNT(*) FROM login_attempts WHERE account_hash=?", auth.TokenHash("student")).Scan(&count); err != nil || count != 0 {
		t.Fatal(count, err)
	}
	for range 5 {
		if got := call("Student", "wrong-password"); got != 401 {
			t.Fatalf("错误密码 %d", got)
		}
	}
	if got := call("student", "Password-long-2026!"); got != 429 {
		t.Fatalf("冷却期间 %d", got)
	}
}
