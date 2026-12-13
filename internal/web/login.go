package web

import (
	"context"
	"database/sql"
	"errors"
	"net/http"
	"net/url"
	"path"
	"strconv"
	"strings"
	"time"

	"github.com/Xiean730829/System-Exam/internal/auth"
	"github.com/Xiean730829/System-Exam/internal/store"
)

func loginPath(role string) string {
	if role == "teacher" {
		return "/teacher/login"
	}
	return "/login"
}

func loginReturn(role, raw string) string {
	if len(raw) > 1000 || strings.Contains(raw, "#") {
		return ""
	}
	target, err := url.ParseRequestURI(raw)
	if err != nil || target.IsAbs() || target.Host != "" || target.RawPath != "" || target.EscapedPath() != target.Path ||
		target.Path != path.Clean(target.Path) || strings.ContainsAny(target.Path, "\\%") {
		return ""
	}
	parts := strings.Split(strings.TrimPrefix(target.Path, "/"), "/")
	allowed := false
	switch role {
	case "student":
		if len(parts) == 2 && parts[0] == "student" {
			switch parts[1] {
			case "exams", "registrations", "scores", "external", "contests":
				allowed = true
			}
		} else if len(parts) == 3 && parts[0] == "student" && parts[2] != "" {
			allowed = parts[1] == "exams" || parts[1] == "pay"
		} else if len(parts) == 4 && parts[0] == "student" && parts[2] != "" {
			allowed = parts[1] == "registrations" && parts[3] == "ticket" || parts[1] == "external" && (parts[3] == "signup" || parts[3] == "guide")
		}
	case "teacher":
		if len(parts) == 2 && parts[0] == "teacher" {
			switch parts[1] {
			case "exams", "registrations", "grades", "grade-review", "classes", "statistics":
				allowed = true
			}
		}
	}
	if !allowed {
		return ""
	}
	// Only retain display filters. Never copy tokens, receipts, export actions
	// or teacher name/student number searches into the login URL.
	var fields []string
	switch target.Path {
	case "/student/exams":
		fields = []string{"region", "venue", "month", "q", "page", "size", "all"}
	case "/student/scores":
		fields = []string{"exam"}
	case "/student/contests":
		fields = []string{"category", "scope", "q", "page"}
	case "/student/external":
		fields = []string{"category", "region", "q"}
	case "/teacher/exams":
		fields = []string{"page"}
	case "/teacher/classes", "/teacher/grades", "/teacher/registrations", "/teacher/statistics", "/teacher/grade-review":
		fields = []string{"exam", "class", "state", "page"}
	default:
		if parts[1] == "external" {
			fields = []string{"region"}
		}
	}
	incoming, err := url.ParseQuery(target.RawQuery)
	if err != nil {
		return ""
	}
	query := url.Values{}
	for _, key := range fields {
		if values := incoming[key]; len(values) == 1 && len(values[0]) <= 128 && !strings.ContainsAny(values[0], "\r\n\x00") {
			query.Set(key, values[0])
		}
	}
	target.RawQuery = query.Encode()
	target.ForceQuery = false
	return target.RequestURI()
}

func (s *Server) requireLogin(w http.ResponseWriter, r *http.Request, role string) {
	target := loginPath(role)
	query := url.Values{}
	if r.Method == http.MethodGet {
		if back := loginReturn(role, r.URL.RequestURI()); back != "" && back != home(role) {
			query.Set("next", back)
		}
	}
	if r.Method != http.MethodGet || (role != "" && s.cookies.Read(r, "session") != "") {
		query.Set("expired", "1")
	}
	if len(query) != 0 {
		target += "?" + query.Encode()
	}
	http.Redirect(w, r, target, http.StatusSeeOther)
}

func loginData(role, back string) Data {
	title := "学生登录"
	if role == "teacher" {
		title = "教师登录"
	}
	return Data{Title: title, LoginRole: role, LoginAction: loginPath(role), ReturnTo: back}
}

func (s *Server) loginPage(role string) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		back := loginReturn(role, r.URL.Query().Get("next"))
		u, err := s.user(r)
		if err == nil && u.Role == role {
			http.Redirect(w, r, firstTarget(back, home(role)), http.StatusSeeOther)
			return
		}
		if err != nil && !errors.Is(err, sql.ErrNoRows) {
			s.dbError(w, r, store.User{}, err)
			return
		}
		d := loginData(role, back)
		switch q := r.URL.Query(); {
		case q.Get("registered") == "1" && role == "student":
			d.Message = "学生账号已创建，请登录。"
		case q.Get("password") == "changed":
			d.Message = "密码已更新，请重新登录。"
		case q.Get("expired") == "1":
			d.Message = "登录状态已失效。请重新登录，再核对上一次操作的结果。"
		case u.ID != 0:
			d.Message = "登录此入口后，此浏览器会切换账号。"
		}
		s.view(w, r, "login", d, 0)
	}
}

func firstTarget(back, fallback string) string {
	if back == "" {
		return fallback
	}
	return back
}

func (s *Server) login(role string) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		if !s.cookies.Check(w, r) {
			s.fail(w, r, store.User{}, 403, "页面令牌无效，请刷新后重试。")
			return
		}
		name := strings.ToLower(strings.TrimSpace(r.PostForm.Get("username")))
		d := loginData(role, loginReturn(role, r.PostForm.Get("next")))
		d.Username = trim(name, 64)
		now := time.Now()

		if !s.loginSources.Allow(s.clientIP(r), now) {
			w.Header().Set("Retry-After", "1")
			d.Error = "尝试次数过多，请稍后重试。"
			s.view(w, r, "login", d, http.StatusTooManyRequests)
			return
		}
		if !s.takeSlot(w, r, store.User{}, s.authWork, "登录请求较多，请稍后重试。") {
			s.loginCapacityRejected.Add(1)
			s.config.Logger.Warn("登录密码计算容量不足", "count", s.loginCapacityRejected.Load())
			return
		}
		defer func() { <-s.authWork }()
		key, lease := auth.TokenHash(d.Username), auth.Token()
		wait, err := s.config.Store.ReserveLogin(r.Context(), key, lease, s.config.limitClock())
		if err != nil {
			if errors.Is(err, store.ErrLoginLimitCapacity) {
				s.loginCapacityRejected.Add(1)
				s.config.Logger.Warn("登录限流记录容量不足", "count", s.loginCapacityRejected.Load())
				w.Header().Set("Retry-After", "60")
				s.fail(w, r, store.User{}, http.StatusServiceUnavailable, "登录请求较多，请稍后重试。")
				return
			}
			s.dbError(w, r, store.User{}, err)
			return
		}
		if wait > 0 {
			w.Header().Set("Retry-After", strconv.FormatInt(wait, 10))
			d.Error = "尝试次数过多，请稍后重试。"
			s.view(w, r, "login", d, http.StatusTooManyRequests)
			return
		}
		finished := false
		defer func() {
			if !finished {
				cleanup, cancel := context.WithTimeout(context.Background(), 2*time.Second)
				defer cancel()
				_ = s.config.Store.CancelLogin(cleanup, key, lease)
			}
		}()

		user, err := s.config.Store.UserByUsername(r.Context(), d.Username)
		if err != nil && !errors.Is(err, sql.ErrNoRows) {
			s.dbError(w, r, store.User{}, err)
			return
		}
		hash := s.dummyHash
		if err == nil {
			hash = user.Password
		}
		password := r.PostForm.Get("password")
		valid := s.verifyAccountPassword(name, password, hash)
		if !valid || user.Role != role {
			// A disconnected client must not erase a completed failed check.
			settleCtx, settleCancel := context.WithTimeout(context.Background(), 2*time.Second)
			err = s.config.Store.FinishLogin(settleCtx, key, lease, false, s.config.limitClock())
			settleCancel()
			if err != nil {
				s.dbError(w, r, store.User{}, err)
				return
			}
			finished = true
			d.Error = "账号或密码错误，请确认使用对应的登录入口。"
			s.view(w, r, "login", d, http.StatusUnauthorized)
			return
		}
		if role == "teacher" {
			_, factorErr := s.config.Store.TOTPSecret(r.Context(), user.ID)
			if factorErr != nil && !errors.Is(factorErr, sql.ErrNoRows) {
				s.dbError(w, r, store.User{}, factorErr)
				return
			}
			if factorErr == nil {
				if len(s.config.TOTPKey) != 32 {
					s.fail(w, r, store.User{}, http.StatusServiceUnavailable, "动态口令暂不可用。")
					return
				}
				challenge := auth.Token()
				if err = s.config.Store.NewTOTPChallenge(r.Context(), user.ID, user.Password, auth.TokenHash(challenge), d.ReturnTo, time.Now()); err != nil {
					s.dbError(w, r, store.User{}, err)
					return
				}
				if err = s.config.Store.FinishLogin(r.Context(), key, lease, true, s.config.limitClock()); err != nil {
					s.dbError(w, r, store.User{}, err)
					return
				}
				finished = true
				if old := s.cookies.Read(r, "session"); old != "" {
					if err = s.config.Store.DeleteSession(r.Context(), auth.TokenHash(old)); err != nil {
						s.dbError(w, r, store.User{}, err)
						return
					}
				}
				s.cookies.Set(w, "session", "", -1)
				s.cookies.Set(w, "totp", challenge, 120)
				http.Redirect(w, r, "/teacher/totp", http.StatusSeeOther)
				return
			}
			if !s.config.Demo {
				s.fail(w, r, store.User{}, http.StatusForbidden, "教师账号尚未绑定动态口令，请联系管理员。")
				return
			}
		}
		lifetime := auth.SessionLifetime
		if role == "teacher" {
			lifetime = 2 * time.Hour
		}
		token, previous := auth.Token(), ""
		if old := s.cookies.Read(r, "session"); old != "" {
			previous = auth.TokenHash(old)
		}
		if err = s.config.Store.CreateSession(r.Context(), user.ID, user.Password, auth.TokenHash(token), previous, time.Now().Add(lifetime)); err != nil {
			s.dbError(w, r, store.User{}, err)
			return
		}
		if err = s.config.Store.FinishLogin(r.Context(), key, lease, true, s.config.limitClock()); err != nil {
			s.dbError(w, r, store.User{}, err)
			return
		}
		finished = true
		s.cookies.Set(w, "session", token, int(lifetime.Seconds()))
		s.cookies.Set(w, "csrf", auth.Token(), int(lifetime.Seconds()))
		http.Redirect(w, r, firstTarget(d.ReturnTo, home(role)), http.StatusSeeOther)
	}
}
