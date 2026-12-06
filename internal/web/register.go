package web

import (
	"context"
	"crypto/rand"
	"database/sql"
	"errors"
	"fmt"
	"math/big"
	"net/http"
	"net/mail"
	"regexp"
	"strings"
	"time"

	"github.com/Xiean730829/System-Exam/internal/auth"
	"github.com/Xiean730829/System-Exam/internal/store"
)

var registrationUsername = regexp.MustCompile(`^[a-z0-9_-]{3,32}$`)
var registrationCode = regexp.MustCompile(`^[0-9]{6}$`)

func (s *Server) demoMode() bool {
	return s.config.Demo && s.config.Payments.Mode == "mock"
}

func (s *Server) registrationAvailable() bool {
	return s.config.Mail != nil || s.demoMode()
}

func (s *Server) registerPage(w http.ResponseWriter, r *http.Request) {
	if u, err := s.user(r); err == nil {
		http.Redirect(w, r, home(u.Role), http.StatusSeeOther)
		return
	}
	s.view(w, r, "register", Data{Title: "学生注册"}, 0)
}

func registrationEmail(value string) string {
	email := strings.ToLower(trim(value, 254))
	addr, err := mail.ParseAddress(email)
	if err != nil || addr.Address != email {
		return ""
	}
	return email
}

func (s *Server) registrationDigest(r *http.Request, email, code string) string {
	return auth.TokenHash("registration\n" + s.cookies.Read(r, "csrf") + "\n" + email + "\n" + code)
}

func (s *Server) registrationPost(w http.ResponseWriter, r *http.Request) bool {
	if !s.registrationAvailable() {
		s.fail(w, r, store.User{}, http.StatusServiceUnavailable, "邮箱注册暂不可用。")
		return false
	}
	if !s.cookies.Check(w, r) {
		s.fail(w, r, store.User{}, http.StatusForbidden, "页面令牌无效，请刷新后重试。")
		return false
	}
	return true
}

func (s *Server) sendRegistrationCode(w http.ResponseWriter, r *http.Request) {
	if !s.registrationPost(w, r) {
		return
	}
	now := time.Now()
	d := Data{Title: "学生注册", Email: registrationEmail(r.PostForm.Get("email"))}
	if d.Email == "" {
		d.Error = "请输入有效的邮箱地址。"
		s.view(w, r, "register", d, http.StatusBadRequest)
		return
	}
	if !s.limiter.Allow("registration-send-ip:"+s.clientIP(r), 10, 15*time.Minute, now) ||
		!s.limiter.Allow("registration-send-email:"+auth.TokenHash(d.Email), 5, 15*time.Minute, now) {
		d.Error = "发送次数过多，请稍后再试。"
		s.view(w, r, "register", d, http.StatusTooManyRequests)
		return
	}
	sender := s.config.Mail
	if sender != nil {
		select {
		case sender.slots <- struct{}{}:
			defer func() { <-sender.slots }()
		default:
			d.Error = "邮件服务繁忙，请稍后重试。"
			s.view(w, r, "register", d, http.StatusServiceUnavailable)
			return
		}
	}

	number, err := rand.Int(rand.Reader, big.NewInt(1000000))
	if err != nil {
		s.dbError(w, r, store.User{}, err)
		return
	}
	code := fmt.Sprintf("%06d", number.Int64())
	digest := s.registrationDigest(r, d.Email, code)
	err = s.config.Store.SaveRegistrationCode(r.Context(), d.Email, digest, now)
	if errors.Is(err, sql.ErrNoRows) {
		d.VerifyEmail = true
		d.Error = "请使用刚才收到的验证码，或等 60 秒后重新发送。"
		s.view(w, r, "register", d, http.StatusTooManyRequests)
		return
	}
	if err != nil {
		s.dbError(w, r, store.User{}, err)
		return
	}

	d.VerifyEmail = true
	if sender == nil {
		d.DemoCode = code
		s.view(w, r, "register", d, 0)
		return
	}
	message := "校园考务注册验证码：" + code + "\r\n有效期 10 分钟，请勿转发。"
	if err = sender.send(r.Context(), d.Email, "System Exam verification code", message); err != nil {
		ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
		defer cancel()
		if err := s.config.Store.DiscardRegistrationCode(ctx, d.Email, digest); err != nil {
			s.config.Logger.Warn("未发送的注册验证码清理失败")
		}
		s.config.Logger.Warn("注册验证码邮件发送失败")
		d.VerifyEmail = false
		d.Error = "验证码发送失败，请稍后重试。"
		s.view(w, r, "register", d, http.StatusServiceUnavailable)
		return
	}
	d.Message = "验证码已发送，请查收邮件。"
	s.view(w, r, "register", d, 0)
}

func (s *Server) register(w http.ResponseWriter, r *http.Request) {
	if !s.registrationPost(w, r) {
		return
	}
	now := time.Now()
	d := Data{Title: "学生注册", VerifyEmail: true,
		Email:       registrationEmail(r.PostForm.Get("email")),
		Username:    strings.ToLower(trim(r.PostForm.Get("username"), 32)),
		DisplayName: trim(r.PostForm.Get("name"), 90)}
	code, password := strings.TrimSpace(r.PostForm.Get("code")), r.PostForm.Get("password")
	if d.Email == "" {
		d.Error = "请先输入邮箱并获取验证码。"
		d.VerifyEmail = false
		s.view(w, r, "register", d, http.StatusBadRequest)
		return
	}
	if !s.limiter.Allow("registration-verify-ip:"+s.clientIP(r), 20, 10*time.Minute, now) {
		d.Error = "尝试次数过多，请稍后重试。"
		s.view(w, r, "register", d, http.StatusTooManyRequests)
		return
	}
	if !registrationCode.MatchString(code) || !registrationUsername.MatchString(d.Username) || d.Username == "admin" ||
		d.DisplayName == "" || !auth.PasswordOK(password) || password != r.PostForm.Get("confirm") {
		d.Error = "请检查验证码、姓名、登录名及两次密码。密码须为 12–128 字节。"
		s.view(w, r, "register", d, http.StatusBadRequest)
		return
	}
	if !s.takeSlot(w, r, store.User{}, s.authWork, "账号服务繁忙，请稍后重试。") {
		return
	}
	defer func() { <-s.authWork }()
	hash, err := auth.HashPassword(password)
	if err == nil {
		err = s.config.Store.RegisterStudent(r.Context(),
			store.User{Username: d.Username, Name: d.DisplayName, Email: d.Email, Password: hash}, s.registrationDigest(r, d.Email, code), time.Now())
	}
	switch {
	case errors.Is(err, store.ErrRegistrationCode):
		d.Error = "验证码无效、已过期或超过 5 次尝试。请检查验证码或重新获取。"
		s.view(w, r, "register", d, http.StatusBadRequest)
	case errors.Is(err, store.ErrConflict):
		d.Error = "登录名或邮箱已被使用。"
		s.view(w, r, "register", d, http.StatusConflict)
	case err != nil:
		s.dbError(w, r, store.User{}, err)
	default:
		http.Redirect(w, r, "/login?registered=1", http.StatusSeeOther)
	}
}
