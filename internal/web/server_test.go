package web

import (
	"context"
	"io"
	"log/slog"
	"net/http"
	"net/http/cookiejar"
	"net/http/httptest"
	"net/url"
	"path/filepath"
	"regexp"
	"strings"
	"testing"
	"time"

	"github.com/Xiean730829/System-Exam/internal/auth"
	"github.com/Xiean730829/System-Exam/internal/payment"
	"github.com/Xiean730829/System-Exam/internal/store"
)

func TestPrivateEnrollmentFlow(t *testing.T) {
	ctx := context.Background()
	db, err := store.Open(ctx, filepath.Join(t.TempDir(), "test.db"), "mock")
	if err != nil {
		t.Fatal(err)
	}
	defer db.DB.Close()
	hash, err := auth.HashPassword("Classroom-demo-2026!")
	if err != nil {
		t.Fatal(err)
	}
	adminHash, err := auth.HashDemoAdminPassword()
	if err != nil {
		t.Fatal(err)
	}
	if err = db.SeedDemo(ctx, hash, adminHash, time.Now()); err != nil {
		t.Fatal(err)
	}
	server := httptest.NewUnstartedServer(nil)
	origin := "http://" + server.Listener.Addr().String()
	server.Config.Handler, err = New(Config{Origin: origin, Demo: true, Store: db, Payments: &payment.Service{Store: db, Mode: "mock", MaxCents: 100000}, Logger: slog.New(slog.NewTextHandler(io.Discard, nil))})
	if err != nil {
		t.Fatal(err)
	}
	server.Start()
	defer server.Close()
	client := func() *http.Client {
		jar, _ := cookiejar.New(nil)
		return &http.Client{Jar: jar, CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }, Timeout: 5 * time.Second}
	}
	type response struct {
		status                  int
		body, location, content string
	}
	req := func(c *http.Client, path string, form url.Values) response {
		t.Helper()
		method := http.MethodGet
		var body io.Reader
		if form != nil {
			method = http.MethodPost
			body = strings.NewReader(form.Encode())
		}
		r, err := http.NewRequest(method, server.URL+path, body)
		if err != nil {
			t.Fatal(err)
		}
		if form != nil {
			r.Header.Set("Content-Type", "application/x-www-form-urlencoded")
			r.Header.Set("Origin", origin)
		}
		res, err := c.Do(r)
		if err != nil {
			t.Fatal(err)
		}
		defer res.Body.Close()
		data, err := io.ReadAll(res.Body)
		if err != nil {
			t.Fatal(err)
		}
		if res.Header.Get("Cache-Control") != "no-store" || res.Header.Get("Content-Security-Policy") == "" || res.Header.Get("Referrer-Policy") != "strict-origin" {
			t.Fatal("缺少安全响应头")
		}
		return response{res.StatusCode, string(data), res.Header.Get("Location"), res.Header.Get("Content-Type")}
	}
	csrf := func(r response) string {
		m := regexp.MustCompile("name=\"csrf\" value=\"([A-Za-z0-9_-]+)\"").FindStringSubmatch(r.body)
		if len(m) != 2 {
			t.Fatalf("表单未渲染: %d %s", r.status, r.body)
		}
		return m[1]
	}
	login := func(c *http.Client, name, password, home string) {
		t.Helper()
		f := url.Values{"csrf": {csrf(req(c, "/login", nil))}, "username": {name}, "password": {password}}
		r := req(c, "/login", f)
		if r.status != 303 || r.location != home {
			t.Fatalf("登录跳转失败: %+v", r)
		}
	}
	student := client()
	teacher := client()
	other := client()
	if r := req(student, "/student/exams", nil); r.location != "/login" {
		t.Fatalf("匿名请求未要求登录: %+v", r)
	}
	login(student, "student", "Classroom-demo-2026!", "/student/exams")
	login(teacher, "admin", auth.DemoAdminPassword, "/teacher/exams")
	login(other, "student2", "Classroom-demo-2026!", "/student/exams")
	if r := req(student, "/teacher/classes", nil); r.status != 403 {
		t.Fatalf("学生可访问教师页: %d", r.status)
	}
	if r := req(student, "/student/exams/EX-2601/register", url.Values{}); r.status != 403 {
		t.Fatalf("报名缺少 CSRF 校验: %d", r.status)
	}
	listing := req(student, "/student/exams?region=济南市&fragment=1", nil)
	if listing.status != 200 || strings.Contains(listing.body, "<html") || !strings.Contains(listing.body, "济南市") {
		t.Fatalf("分页片段错误: %+v", listing)
	}
	detail := req(student, "/student/exams/EX-2601", nil)
	r := req(student, "/student/exams/EX-2601/register", url.Values{"csrf": {csrf(detail)}})
	if r.status != 303 || !strings.Contains(detail.body, "theme-cet") || !strings.HasPrefix(r.location, "/student/pay/EXAM") {
		t.Fatalf("报名失败: %+v", r)
	}
	pay := r.location
	if r = req(other, pay, nil); r.status != 404 {
		t.Fatalf("另一学生可读取订单: %d", r.status)
	}
	token := csrf(req(student, pay, nil))
	if r = req(student, pay+"/open", url.Values{"csrf": {token}, "amount": {"1"}}); r.status != 303 {
		t.Fatalf("模拟下单失败: %+v", r)
	}
	if r = req(student, pay+"/mock", url.Values{"csrf": {token}, "result": {"failure"}}); r.status != 200 || !strings.Contains(r.body, "仍为待缴费") {
		t.Fatalf("付款失败状态错误: %+v", r)
	}
	for i := 0; i < 2; i++ {
		if r = req(student, pay+"/mock", url.Values{"csrf": {token}, "result": {"success"}}); r.status != 303 {
			t.Fatalf("模拟支付失败: %+v", r)
		}
	}
	if r = req(student, pay, nil); !strings.Contains(r.body, "报名成功") || !strings.Contains(r.body, "¥30.00") {
		t.Fatalf("确认状态或金额错误: %+v", r)
	}
	if r = req(teacher, "/teacher/classes?exam=EX-2601", nil); r.status != 200 || !strings.Contains(r.body, "未报名") || !strings.Contains(r.body, "导出 CSV") {
		t.Fatalf("班级页面错误: %+v", r)
	}
	if r = req(teacher, "/teacher/statistics?exam=EX-2601&export=csv", nil); !strings.Contains(r.content, "text/csv") || !strings.Contains(r.body, "计科 2401 班,3,1,2,0,1,3000") {
		t.Fatalf("统计导出错误: %+v", r)
	}
	if r = req(student, "/student/scores?exam=EX-2608", nil); r.status != 200 || !strings.Contains(r.body, "92 分") {
		t.Fatalf("查分错误: %+v", r)
	}
	reg := client()
	regForm := req(reg, "/register", nil)
	regToken := csrf(regForm)
	sent := req(reg, "/register/code", url.Values{"csrf": {regToken}, "email": {"candidate@example.invalid"}})
	code := regexp.MustCompile(`data-demo-code>([0-9]{6})<`).FindStringSubmatch(sent.body)
	if sent.status != 200 || len(code) != 2 {
		t.Fatalf("演示邮箱验证码未生成: %+v", sent)
	}
	fields := url.Values{"csrf": {regToken}, "email": {"candidate@example.invalid"}, "code": {code[1]},
		"name": {"新考生"}, "username": {"candidate"}, "password": {"Classroom-student-123!"}, "confirm": {"Classroom-student-123!"},
		"role": {"teacher"}, "student_no": {"24010103"}}
	outsider := client()
	fields.Set("csrf", csrf(req(outsider, "/register", nil)))
	if r = req(outsider, "/register", fields); r.status != 400 {
		t.Fatalf("验证码可以跨浏览器使用: %d", r.status)
	}
	fields.Set("csrf", regToken)
	if r = req(reg, "/register", fields); r.status != 303 || r.location != "/login?registered=1" {
		t.Fatalf("邮箱注册失败: %+v", r)
	}
	if r = req(reg, "/register", fields); r.status != 400 {
		t.Fatalf("验证码重复使用: %d", r.status)
	}
	candidate, err := db.UserByUsername(ctx, "candidate")
	if err != nil || candidate.Role != "student" || candidate.StudentNo == "24010103" || !strings.HasPrefix(candidate.StudentNo, "R-") {
		t.Fatalf("自注册用户角色或考生编号有误: %v", err)
	}
	login(reg, "candidate", "Classroom-student-123!", "/student/exams")
	if r = req(reg, "/teacher/classes", nil); r.status != 403 {
		t.Fatalf("新用户可进入教师端: %d", r.status)
	}
	logout := req(student, "/logout", url.Values{"csrf": {token}})
	if logout.status != 303 || req(student, pay, nil).location != "/login" {
		t.Fatal("退出后会话仍可访问订单")
	}
}
