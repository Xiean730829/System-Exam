package web

import (
	"context"
	"database/sql"
	"errors"
	"github.com/Xiean730829/System-Exam/internal/auth"
	"github.com/Xiean730829/System-Exam/internal/store"
	"net/http"
	"strconv"
	"time"
)

func (s *Server) totpPage(w http.ResponseWriter, r *http.Request) {
	token := s.cookies.Read(r, "totp")
	if _, _, _, e := s.config.Store.Challenge(r.Context(), auth.TokenHash(token), time.Now()); token == "" || e != nil {
		http.Redirect(w, r, "/teacher/login?expired=1", http.StatusSeeOther)
		return
	}
	s.view(w, r, "totp", Data{Title: "教师动态口令"}, 0)
}
func (s *Server) totpLogin(w http.ResponseWriter, r *http.Request) {
	if !s.cookies.Check(w, r) {
		s.fail(w, r, store.User{}, 403, "页面令牌无效，请刷新后重试。")
		return
	}
	raw := s.cookies.Read(r, "totp")
	hash := auth.TokenHash(raw)
	now := time.Now()
	id, _, _, e := s.config.Store.Challenge(r.Context(), hash, now)
	if raw == "" || errors.Is(e, sql.ErrNoRows) {
		http.Redirect(w, r, "/teacher/login?expired=1", http.StatusSeeOther)
		return
	}
	if e != nil {
		s.dbError(w, r, store.User{}, e)
		return
	}
	key, lease := auth.TokenHash("totp:"+strconv.FormatInt(id, 10)), auth.Token()
	wait, e := s.config.Store.ReserveLogin(r.Context(), key, lease, s.config.limitClock())
	if e != nil {
		s.fail(w, r, store.User{}, http.StatusServiceUnavailable, "动态口令服务繁忙，请稍后重试。")
		return
	}
	if wait > 0 {
		w.Header().Set("Retry-After", strconv.FormatInt(wait, 10))
		s.fail(w, r, store.User{}, http.StatusTooManyRequests, "尝试次数过多，请稍后重试。")
		return
	}
	finished := false
	defer func() {
		if !finished {
			ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
			defer cancel()
			_ = s.config.Store.CancelLogin(ctx, key, lease)
		}
	}()
	id, encrypted, back, e := s.config.Store.ClaimChallenge(r.Context(), hash, now)
	if errors.Is(e, sql.ErrNoRows) {
		http.Redirect(w, r, "/teacher/login?expired=1", http.StatusSeeOther)
		return
	}
	if e != nil {
		s.dbError(w, r, store.User{}, e)
		return
	}
	settle := func(success bool) bool {
		ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
		defer cancel()
		err := s.config.Store.FinishLogin(ctx, key, lease, success, s.config.limitClock())
		if err != nil {
			s.dbError(w, r, store.User{}, err)
			return false
		}
		finished = true
		return true
	}
	secret, e := auth.DecryptTOTP(s.config.TOTPKey, encrypted)
	if e != nil {
		s.fail(w, r, store.User{}, 503, "动态口令暂不可用。")
		return
	}
	step, ok := auth.TOTP(secret, r.PostForm.Get("code"), now)
	if !ok {
		if !settle(false) {
			return
		}
		s.view(w, r, "totp", Data{Title: "教师动态口令", Error: "口令无效或已使用，请重试。"}, http.StatusUnauthorized)
		return
	}
	token := auth.Token()
	previous := ""
	if old := s.cookies.Read(r, "session"); old != "" {
		previous = auth.TokenHash(old)
	}
	e = s.config.Store.CompleteChallenge(r.Context(), hash, id, step, auth.TokenHash(token), previous, now)
	if errors.Is(e, sql.ErrNoRows) {
		if !settle(false) {
			return
		}
		s.view(w, r, "totp", Data{Title: "教师动态口令", Error: "口令无效或已使用，请重试。"}, http.StatusUnauthorized)
		return
	}
	if e != nil {
		s.dbError(w, r, store.User{}, e)
		return
	}
	if !settle(true) {
		return
	}
	s.cookies.Set(w, "totp", "", -1)
	s.cookies.Set(w, "session", token, 7200)
	s.cookies.Set(w, "csrf", auth.Token(), 7200)
	http.Redirect(w, r, firstTarget(loginReturn("teacher", back), home("teacher")), http.StatusSeeOther)
}
