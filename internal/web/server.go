package web

import (
	"bytes"
	"database/sql"
	"embed"
	"encoding/csv"
	"errors"
	"fmt"
	"html/template"
	"io/fs"
	"log/slog"
	"net"
	"net/http"
	"net/url"
	"regexp"
	"strconv"
	"strings"
	"time"

	"github.com/Xiean730829/System-Exam/internal/auth"
	"github.com/Xiean730829/System-Exam/internal/payment"
	"github.com/Xiean730829/System-Exam/internal/store"
)

//go:embed templates/*.html static/*
var assets embed.FS

var zone = time.FixedZone("Asia/Shanghai", 8*3600)
var studentNumber = regexp.MustCompile("^[0-9A-Za-z-]{3,24}$")

type Config struct {
	Origin, NotifyHost string
	Demo, TrustProxy   bool
	Store              *store.Store
	Payments           *payment.Service
	Mail               *Mailer
	Logger             *slog.Logger
}
type Server struct {
	config     Config
	cookies    auth.Cookies
	host       string
	template   map[string]*template.Template
	limiter    auth.Limiter
	dummyHash  string
	publishKey string
	authWork   chan struct{}
	bookings   chan struct{}
}
type Data struct {
	Title, View, CSRF, Message, Error, Region, Venue, Month, Search, ExamID, ClassID, ClassName, State string
	Previous, Next, Export                                                                             string
	Page, Pages, Count, Size                                                                           int
	Now                                                                                                int64
	Demo, Secure, Open, CanPublish, MockPayment                                                        bool
	User                                                                                               store.User
	Exam                                                                                               store.Exam
	Order                                                                                              store.Order
	Exams                                                                                              []store.Exam
	Regions, Venues                                                                                    []string
	Mine                                                                                               []store.Registration
	Result                                                                                             *store.GradeResult
	Classes                                                                                            []store.Class
	Entries                                                                                            []store.Entry
	Roster                                                                                             []store.ClassEntry
	Reports                                                                                            []store.ClassReport
	Summary                                                                                            store.ExamReport
	Outstanding                                                                                        int
	Token                                                                                              string
	OfficialExams                                                                                      []officialExam
	Official                                                                                           officialExam
	Destination, DestinationHost, DestinationLabel                                                     string
	Ticket                                                                                             *store.AdmissionTicket
	Progress                                                                                           map[string]store.ExamProgress
	CanEnroll                                                                                          bool
	GradeAudit                                                                                         []store.GradeEvent
	GradeRelease                                                                                       store.GradeRelease
	ReviewToken                                                                                        string
	Email, Username, DisplayName, DemoCode                                                             string
	RegistrationAvailable, VerifyEmail, RecoveryEnabled                                                bool
}
type action func(http.ResponseWriter, *http.Request, store.User)

func New(c Config) (http.Handler, error) {
	parsed, err := url.Parse(c.Origin)
	if err != nil || (parsed.Scheme != "http" && parsed.Scheme != "https") || parsed.Host == "" || parsed.User != nil ||
		parsed.Path != "" || parsed.RawQuery != "" || parsed.Fragment != "" {
		return nil, errors.New("EXAM_ORIGIN 必须为无路径的完整站点 Origin")
	}
	s := &Server{config: c, cookies: auth.Cookies{Secure: parsed.Scheme == "https", Origin: c.Origin}, host: parsed.Host, template: map[string]*template.Template{}, publishKey: auth.Token(), authWork: make(chan struct{}, 6), bookings: make(chan struct{}, 24)}
	s.dummyHash, err = auth.HashPassword(auth.Token())
	if err != nil {
		return nil, err
	}
	money := func(cents int) string { return fmt.Sprintf("%d.%02d", cents/100, cents%100) }
	base, err := template.New("layout.html").Funcs(template.FuncMap{
		"date":     func(t int64) string { return time.Unix(t, 0).In(zone).Format("01 月 02 日") },
		"dateTime": func(t int64) string { return time.Unix(t, 0).In(zone).Format("01-02 15:04") },
		"dateISO":  func(t int64) string { return time.Unix(t, 0).In(zone).Format("2006-01-02") },
		"day":      func(t int64) string { return time.Unix(t, 0).In(zone).Format("02") },
		"month":    func(t int64) string { return time.Unix(t, 0).In(zone).Format("01") },
		"clock":    func(t int64) string { return time.Unix(t, 0).In(zone).Format("15:04") },
		"money":    money,
		"status":   registrationStatus,
		"examStatus": func(e store.Exam, now int64) string {
			switch {
			case e.Closes <= now:
				return "已截止"
			case e.Opens > now:
				return "未开放"
			case e.Remaining <= 0:
				return "已满"
			default:
				return "可报名"
			}
		},
		"slots": func(size, length int) []int {
			if size <= length {
				return nil
			}
			return make([]int, size-length)
		},
		"lenRoster":  func(r store.ClassReport) int { return r.Size - r.Registered },
		"examTheme":  examThemeFor,
		"categories": func() []string { return []string{"语言", "计算机", "职业资格"} },
		"fullDate":   func(t int64) string { return time.Unix(t, 0).In(zone).Format("2006-01-02 15:04") },
	}).ParseFS(assets, "templates/layout.html")
	if err != nil {
		return nil, err
	}
	for _, page := range []string{"login", "register", "recovery", "exams", "exam", "mine", "pay", "scores", "external", "external-confirm", "ticket", "teacher", "grade-review", "account", "error"} {
		t, err := base.Clone()
		if err != nil {
			return nil, err
		}
		t, err = t.ParseFS(assets, "templates/"+page+".html")
		if err != nil {
			return nil, err
		}
		s.template[page] = t
	}
	mux := http.NewServeMux()
	static, err := fs.Sub(assets, "static")
	if err != nil {
		return nil, err
	}
	mux.Handle("GET /static/", http.StripPrefix("/static/", http.FileServerFS(static)))
	mux.HandleFunc("GET /{$}", s.root)
	mux.HandleFunc("GET /login", s.loginPage)
	mux.HandleFunc("POST /login", s.login)
	mux.HandleFunc("GET /register", s.registerPage)
	mux.HandleFunc("POST /register/code", s.sendRegistrationCode)
	mux.HandleFunc("POST /register", s.register)
	mux.HandleFunc("POST /logout", s.protect("", s.logout))
	mux.HandleFunc("GET /account", s.protect("", s.account))
	mux.HandleFunc("POST /account/password", s.protect("", s.changePassword))
	mux.HandleFunc("POST /account/sessions", s.protect("", s.clearOtherSessions))
	mux.HandleFunc("GET /recovery", s.recovery)
	mux.HandleFunc("POST /recovery", s.requestRecovery)
	mux.HandleFunc("GET /reset", s.resetPage)
	mux.HandleFunc("POST /reset", s.resetPassword)
	mux.HandleFunc("GET /student/exams", s.protect("student", s.exams))
	mux.HandleFunc("GET /student/exams/{exam}", s.protect("student", s.exam))
	mux.HandleFunc("POST /student/exams/{exam}/register", s.protect("student", s.enroll))
	mux.HandleFunc("GET /student/registrations", s.protect("student", s.mine))
	mux.HandleFunc("GET /student/registrations/{id}/ticket", s.protect("student", s.admissionTicket))
	mux.HandleFunc("GET /student/scores", s.protect("student", s.score))
	mux.HandleFunc("GET /student/external", s.protect("student", s.external))
	mux.HandleFunc("GET /student/external/{exam}/{action}", s.protect("student", s.officialDestination))
	mux.HandleFunc("GET /student/pay/{id}", s.protect("student", s.payPage))
	mux.HandleFunc("GET /student/pay/{id}/qr", s.protect("student", s.qr))
	mux.HandleFunc("GET /student/pay/{id}/status", s.protect("student", s.payStatus))
	mux.HandleFunc("POST /student/pay/{id}/open", s.protect("student", s.openPay))
	mux.HandleFunc("POST /student/pay/{id}/sync", s.protect("student", s.syncPay))
	if c.Payments.Mode == "mock" {
		mux.HandleFunc("POST /student/pay/{id}/mock", s.protect("student", s.mockPay))
	}
	if c.Payments.Gateway != nil {
		mux.HandleFunc("POST /payments/wechat/notify", s.notify)
	}
	mux.HandleFunc("GET /teacher/exams", s.protect("teacher", s.teacherExams))
	mux.HandleFunc("POST /teacher/exams", s.protect("teacher", s.createExam))
	mux.HandleFunc("GET /teacher/registrations", s.protect("teacher", s.teacherEntries))
	mux.HandleFunc("GET /teacher/grades", s.protect("teacher", s.teacherEntries))
	mux.HandleFunc("POST /teacher/grades", s.protect("teacher", s.saveGrade))
	mux.HandleFunc("GET /teacher/grade-review", s.protect("teacher", s.reviewGrades))
	mux.HandleFunc("POST /teacher/publish", s.protect("teacher", s.publish))
	mux.HandleFunc("GET /teacher/classes", s.protect("teacher", s.classes))
	mux.HandleFunc("POST /teacher/classes", s.protect("teacher", s.saveClass))
	mux.HandleFunc("POST /teacher/classes/members", s.protect("teacher", s.saveMembers))
	mux.HandleFunc("GET /teacher/statistics", s.protect("teacher", s.statistics))
	return s.headers(mux), nil
}

func (s *Server) headers(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Security-Policy", "default-src 'none'; script-src 'self'; style-src 'self'; img-src 'self'; connect-src 'self'; form-action 'self'; base-uri 'none'; frame-ancestors 'none'")
		w.Header().Set("X-Content-Type-Options", "nosniff")
		w.Header().Set("X-Frame-Options", "DENY")
		// Keep the origin on same-site form POSTs while omitting paths and reset tokens.
		w.Header().Set("Referrer-Policy", "strict-origin")
		w.Header().Set("Cache-Control", "no-store")
		if s.cookies.Secure || (r.URL.Path == "/payments/wechat/notify" && s.config.NotifyHost != "") {
			w.Header().Set("Strict-Transport-Security", "max-age=31536000")
		}
		if r.Host != s.host && !(r.URL.Path == "/payments/wechat/notify" && r.Host == s.config.NotifyHost) {
			http.Error(w, "站点地址不匹配", http.StatusMisdirectedRequest)
			return
		}
		next.ServeHTTP(w, r)
	})
}
func (s *Server) view(w http.ResponseWriter, r *http.Request, page string, d Data, status int) {
	d.CSRF = s.cookies.CSRF(w, r)
	d.Demo = s.demoMode()
	d.RegistrationAvailable = s.registrationAvailable()
	d.MockPayment = s.config.Payments.Mode == "mock"
	d.Secure = s.cookies.Secure
	if d.Now == 0 {
		d.Now = time.Now().Unix()
	}
	var body bytes.Buffer
	name := "layout"
	if page == "exams" && r.URL.Query().Get("fragment") == "1" {
		name = "exam-list"
	}
	if err := s.template[page].ExecuteTemplate(&body, name, d); err != nil {
		s.config.Logger.Error("渲染失败", "page", page, "error", err)
		http.Error(w, "页面渲染失败", 500)
		return
	}
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	if status != 0 {
		w.WriteHeader(status)
	}
	_, _ = body.WriteTo(w)
}
func (s *Server) fail(w http.ResponseWriter, r *http.Request, u store.User, status int, message string) {
	s.view(w, r, "error", Data{Title: "请求提示", User: u, Error: message}, status)
}
func (s *Server) dbError(w http.ResponseWriter, r *http.Request, u store.User, err error) {
	switch {
	case errors.Is(err, sql.ErrNoRows):
		s.fail(w, r, u, 404, "记录不存在或不在当前账号范围。")
	case errors.Is(err, store.ErrConflict):
		s.fail(w, r, u, 409, "数据已存在，请刷新查看。")
	case errors.Is(err, store.ErrExamScope):
		s.fail(w, r, u, http.StatusForbidden, "当前账号不在场次报名范围内，请联系负责老师。")
	case errors.Is(err, store.ErrUnavailable):
		s.fail(w, r, u, 409, "场次已满或当前不在报名时间内。")
	default:
		s.config.Logger.Error("业务处理失败", "error", err)
		s.fail(w, r, u, 500, "处理未完成，请稍后重试。")
	}
}
func (s *Server) user(r *http.Request) (store.User, error) {
	token := s.cookies.Read(r, "session")
	if token == "" {
		return store.User{}, sql.ErrNoRows
	}
	return s.config.Store.SessionUser(r.Context(), auth.TokenHash(token), time.Now())
}
func (s *Server) protect(role string, handler action) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		u, err := s.user(r)
		if errors.Is(err, sql.ErrNoRows) {
			http.Redirect(w, r, "/login", http.StatusSeeOther)
			return
		}
		if err != nil {
			s.dbError(w, r, u, err)
			return
		}
		if role != "" && u.Role != role {
			s.fail(w, r, u, 403, "当前角色无权访问此页面。")
			return
		}
		if r.Method == http.MethodPost && !s.cookies.Check(w, r) {
			s.fail(w, r, u, 403, "页面令牌无效，请刷新后重试。")
			return
		}
		handler(w, r, u)
	}
}
func (s *Server) root(w http.ResponseWriter, r *http.Request) {
	u, err := s.user(r)
	if errors.Is(err, sql.ErrNoRows) {
		http.Redirect(w, r, "/login", 303)
		return
	}
	if err != nil {
		s.dbError(w, r, u, err)
		return
	}
	http.Redirect(w, r, home(u.Role), 303)
}
func home(role string) string {
	if role == "teacher" {
		return "/teacher/exams"
	}
	return "/student/exams"
}
func (s *Server) loginPage(w http.ResponseWriter, r *http.Request) {
	if u, err := s.user(r); err == nil {
		http.Redirect(w, r, home(u.Role), 303)
		return
	}
	d := Data{Title: "登录"}
	if r.URL.Query().Get("registered") == "1" {
		d.Message = "学生账号已创建，请登录。"
	} else if r.URL.Query().Get("password") == "changed" {
		d.Message = "密码已更新，请重新登录。"
	}
	s.view(w, r, "login", d, 0)
}
func (s *Server) login(w http.ResponseWriter, r *http.Request) {
	if !s.cookies.Check(w, r) {
		s.fail(w, r, store.User{}, 403, "页面令牌无效，请刷新后重试。")
		return
	}
	name := strings.ToLower(strings.TrimSpace(r.PostForm.Get("username")))
	now := time.Now()
	if len(name) > 64 || !s.limiter.Allow("login-ip:"+s.clientIP(r), 30, 10*time.Minute, now) ||
		!s.limiter.Allow("login-user:"+name, 8, 10*time.Minute, now) {
		s.fail(w, r, store.User{}, 429, "尝试次数过多，请稍后重试。")
		return
	}
	if !s.takeSlot(w, r, store.User{}, s.authWork, "登录请求较多，请稍后重试。") {
		return
	}
	defer func() { <-s.authWork }()
	user, err := s.config.Store.UserByUsername(r.Context(), name)
	hash := s.dummyHash
	if err == nil {
		hash = user.Password
	}
	password := r.PostForm.Get("password")
	valid := s.verifyAccountPassword(name, password, hash)
	if err != nil || !valid {
		s.view(w, r, "login", Data{Title: "登录", Error: "账号或密码错误。"}, 401)
		return
	}
	token := auth.Token()
	if err = s.config.Store.CreateSession(r.Context(), user.ID, user.Password, auth.TokenHash(token), now.Add(auth.SessionLifetime)); err != nil {
		s.dbError(w, r, user, err)
		return
	}
	if old := s.cookies.Read(r, "session"); old != "" {
		_ = s.config.Store.DeleteSession(r.Context(), auth.TokenHash(old))
	}
	s.cookies.Set(w, "session", token, int(auth.SessionLifetime.Seconds()))
	s.cookies.Set(w, "csrf", auth.Token(), int(auth.SessionLifetime.Seconds()))
	http.Redirect(w, r, home(user.Role), 303)
}
func (s *Server) logout(w http.ResponseWriter, r *http.Request, u store.User) {
	if err := s.config.Store.DeleteSession(r.Context(), auth.TokenHash(s.cookies.Read(r, "session"))); err != nil {
		s.dbError(w, r, u, err)
		return
	}
	s.cookies.Set(w, "session", "", -1)
	s.cookies.Set(w, "csrf", "", -1)
	http.Redirect(w, r, "/login", 303)
}
func (s *Server) clientIP(r *http.Request) string {
	host, _, err := net.SplitHostPort(r.RemoteAddr)
	if err != nil {
		return r.RemoteAddr
	}
	if s.config.TrustProxy && net.ParseIP(host).IsLoopback() {
		// The loopback proxy must replace X-Real-IP with the single observed address.
		if values := r.Header.Values("X-Real-IP"); len(values) == 1 {
			if client := net.ParseIP(values[0]); client != nil {
				return client.String()
			}
		}
	}
	return host
}
func trim(v string, max int) string {
	v = strings.TrimSpace(v)
	if len(v) > max {
		return ""
	}
	return v
}
func number(v string, minValue, maxValue, fallback int) int {
	n, err := strconv.Atoi(v)
	if err != nil || n < minValue || n > maxValue {
		return fallback
	}
	return n
}
func pageLinks(r *http.Request, count, page, size int) (int, string, string) {
	pages := max(1, (count+size-1)/size)
	q := r.URL.Query()
	q.Del("fragment")
	link := func(p int) string { q.Set("page", strconv.Itoa(p)); return r.URL.Path + "?" + q.Encode() }
	var prev, next string
	if page > 1 {
		prev = link(page - 1)
	}
	if page < pages {
		next = link(page + 1)
	}
	return pages, prev, next
}
func registrationStatus(state string) string {
	switch state {
	case "confirmed":
		return "已缴费"
	case "pending":
		return "已报名待缴费"
	case "expired":
		return "报名已失效"
	default:
		return "未报名"
	}
}
func csvFile(w http.ResponseWriter, name string, header []string, rows [][]string) {
	w.Header().Set("Content-Type", "text/csv; charset=utf-8")
	w.Header().Set("Content-Disposition", "attachment; filename="+name)
	_, _ = w.Write([]byte{0xef, 0xbb, 0xbf})
	c := csv.NewWriter(w)
	c.UseCRLF = true
	_ = c.Write(header)
	for _, row := range rows {
		for i, value := range row {
			value = strings.NewReplacer("\r", " ", "\n", " ").Replace(value)
			normalized := strings.TrimSpace(value)
			if normalized != "" && strings.ContainsRune("=+-@＝＋－＠", []rune(normalized)[0]) || strings.HasPrefix(value, "\t") {
				value = "'" + value
			}
			row[i] = value
		}
		_ = c.Write(row)
	}
	c.Flush()
}
