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
	payments := &payment.Service{Store: db, Mode: "mock", MaxCents: 100000}
	if err = payments.StartDemo(); err != nil {
		t.Fatal(err)
	}
	defer payments.StopDemo()
	server := httptest.NewUnstartedServer(nil)
	origin := "http://" + server.Listener.Addr().String()
	server.Config.Handler, err = New(Config{Origin: origin, Demo: true, Store: db, Payments: payments, Logger: slog.New(slog.NewTextHandler(io.Discard, nil))})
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
		status                            int
		body, location, content, referrer string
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
		if ref := res.Header.Get("Referrer-Policy"); res.Header.Get("Cache-Control") != "no-store" || res.Header.Get("Content-Security-Policy") == "" || (ref != "strict-origin" && ref != "no-referrer") {
			t.Fatal("缺少安全响应头")
		}
		return response{res.StatusCode, string(data), res.Header.Get("Location"), res.Header.Get("Content-Type"), res.Header.Get("Referrer-Policy")}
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
		entry := "/login"
		if strings.HasPrefix(home, "/teacher/") {
			entry = "/teacher/login"
		}
		f := url.Values{"csrf": {csrf(req(c, entry, nil))}, "username": {name}, "password": {password}}
		r := req(c, entry, f)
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
	wrongEntry := url.Values{"csrf": {csrf(req(teacher, "/teacher/login", nil))}, "username": {"student"}, "password": {"Classroom-demo-2026!"}}
	if r := req(teacher, "/teacher/login", wrongEntry); r.status != 401 {
		t.Fatalf("学生可从教师入口建立会话: %d", r.status)
	}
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
	back := "/student/exams?region=" + url.QueryEscape("济南市") + "&size=3"
	if r := req(student, "/student/exams/EX-2602?back="+url.QueryEscape(back), nil); r.status != 200 ||
		!strings.Contains(r.body, "返回筛选结果") || !strings.Contains(r.body, "size=3") {
		t.Fatalf("场次详情丢失筛选上下文: %d", r.status)
	}
	if r := req(student, "/student/exams/EX-2602?back="+url.QueryEscape("https://outside.example/"), nil); r.status != 200 ||
		strings.Contains(r.body, "outside.example") || strings.Contains(r.body, "返回筛选结果") {
		t.Fatalf("外部地址被用于返回按钮: %d", r.status)
	}
	detail := req(student, "/student/exams/EX-2601", nil)
	r := req(student, "/student/exams/EX-2601/register", url.Values{"csrf": {csrf(detail)}})
	if r.status != 303 || !strings.Contains(detail.body, "theme-english") || !strings.HasPrefix(r.location, "/student/pay/EXAM") {
		t.Fatalf("报名失败: %+v", r)
	}
	pay := r.location
	if r = req(student, "/student/exams/EX-2601", nil); !strings.Contains(r.body, "继续缴费") || !strings.Contains(r.body, pay) {
		t.Fatalf("已有订单时不能从场次续缴: %d", r.status)
	}
	if r = req(other, "/student/exams/EX-2601", nil); strings.Contains(r.body, pay) || strings.Contains(r.body, "继续缴费") {
		t.Fatalf("场次详情泄露他人订单: %d", r.status)
	}

	if r = req(other, pay, nil); r.status != 404 {
		t.Fatalf("另一学生可读取订单: %d", r.status)
	}
	payPage := req(student, pay, nil)
	token := csrf(payPage)
	match := regexp.MustCompile(`报名编号</dt><dd>(BM[A-Z0-9]+)</dd>`).FindStringSubmatch(payPage.body)
	if len(match) != 2 {
		t.Fatal("缴费页缺少报名编号")
	}
	ticket := "/student/registrations/" + match[1] + "/ticket"
	if r = req(student, ticket, nil); r.status != 404 {
		t.Fatalf("待缴费报名可以查看准考凭证: %d", r.status)
	}
	if r = req(student, pay+"/open", url.Values{"csrf": {token}, "amount": {"1"}}); r.status != 303 {
		t.Fatalf("模拟下单失败: %+v", r)
	}
	intent := func(page response, action string) url.Values {
		t.Helper()
		match := regexp.MustCompile(`name="intent" value="(` + action + `[.][^"]+)"`).FindStringSubmatch(page.body)
		if len(match) != 2 {
			t.Fatalf("missing %s intent, status %d", action, page.status)
		}
		return url.Values{"csrf": {token}, "intent": {match[1]}}
	}
	page := req(student, pay, nil)
	if r = req(student, pay+"?result=success", nil); r.status != 400 {
		t.Fatal("payment URL accepted query")
	}
	if r = req(student, pay+"/mock", nil); r.status != 405 {
		t.Fatal("GET mock action accepted")
	}
	if r = req(student, pay+"/mock", url.Values{"csrf": {token}, "result": {"success"}}); r.status != 409 {
		t.Fatal("legacy result accepted")
	}
	bad := intent(page, "charge")
	bad.Set("amount", "1")
	if r = req(student, pay+"/mock", bad); r.status != 409 {
		t.Fatal("client amount accepted")
	}
	bad = intent(page, "failure")
	bad.Set("intent", strings.Replace(bad.Get("intent"), "failure.", "charge.", 1))
	if r = req(student, pay+"/mock", bad); r.status != 409 {
		t.Fatal("action substitution accepted")
	}
	if r = req(student, pay+"/mock", intent(page, "failure")); r.status != 200 || !strings.Contains(r.body, "仍为待缴费") {
		t.Fatal("failure state wrong")
	}
	if r = req(student, pay+"/mock", intent(page, "charge")); r.status != 409 {
		t.Fatal("reused form accepted")
	}
	if r = req(student, pay+"/mock", intent(req(student, pay, nil), "invalid")); r.status != 409 || !strings.Contains(r.body, "回执签名无效") {
		t.Fatal("invalid signature not rejected")
	}
	if r = req(student, ticket, nil); r.status != 404 {
		t.Fatal("ticket issued without payment")
	}
	valid := intent(req(student, pay, nil), "charge")
	for range 2 {
		if r = req(student, pay+"/mock", valid); r.status != 303 || r.location != pay {
			t.Fatalf("模拟支付失败: %d", r.status)
		}
	}
	if r = req(student, pay, nil); !strings.Contains(r.body, "报名成功") || !strings.Contains(r.body, "¥30.00") {
		t.Fatalf("确认状态或金额错误: %+v", r)
	}
	if r = req(student, ticket, nil); r.status != 200 || !strings.Contains(r.body, "打印或保存 PDF") || r.referrer != "no-referrer" {
		t.Fatalf("已确认报名缺少准考凭证: %d", r.status)
	}
	if r = req(other, ticket, nil); r.status != 404 {
		t.Fatalf("其他考生可查看准考凭证: %d", r.status)
	}
	if r = req(teacher, ticket, nil); r.status != 403 {
		t.Fatalf("教师可进入学生凭证页: %d", r.status)
	}
	// Contest discovery is read-only for visitors outside the student's own scope.
	if got := req(teacher, contestsPath, nil); got.status != 403 {
		t.Fatal("teacher entered student discovery")
	}
	if got := req(student, contestsPath+"/interests", url.Values{"keywords": {"蓝桥杯"}}); got.status != 403 {
		t.Fatal("missing CSRF")
	}
	prefs := url.Values{"keywords": {"蓝桥杯，AI,AI"}, "csrf": {csrf(req(student, contestsPath, nil))}}
	if got := req(student, contestsPath+"/interests", prefs); got.location != contestsPath+"?scope=mine" {
		t.Fatalf("interests: %d", got.status)
	}
	if got := req(student, contestsPath+"?scope=mine", nil); !strings.Contains(got.body, "蓝桥杯，AI") {
		t.Fatal("keywords not saved")
	}
	if got := req(other, contestsPath+"?scope=mine", nil); strings.Contains(got.body, "蓝桥杯，AI") {
		t.Fatal("keywords leaked")
	}
	past := req(student, contestsPath+"?scope=past", nil)
	// Seed notices may change over time. Take a real form from either list.
	action := regexp.MustCompile(`action="(/student/contests/[a-f0-9]{24}/save)"`).FindStringSubmatch(past.body + req(student, contestsPath, nil).body)
	if len(action) != 2 {
		t.Fatal("empty curated catalog")
	}
	save := url.Values{"csrf": {csrf(past)}, "action": {"save"}, "back": {"url=https://outside.invalid/"}}
	if got := req(student, action[1], save); got.location != contestsPath {
		t.Fatal("unexpected redirect")
	}
	if got := req(student, contestsPath+"?scope=saved", nil); !strings.Contains(got.body, action[1]) {
		t.Fatal("save missing")
	}
	if got := req(other, contestsPath+"?scope=saved", nil); strings.Contains(got.body, action[1]) {
		t.Fatal("save leaked")
	}
	if got := req(student, strings.TrimSuffix(action[1], "/save")+"/notice?url=https://outside.invalid", nil); got.status != 200 || got.referrer != "no-referrer" || strings.Contains(got.body, "outside.invalid") {
		t.Fatal("unsafe external handoff")
	}
	if r = req(student, "/student/external?category="+url.QueryEscape("计算机"), nil); r.status != 200 || !strings.Contains(r.body, "软考") || strings.Contains(r.body, "一级建造师") {
		t.Fatalf("官网类别筛选无效: %d", r.status)
	}
	if r = req(student, "/student/external/software/signup?region="+url.QueryEscape("山东")+"&url=https%3A%2F%2Fexample.invalid%2F", nil); r.status != 200 ||
		r.referrer != "no-referrer" || !strings.Contains(r.body, "https://bm.ruankao.org.cn/sign/welcome") ||
		!strings.Contains(r.body, "山东 · 请在官网再次选择") || strings.Contains(r.body, "example.invalid") {
		t.Fatalf("官网确认页面有误: %d", r.status)
	}
	if r = req(student, "/student/external/unknown/signup", nil); r.status != 404 || r.location != "" {
		t.Fatalf("未收录的考试入口可用: %d", r.status)
	}
	if r = req(teacher, "/teacher/classes?exam=EX-2601", nil); r.status != 200 || !strings.Contains(r.body, "未报名") || !strings.Contains(r.body, "导出 CSV") {
		t.Fatalf("班级页面错误: %+v", r)
	}
	admin, err := db.UserByUsername(ctx, "admin")
	if err != nil {
		t.Fatal(err)
	}
	reports, err := db.ClassReports(ctx, admin.ID, 0, "EX-2601")
	if err != nil || len(reports) != 1 || reports[0].PaidCents != 3000 {
		t.Fatalf("班级收款汇总有误: %+v %v", reports, err)
	}
	if err = db.SetExamExportAuthority(ctx, "EX-2601", "admin", "export_roster", "TEST-REVOKE", false, time.Now()); err != nil {
		t.Fatal(err)
	}
	if err = db.SeedDemo(ctx, hash, adminHash, time.Now()); err != nil {
		t.Fatal(err)
	}
	if r = req(teacher, "/teacher/statistics?exam=EX-2601", nil); strings.Contains(r.body, "导出 CSV") {
		t.Fatal("撤权后仍显示导出入口")
	}
	if r = req(teacher, "/teacher/statistics?exam=EX-2601&export=csv", nil); r.status != 403 {
		t.Fatalf("未授权导出应被拒绝: %d", r.status)
	}
	if err = db.SetExamExportAuthority(ctx, "EX-2601", "admin", "export_roster", "TEST-1", true, time.Now()); err != nil {
		t.Fatal(err)
	}
	if r = req(teacher, "/teacher/statistics?exam=EX-2601&export=csv", nil); !strings.Contains(r.content, "text/csv") || !strings.Contains(r.body, "计科 2401 班,3,1,2,0,1") {
		t.Fatalf("统计导出错误: %+v", r)
	}
	if r = req(student, "/student/scores?exam=EX-2608", nil); r.status != 200 || !strings.Contains(r.body, "92 分") {
		t.Fatalf("查分错误: %+v", r)
	}
	scorePage := req(student, "/student/scores", nil)
	if !strings.Contains(scorePage.body, `method="post" action="/student/scores"`) {
		t.Fatal("查分表单未使用 POST")
	}
	if r = req(student, "/student/scores", url.Values{"exam": {"EX-2608"}, "no": {"PRIVATE-NUMBER"}}); r.status != 403 {
		t.Fatalf("查分缺少 CSRF 时应被拒绝: %d", r.status)
	}
	if r = req(student, "/student/scores", url.Values{"csrf": {csrf(scorePage)}, "exam": {"EX-2608"}, "no": {"PRIVATE-NUMBER"}}); r.status != 200 || !strings.Contains(r.body, "未找到匹配") || r.location != "" {
		t.Fatalf("查分 POST 错误: %+v", r)
	}
	if r = req(student, "/student/scores?exam=EX-2608&no=PRIVATE-NUMBER", nil); strings.Contains(r.body, "PRIVATE-NUMBER") {
		t.Fatal("GET 查分回显了敏感编号")
	}
	// Advance this fixture's schedule so the same enrollment can enter the grading workflow.
	now := time.Now()
	if _, err = db.ExecContext(ctx, "UPDATE exams SET opens_at=?,closes_at=?,starts_at=?,ends_at=? WHERE id='EX-2601'",
		now.Add(-4*time.Hour).Unix(), now.Add(-3*time.Hour).Unix(), now.Add(-2*time.Hour).Unix(), now.Add(-time.Hour).Unix()); err != nil {
		t.Fatal(err)
	}
	const reviewPath = "/teacher/grade-review?exam=EX-2601"
	review := req(teacher, reviewPath, nil)
	if !strings.Contains(review.body, "还有 1 名考生的成绩待录入") {
		t.Fatalf("未录入成绩时核对页有误: %d", review.status)
	}
	teacherToken := csrf(req(teacher, "/teacher/grades?exam=EX-2601", nil))
	search := req(teacher, "/teacher/grades/search", url.Values{"csrf": {teacherToken}, "q": {match[1]}, "exam": {"EX-2601"}})
	if search.status != 303 || strings.Contains(search.location, match[1]) || !strings.Contains(search.location, "filter=") {
		t.Fatal("private search appeared in redirect")
	}
	filtered := req(teacher, search.location, nil)
	if filtered.status != 200 || !strings.Contains(filtered.body, match[1]) || strings.Contains(filtered.body, "q="+match[1]) {
		t.Fatal("filtered result missing")
	}
	if resp := req(teacher, strings.Replace(search.location, "/grades", "/registrations", 1)+"&export=csv", nil); resp.status != 400 {
		t.Fatal("filter accepted in another view")
	}
	if resp := req(teacher, search.location+"x&export=csv", nil); resp.status != 400 {
		t.Fatal("changed filter yielded export")
	}
	if resp := req(teacher, "/teacher/grades?exam=EX-2601&q=private&export=csv", nil); resp.status != 400 {
		t.Fatal("raw query accepted")
	}
	grade := url.Values{"csrf": {teacherToken}, "exam": {"EX-2601"}, "registration": {match[1]}, "score": {"88"}, "grade_revision": {"0"}}
	if r = req(teacher, "/teacher/grades", grade); r.status != 303 {
		t.Fatalf("保存成绩草稿失败: %d", r.status)
	}
	publishForm := func(resp response) url.Values {
		t.Helper()
		value := func(name string) string {
			m := regexp.MustCompile(`name="` + name + `" value="([^"]+)"`).FindStringSubmatch(resp.body)
			if len(m) != 2 {
				t.Fatalf("核对表单缺少 %s: %d", name, resp.status)
			}
			return m[1]
		}
		return url.Values{"csrf": {csrf(resp)}, "exam": {"EX-2601"}, "revision": {value("revision")}, "review": {value("review")}, "deadline": {value("deadline")}, "current": {auth.DemoAdminPassword}}
	}
	if r = req(teacher, "/teacher/publish", url.Values{"csrf": {teacherToken}, "exam": {"EX-2601"}}); r.status != 409 {
		t.Fatalf("未核对即可发布: %d", r.status)
	}
	stale := publishForm(req(teacher, reviewPath, nil))
	grade.Set("score", "93")
	if r = req(teacher, "/teacher/grades", grade); r.status != 303 || !strings.Contains(r.location, "grade=changed") {
		t.Fatalf("旧草稿没有提示冲突: %d %s", r.status, r.location)
	}
	latest := req(teacher, r.location, nil)
	revision := regexp.MustCompile(`name="grade_revision" value="([1-9][0-9]*)"`).FindStringSubmatch(latest.body)
	if len(revision) != 2 || !strings.Contains(latest.body, "该考生的成绩已在其他页面更新") {
		t.Fatal("冲突后没有显示最新成绩和版本")
	}
	grade.Set("grade_revision", revision[1])
	if r = req(teacher, "/teacher/grades", grade); r.status != 303 || !strings.Contains(r.location, "grade=saved") {
		t.Fatalf("修改成绩草稿失败: %d", r.status)
	}
	if r = req(teacher, "/teacher/publish", stale); r.status != 303 || !strings.Contains(r.location, "refresh=1") {
		t.Fatalf("旧核对版本未失效: %d %s", r.status, r.location)
	}
	if r = req(student, "/student/scores?exam=EX-2601", nil); !strings.Contains(r.body, "尚未发布") || strings.Contains(r.body, "93 分") {
		t.Fatalf("成绩草稿可被学生读取: %d", r.status)
	}
	validReview := publishForm(req(teacher, reviewPath, nil))
	anotherTeacherSession := client()
	login(anotherTeacherSession, "admin", auth.DemoAdminPassword, "/teacher/exams")
	if resp := req(anotherTeacherSession, search.location, nil); resp.status != 400 {
		t.Fatal("another session accepted search filter")
	}
	validReview.Set("csrf", csrf(req(anotherTeacherSession, reviewPath, nil)))
	if r = req(anotherTeacherSession, "/teacher/publish", validReview); r.status != 409 {
		t.Fatalf("发布核对可在另一会话使用: %d", r.status)
	}
	validReview.Set("csrf", teacherToken)
	validReview.Set("current", "wrong-password")
	if r = req(teacher, "/teacher/publish", validReview); r.status != 403 {
		t.Fatalf("无需正确密码即可发布成绩: %d", r.status)
	}
	if r = req(teacher, "/teacher/publish", publishForm(req(teacher, reviewPath, nil))); r.status != 303 {
		t.Fatalf("发布成绩失败: %d", r.status)
	}
	if r = req(teacher, reviewPath, nil); !strings.Contains(r.body, "成绩发布记录") || !strings.Contains(r.body, "整场发布") {
		t.Fatalf("成绩发布缺少活动记录: %d", r.status)
	}
	if r = req(student, "/student/scores?exam=EX-2601", nil); !strings.Contains(r.body, "93 分") {
		t.Fatalf("已发布成绩未显示: %d", r.status)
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
	limited := req(reg, "/student/exams/EX-2702", nil)
	if limited.status != 404 || strings.Contains(limited.body, "计科 2401 班") {
		t.Fatalf("名单外学生的场次详情未正确限制: %d", limited.status)
	}
	list := req(reg, "/student/exams?all=1&q=EX-2702", nil)
	if list.status != 200 || strings.Contains(list.body, "计算机基础") {
		t.Fatalf("名单外学生可搜索到班级专场: %d", list.status)
	}
	if blocked := req(reg, "/student/exams/EX-2702/register", url.Values{"csrf": {csrf(req(reg, "/account", nil))}}); blocked.status != 404 {
		t.Fatalf("名单外学生可以通过报名接口探测场次: %d", blocked.status)
	}

	if r = req(reg, "/teacher/classes", nil); r.status != 403 {
		t.Fatalf("新用户可进入教师端: %d", r.status)
	}
	parallel := client()
	login(parallel, "candidate", "Classroom-student-123!", "/student/exams")
	accountToken := csrf(req(reg, "/account", nil))
	if r = req(reg, "/account/sessions", url.Values{"csrf": {accountToken}}); r.status != 303 ||
		req(parallel, "/account", nil).location != "/login" || req(reg, "/account", nil).status != 200 {
		t.Fatal("其他会话未正确撤销")
	}
	login(parallel, "candidate", "Classroom-student-123!", "/student/exams")
	nextPassword := "Classroom-updated-456!"
	change := url.Values{"csrf": {accountToken}, "current": {"wrong-password"}, "password": {nextPassword}, "confirm": {nextPassword}}
	if r = req(reg, "/account/password", change); r.status != 400 || req(parallel, "/account", nil).status != 200 {
		t.Fatal("没有正确当前密码时可变更账号")
	}
	change.Set("current", "Classroom-student-123!")
	if r = req(reg, "/account/password", change); r.location != "/login?password=changed" ||
		req(parallel, "/account", nil).location != "/login" || req(reg, "/account", nil).location != "/login" {
		t.Fatal("密码修改后旧会话仍有效")
	}
	login(reg, "candidate", nextPassword, "/student/exams")
	recovering := client()
	if r = req(recovering, "/recovery", nil); r.status != 200 || !strings.Contains(r.body, "请联系考务老师") {
		t.Fatalf("未配置 SMTP 时缺少人工找回入口: %d", r.status)
	}
	resetToken := auth.Token()
	issued := time.Now()
	if err = db.SaveReset(ctx, candidate.ID, auth.TokenHash(resetToken), issued, issued.Add(auth.ResetLifetime)); err != nil {
		t.Fatal(err)
	}
	fragmentPage := req(recovering, "/reset", nil)
	if fragmentPage.status != 200 || !strings.Contains(fragmentPage.body, `data-reset-token`) || strings.Contains(fragmentPage.body, resetToken) {
		t.Fatal("重置页面未准备接收片段令牌")
	}
	resetPage := req(recovering, "/reset?token="+url.QueryEscape(resetToken), nil)
	if resetPage.status != 200 || !strings.Contains(resetPage.body, resetToken) {
		t.Fatalf("有效链接未渲染重置表单: %d", resetPage.status)
	}
	resetPassword := "Classroom-recovered-789!"
	resetForm := url.Values{"csrf": {csrf(resetPage)}, "token": {resetToken}, "password": {resetPassword}, "confirm": {resetPassword}}
	if r = req(recovering, "/reset", resetForm); r.location != "/login?password=changed" ||
		req(reg, "/account", nil).location != "/login" {
		t.Fatal("找回密码后旧会话仍有效")
	}
	resetForm.Set("csrf", csrf(req(recovering, "/reset?token="+url.QueryEscape(resetToken), nil)))
	if r = req(recovering, "/reset", resetForm); r.status != 400 {
		t.Fatalf("重置链接可以重复使用: %d", r.status)
	}
	login(recovering, "candidate", resetPassword, "/student/exams")
	teacherPages := req(client(), "/teacher/grades?exam=EX-2601", nil)
	backURL, err := url.Parse(teacherPages.location)
	if err != nil || backURL.Path != "/teacher/login" || backURL.Query().Get("next") != "/teacher/grades?exam=EX-2601" {
		t.Fatalf("教师登录未保留原场次: %s (%v)", teacherPages.location, err)
	}
	switcher := client()
	login(switcher, "student2", "Classroom-demo-2026!", "/student/exams")
	oldCookies := switcher.Jar.Cookies(&url.URL{Scheme: "http", Host: server.Listener.Addr().String()})
	loginForm := req(switcher, teacherPages.location, nil)
	teacherSignIn := url.Values{"csrf": {csrf(loginForm)}, "username": {"admin"},
		"password": {auth.DemoAdminPassword}, "next": {"/teacher/grades?exam=EX-2601"}}
	if r = req(switcher, "/teacher/login", teacherSignIn); r.location != "/teacher/grades?exam=EX-2601" {
		t.Fatalf("教师登录后未返回场次: %d %s", r.status, r.location)
	}
	restored := client()
	restored.Jar.SetCookies(&url.URL{Scheme: "http", Host: server.Listener.Addr().String()}, oldCookies)
	if r = req(restored, "/student/exams", nil); !strings.HasPrefix(r.location, "/login") {
		t.Fatalf("账号切换后旧浏览器会话仍有效: %d", r.status)
	}
	logout := req(student, "/logout", url.Values{"csrf": {token}})
	if logout.status != 303 || req(student, pay, nil).location != "/login?next="+url.QueryEscape(pay) {
		t.Fatal("退出后会话仍可访问订单")
	}
}
