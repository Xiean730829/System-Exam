package web

import (
	"context"
	"crypto/tls"
	"database/sql"
	"errors"
	"fmt"
	"net"
	"net/http"
	"net/mail"
	"net/smtp"
	"strings"
	"time"

	"github.com/Xiean730829/System-Exam/internal/auth"
	"github.com/Xiean730829/System-Exam/internal/store"
)

type Mailer struct {
	Address, Username, Password, From string
	slots                             chan struct{}
}

func NewMailer(address, user, password, from string) (*Mailer, error) {
	addressFrom, err := mail.ParseAddress(from)
	if err != nil || addressFrom.Address != from || strings.ContainsAny(from, "\r\n") {
		return nil, errors.New("SMTP 发件人须为完整邮箱地址")
	}
	if _, _, err := net.SplitHostPort(address); err != nil {
		return nil, errors.New("SMTP 地址须包含端口")
	}
	return &Mailer{address, user, password, from, make(chan struct{}, 2)}, nil
}
func (m *Mailer) send(ctx context.Context, to, subject, message string) error {
	recipient, err := mail.ParseAddress(to)
	if err != nil || recipient.Address != to || strings.ContainsAny(to, "\r\n") {
		return errors.New("收件地址无效")
	}
	host, port, _ := net.SplitHostPort(m.Address)
	tlsSettings := &tls.Config{MinVersion: tls.VersionTLS12, ServerName: host}
	dialer := &net.Dialer{Timeout: 5 * time.Second}
	var conn net.Conn
	if port == "465" {
		conn, err = (&tls.Dialer{NetDialer: dialer, Config: tlsSettings}).DialContext(ctx, "tcp", m.Address)
	} else {
		conn, err = dialer.DialContext(ctx, "tcp", m.Address)
	}
	if err != nil {
		return err
	}
	defer conn.Close()
	_ = conn.SetDeadline(time.Now().Add(10 * time.Second))
	client, err := smtp.NewClient(conn, host)
	if err != nil {
		return err
	}
	defer client.Close()
	if port != "465" {
		if err = client.StartTLS(tlsSettings); err != nil {
			return err
		}
	}
	if m.Username != "" {
		if err = client.Auth(smtp.PlainAuth("", m.Username, m.Password, host)); err != nil {
			return err
		}
	}
	if err = client.Mail(m.From); err != nil {
		return err
	}
	if err = client.Rcpt(to); err != nil {
		return err
	}
	body, err := client.Data()
	if err != nil {
		return err
	}
	if _, err = fmt.Fprintf(body, "From: %s\r\nTo: %s\r\nSubject: %s\r\nMIME-Version: 1.0\r\nContent-Type: text/plain; charset=UTF-8\r\nContent-Transfer-Encoding: 8bit\r\n\r\n%s\r\n", m.From, to, subject, message); err != nil {
		return err
	}
	if err = body.Close(); err != nil {
		return err
	}
	// DATA was accepted; a lost QUIT reply cannot undo the delivery.
	_ = client.Quit()
	return nil
}
func (s *Server) recovery(w http.ResponseWriter, r *http.Request) {
	s.view(w, r, "recovery", Data{Title: "账号找回", View: "recovery", RecoveryEnabled: s.config.Mail != nil}, 0)
}
func (s *Server) requestRecovery(w http.ResponseWriter, r *http.Request) {
	if !s.cookies.Check(w, r) {
		s.fail(w, r, store.User{}, 403, "页面令牌无效。")
		return
	}
	if s.config.Mail == nil {
		s.recovery(w, r)
		return
	}
	now := time.Now()
	email := strings.ToLower(trim(r.PostForm.Get("email"), 254))
	if !s.limiter.Allow("recover-ip:"+s.clientIP(r), 8, 15*time.Minute, now) {
		s.fail(w, r, store.User{}, 429, "请求频繁，请稍后重试。")
		return
	}
	if sender := s.config.Mail; sender != nil && email != "" && s.limiter.Allow("recover-email:"+auth.TokenHash(email), 3, 15*time.Minute, now) {
		select {
		case sender.slots <- struct{}{}:
			go func() {
				defer func() { <-sender.slots }()
				ctx, cancel := context.WithTimeout(context.Background(), 12*time.Second)
				defer cancel()
				u, err := s.config.Store.UserByEmail(ctx, email)
				if err != nil {
					return
				}
				token := auth.Token()
				hash := auth.TokenHash(token)
				issued := time.Now()
				if err = s.config.Store.SaveReset(ctx, u.ID, hash, issued, issued.Add(auth.ResetLifetime)); err != nil {
					return
				}
				message := "你的考务登录名：" + u.Username + "\r\n\r\n需要设置新密码时，请在 20 分钟内访问以下链接：\r\n" + s.config.Origin + "/reset#token=" + token
				if err = sender.send(ctx, u.Email, "System Exam account recovery", message); err != nil {
					cleanup, release := context.WithTimeout(context.Background(), 2*time.Second)
					defer release()
					_ = s.config.Store.RevokeResetToken(cleanup, hash)
					s.config.Logger.Warn("恢复邮件发送失败")
				}
			}()
		default:
		}
	}
	s.view(w, r, "recovery", Data{Title: "账号找回", View: "recovery", RecoveryEnabled: true, Message: "如果邮箱对应已开通的账号且邮件服务可用，将发送登录名和一次性重置链接。"}, 0)
}
func (s *Server) resetPage(w http.ResponseWriter, r *http.Request) {
	token := r.URL.Query().Get("token")
	if token != "" && !auth.ValidToken(token) {
		s.fail(w, r, store.User{}, 400, "重置链接无效。")
		return
	}
	s.view(w, r, "recovery", Data{Title: "设置新密码", View: "reset", Token: token}, 0)
}
func (s *Server) resetPassword(w http.ResponseWriter, r *http.Request) {
	if !s.cookies.Check(w, r) {
		s.fail(w, r, store.User{}, 403, "页面令牌无效。")
		return
	}
	now := time.Now()
	if !s.limiter.Allow("reset:"+s.clientIP(r), 8, 15*time.Minute, now) {
		s.fail(w, r, store.User{}, 429, "请求频繁，请稍后重试。")
		return
	}
	token, password := r.PostForm.Get("token"), r.PostForm.Get("password")
	if !auth.ValidToken(token) || !auth.PasswordOK(password) || password != r.PostForm.Get("confirm") {
		s.fail(w, r, store.User{}, 400, "链接或密码格式无效，两次密码须相同且长度为 12–128 字节。")
		return
	}
	if !s.takeSlot(w, r, store.User{}, s.authWork, "账号服务繁忙，请稍后重试。") {
		return
	}
	defer func() { <-s.authWork }()
	hash, err := auth.HashPassword(password)
	var role string
	if err == nil {
		role, err = s.config.Store.Reset(r.Context(), auth.TokenHash(token), hash, time.Now())
	}
	if errors.Is(err, sql.ErrNoRows) {
		s.fail(w, r, store.User{}, 400, "链接已使用或已失效。")
		return
	}
	if err != nil {
		s.dbError(w, r, store.User{}, err)
		return
	}
	s.cookies.Set(w, "session", "", -1)
	s.cookies.Set(w, "csrf", "", -1)
	http.Redirect(w, r, loginPath(role)+"?password=changed", http.StatusSeeOther)
}
