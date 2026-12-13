package web

import (
	"context"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"net/url"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/Xiean730829/System-Exam/internal/auth"
	"github.com/Xiean730829/System-Exam/internal/payment"
	"github.com/Xiean730829/System-Exam/internal/store"
)

func TestFormalTeacherCannotSelfAssignOrExportOtherClass(t *testing.T) {
	ctx := context.Background()
	db, err := store.Open(ctx, filepath.Join(t.TempDir(), "permissions.db"), "mock")
	if err != nil {
		t.Fatal(err)
	}
	defer db.DB.Close()
	now := time.Now()
	const origin = "http://127.0.0.1:8080"
	for _, name := range []string{"teacher_a", "teacher_b"} {
		if err = db.CreateUser(ctx, store.User{Username: name, Email: name + "@example.invalid", Name: name, Role: "teacher", Password: "fixture"}); err != nil {
			t.Fatal(err)
		}
	}
	classID, err := db.AssignClass(ctx, 0, "teacher_a", "已核验班级", []store.Member{{Number: "A20261", Name: "教务名单甲"}}, "SCHOOL-1", now)
	if err != nil {
		t.Fatal(err)
	}
	exam := store.Exam{ID: "EX-PRIVATE", ClassID: classID, Title: "内部专场", Region: "校区", Venue: "教学楼", Room: "101",
		Opens: now.Add(-time.Hour).Unix(), Closes: now.Add(time.Hour).Unix(), Starts: now.Add(2 * time.Hour).Unix(),
		Ends: now.Add(3 * time.Hour).Unix(), Fee: 3000, Capacity: 10}
	if err = db.CreateExam(ctx, 1, exam); err != nil {
		t.Fatal(err)
	}
	handler, err := New(Config{Origin: origin, Store: db, Payments: &payment.Service{Store: db, Mode: "mock", MaxCents: 100000},
		Logger: slog.New(slog.NewTextHandler(io.Discard, nil))})
	if err != nil {
		t.Fatal(err)
	}

	sessionByTeacher := map[int64]string{}
	for _, id := range []int64{1, 2} {
		token := auth.Token()
		if err = db.CreateSession(ctx, id, "fixture", auth.TokenHash(token), "", now.Add(time.Hour)); err != nil {
			t.Fatal(err)
		}
		sessionByTeacher[id] = token
	}
	do := func(teacher int64, target string, form url.Values) *httptest.ResponseRecorder {
		method, body := http.MethodGet, ""
		csrf := auth.Token()
		if form != nil {
			form.Set("csrf", csrf)
			method, body = http.MethodPost, form.Encode()
		}
		req := httptest.NewRequest(method, origin+target, strings.NewReader(body))
		req.Header.Set("Origin", origin)
		req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
		req.AddCookie(&http.Cookie{Name: "exam_session", Value: sessionByTeacher[teacher]})
		req.AddCookie(&http.Cookie{Name: "exam_csrf", Value: csrf})
		result := httptest.NewRecorder()
		handler.ServeHTTP(result, req)
		return result
	}
	class := strconv.FormatInt(classID, 10)
	if result := do(1, "/teacher/classes?exam=roster", nil); result.Code != 200 || !strings.Contains(result.Body.String(), "教务名单甲") {
		t.Fatalf("任课教师无法查看名单: %d", result.Code)
	}
	for _, path := range []string{
		"/teacher/classes?class=" + class + "&exam=roster",
		"/teacher/classes?class=" + class + "&exam=EX-PRIVATE&export=csv",
		"/teacher/grades?exam=EX-PRIVATE&export=csv",
		"/teacher/statistics?exam=EX-PRIVATE&export=csv",
	} {
		if result := do(2, path, nil); result.Code != 404 || strings.Contains(result.Body.String(), "教务名单甲") {
			t.Fatalf("跨班级读取 %s: %d", path, result.Code)
		}
	}
	if result := do(1, "/teacher/classes/members", url.Values{"class": {class}, "roster": {"A20262,未核验"}}); result.Code != 403 {
		t.Fatalf("教师可以修改正式名单: %d", result.Code)
	}
	if result := do(1, "/teacher/classes", url.Values{"name": {"未核验班级"}}); result.Code != 403 {
		t.Fatalf("教师可以创建正式班级: %d", result.Code)
	}
	if err = db.RevokeClass(ctx, classID, "SCHOOL-2", now); err != nil {
		t.Fatal(err)
	}
	if result := do(1, "/teacher/classes?class="+class+"&exam=roster", nil); result.Code != 404 {
		t.Fatalf("撤销后旧会话仍可访问名单: %d", result.Code)
	}
	if result := do(1, "/teacher/grades?exam=EX-PRIVATE&export=csv", nil); result.Code != 404 {
		t.Fatalf("撤销后旧会话仍可导出场次: %d", result.Code)
	}
	if result := do(1, "/teacher/exams", nil); result.Code != 200 || strings.Contains(result.Body.String(), "内部专场") {
		t.Fatalf("会话应保留但场次应消失: %d", result.Code)
	}
}
