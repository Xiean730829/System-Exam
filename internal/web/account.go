package web

import (
	"database/sql"
	"errors"
	"net/http"
	"time"

	"github.com/Xiean730829/System-Exam/internal/auth"
	"github.com/Xiean730829/System-Exam/internal/store"
)

func (s *Server) verifyAccountPassword(name, password, hash string) bool {
	if s.demoMode() && name == "admin" && password == auth.DemoAdminPassword {
		return auth.VerifyDemoAdminPassword(password, hash)
	}
	return auth.VerifyPassword(password, hash)
}

func (s *Server) account(w http.ResponseWriter, r *http.Request, u store.User) {
	d := Data{Title: "账号安全", User: u}
	if r.URL.Query().Get("sessions") == "cleared" {
		d.Message = "其他登录会话已退出。"
	}
	s.view(w, r, "account", d, 0)
}

func (s *Server) changePassword(w http.ResponseWriter, r *http.Request, u store.User) {
	now := time.Now()
	d := Data{Title: "账号安全", User: u}
	if !s.limiter.Allow("password-ip:"+s.clientIP(r), 15, 10*time.Minute, now) ||
		!s.limiter.Allow("password-user:"+u.Username, 5, 10*time.Minute, now) {
		d.Error = "尝试次数过多，请稍后再试。"
		s.view(w, r, "account", d, http.StatusTooManyRequests)
		return
	}
	current, password := r.PostForm.Get("current"), r.PostForm.Get("password")
	if !auth.PasswordOK(password) || password != r.PostForm.Get("confirm") || password == current {
		d.Error = "新密码须为 12–128 字节，与当前密码不同。请核对两次输入。"
		s.view(w, r, "account", d, http.StatusBadRequest)
		return
	}
	if !s.takeSlot(w, r, u, s.authWork, "账号服务繁忙，请稍后重试。") {
		return
	}
	defer func() { <-s.authWork }()
	if !s.verifyAccountPassword(u.Username, current, u.Password) {
		d.Error = "当前密码不正确。"
		s.view(w, r, "account", d, http.StatusBadRequest)
		return
	}
	hash, err := auth.HashPassword(password)
	if err == nil {
		err = s.config.Store.ChangePassword(r.Context(), u.ID, u.Password, hash)
	}
	if errors.Is(err, sql.ErrNoRows) {
		s.fail(w, r, u, http.StatusConflict, "账号密码已在其他会话更新，请重新登录。")
		return
	}
	if err != nil {
		s.dbError(w, r, u, err)
		return
	}
	s.cookies.Set(w, "session", "", -1)
	s.cookies.Set(w, "csrf", "", -1)
	http.Redirect(w, r, loginPath(u.Role)+"?password=changed", http.StatusSeeOther)
}

func (s *Server) clearOtherSessions(w http.ResponseWriter, r *http.Request, u store.User) {
	err := s.config.Store.DeleteOtherSessions(r.Context(), u.ID, auth.TokenHash(s.cookies.Read(r, "session")))
	if err != nil {
		s.dbError(w, r, u, err)
		return
	}
	http.Redirect(w, r, "/account?sessions=cleared", http.StatusSeeOther)
}
