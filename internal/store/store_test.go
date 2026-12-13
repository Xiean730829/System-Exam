package store

import (
	"context"
	"database/sql"
	"errors"
	"path/filepath"
	"sync"
	"testing"
	"time"
)

func TestSeatOrderAndGradeTransactions(t *testing.T) {
	ctx := context.Background()
	db, err := Open(ctx, filepath.Join(t.TempDir(), "exam.db"), "mock")
	if err != nil {
		t.Fatal(err)
	}
	defer db.DB.Close()
	now := time.Now()
	for _, u := range []User{
		{Username: "s1", Name: "考生一", Email: "s1@example.invalid", Role: "student", StudentNo: "10001", Password: "hash"},
		{Username: "s2", Name: "考生二", Email: "s2@example.invalid", Role: "student", StudentNo: "10002", Password: "hash"},
		{Username: "teacher", Name: "教师", Email: "teacher@example.invalid", Role: "teacher", Password: "hash"},
		{Username: "another", Name: "另一教师", Email: "another@example.invalid", Role: "teacher", Password: "hash"},
	} {
		if err = db.CreateUser(ctx, u); err != nil {
			t.Fatal(err)
		}
	}
	e := Exam{ID: "EX-1", Title: "计算机应用", Region: "潍坊市", Venue: "主校区", Room: "A101",
		Opens: now.Add(-time.Hour).Unix(), Closes: now.Add(time.Hour).Unix(), Starts: now.Add(2 * time.Hour).Unix(), Ends: now.Add(3 * time.Hour).Unix(), Fee: 3000, Capacity: 1}
	if err = db.SetCampusExamAuthority(ctx, "teacher", "TEST", true, now); err != nil {
		t.Fatal(err)
	}
	if err = db.CreateExam(ctx, 3, e); err != nil {
		t.Fatal(err)
	}
	type result struct {
		o   Order
		err error
	}
	results := make(chan result, 2)
	var wg sync.WaitGroup
	for _, id := range []int64{1, 2} {
		wg.Add(1)
		go func(id int64) {
			defer wg.Done()
			o, err := db.Enroll(ctx, id, e.ID, "mock", now)
			results <- result{o, err}
		}(id)
	}
	wg.Wait()
	close(results)
	var order Order
	unavailable := 0
	for r := range results {
		if errors.Is(r.err, ErrUnavailable) {
			unavailable++
		} else if r.err != nil {
			t.Fatal(r.err)
		} else {
			order = r.o
		}
	}
	if order.ID == "" || unavailable != 1 {
		t.Fatalf("单个座位只能生成一个订单: %v", unavailable)
	}
	again, err := db.Enroll(ctx, order.StudentID, e.ID, "mock", now)
	if err != nil || again.ID != order.ID {
		t.Fatalf("重复报名生成了新订单: %v", err)
	}
	if err = db.MarkStarted(ctx, order.ID, order.StudentID, now); err != nil {
		t.Fatal(err)
	}
	bad := Receipt{OrderID: order.ID, Provider: "mock", TransactionID: "txn-1", Currency: "CNY", Amount: 2999, PaidAt: now.Unix()}
	if err = db.Confirm(ctx, bad); !errors.Is(err, ErrPaymentMismatch) {
		t.Fatalf("错误金额未被拒绝: %v", err)
	}
	bad.Amount = 3000
	bad.Provider = "wechat"
	if err = db.Confirm(ctx, bad); !errors.Is(err, ErrPaymentMismatch) {
		t.Fatalf("支付渠道未校验: %v", err)
	}
	good := bad
	good.Provider = "mock"
	for i := 0; i < 2; i++ {
		if err = db.Confirm(ctx, good); err != nil {
			t.Fatal(err)
		}
	}
	other := int64(3) - order.StudentID
	if _, err = db.Order(ctx, other, order.ID); !errors.Is(err, sql.ErrNoRows) {
		t.Fatalf("他人可读取订单: %v", err)
	}
	if err = db.Close(ctx, order.ID); err != nil {
		t.Fatal(err)
	}
	report, err := db.Report(ctx, 3, e.ID)
	if err != nil || report.Confirmed != 1 || report.PaidCents != 3000 {
		t.Fatalf("重复入账或已付订单被关闭: %+v %v", report, err)
	}
	later := now.Add(4 * time.Hour)
	var teacherHash string
	if err = db.QueryRowContext(ctx, "SELECT password_hash FROM users WHERE id=3").Scan(&teacherHash); err != nil {
		t.Fatal(err)
	}
	const session = "teacher-session"
	if err = db.CreateSession(ctx, 3, teacherHash, session, "", later.Add(time.Hour)); err != nil {
		t.Fatal(err)
	}
	if err = db.Publish(ctx, 3, session, e.ID, 0, later); !errors.Is(err, sql.ErrNoRows) {
		t.Fatalf("未录入即发布: %v", err)
	}
	if err = db.SaveGrade(ctx, 4, e.ID, order.Registration, 90, 0, later); !errors.Is(err, sql.ErrNoRows) {
		t.Fatalf("其他教师修改成绩: %v", err)
	}
	if err = db.SaveGrade(ctx, 3, e.ID, order.Registration, 92, 0, later); err != nil {
		t.Fatal(err)
	}
	if err = db.SaveGrade(ctx, 3, e.ID, order.Registration, 89, 0, later); !errors.Is(err, ErrGradeChanged) {
		t.Fatalf("旧版本覆盖了成绩: %v", err)
	}
	if err = db.SaveGrade(ctx, 3, e.ID, order.Registration, 92, 0, later); err != nil {
		t.Fatalf("相同成绩重试失败: %v", err)
	}
	score, err := db.Score(ctx, order.StudentID, e.ID, order.Registration)
	if err != nil || score.Score.Valid {
		t.Fatalf("成绩草稿已对学生可见: %v", err)
	}
	release, err := db.GradeRelease(ctx, 3, e.ID)
	if err != nil || release.Revision == 0 || release.Graded != 1 {
		t.Fatalf("发布核对统计不正确: %+v %v", release, err)
	}
	if err = db.Publish(ctx, 3, session, e.ID, 0, later); !errors.Is(err, sql.ErrNoRows) {
		t.Fatalf("过期版本可发布: %v", err)
	}
	if err = db.Publish(ctx, 3, "expired-session", e.ID, release.Revision, later); !errors.Is(err, ErrSessionExpired) {
		t.Fatalf("失效会话可以发布成绩: %v", err)
	}
	if err = db.Publish(ctx, 3, session, e.ID, release.Revision, later); err != nil {
		t.Fatal(err)
	}
	events, err := db.GradeEvents(ctx, 3, e.ID)
	if err != nil || len(events) != 2 || events[0].Action != "grades_published" || events[1].Registration != order.Registration {
		t.Fatalf("成绩审计记录缺失: %+v %v", events, err)
	}
	if events, err = db.GradeEvents(ctx, 4, e.ID); err != nil || len(events) != 0 {
		t.Fatalf("其他教师可读取审计记录: %+v %v", events, err)
	}
	score, err = db.Score(ctx, order.StudentID, e.ID, order.Registration)
	if err != nil || !score.Score.Valid || score.Score.Int64 != 92 {
		t.Fatalf("发布成绩未显示: %+v %v", score, err)
	}
}

func TestExpiredOrderReleasesSeatAndRetries(t *testing.T) {
	ctx := context.Background()
	path := filepath.Join(t.TempDir(), "exam.db")
	s, err := Open(ctx, path, "mock")
	if err != nil {
		t.Fatal(err)
	}
	defer s.DB.Close()
	now := time.Now()
	if err = s.SeedDemo(ctx, "hash", "admin-hash", now); err != nil {
		t.Fatal(err)
	}
	first, err := s.Enroll(ctx, 2, "EX-2601", "mock", now)
	if err != nil {
		t.Fatal(err)
	}
	if err = s.Close(ctx, first.ID); err != nil {
		t.Fatal(err)
	}
	retry, err := s.Enroll(ctx, 2, "EX-2601", "mock", now.Add(time.Second))
	if err != nil || first.ID == retry.ID || first.Registration != retry.Registration {
		t.Fatalf("关闭订单无法重试: %v", err)
	}
	if live, err := Open(ctx, path, "wechat"); err == nil {
		_ = live.DB.Close()
		t.Fatal("真实支付复用了模拟数据库")
	}
}

func TestClassLimitedExam(t *testing.T) {
	ctx := context.Background()
	s, err := Open(ctx, filepath.Join(t.TempDir(), "scoped.db"), "mock")
	if err != nil {
		t.Fatal(err)
	}
	defer s.DB.Close()
	now := time.Now()
	if err = s.SeedDemo(ctx, "hash", "admin-hash", now); err != nil {
		t.Fatal(err)
	}
	otherTeacher := User{Username: "other", Name: "其他教师", Email: "other@example.invalid", Role: "teacher", Password: "hash"}
	if err = s.CreateUser(ctx, otherTeacher); err != nil {
		t.Fatal(err)
	}
	teacher, err := s.UserByUsername(ctx, otherTeacher.Username)
	if err != nil {
		t.Fatal(err)
	}
	member, err := s.UserByUsername(ctx, "student")
	if err != nil {
		t.Fatal(err)
	}
	exam, err := s.StudentExam(ctx, member.ID, "EX-2702")
	if err != nil || exam.ClassID == 0 {
		t.Fatalf("缺少班级专场: %+v %v", exam, err)
	}
	foreign := exam
	foreign.ID = "EX-FOREIGN-CLASS"
	if err = s.CreateExam(ctx, teacher.ID, foreign); !errors.Is(err, ErrExamScope) {
		t.Fatalf("借用另一教师的班级未被拒绝: %v", err)
	}
	if err = s.QueryRowContext(ctx, "SELECT id FROM exams WHERE id=?", foreign.ID).Scan(new(string)); !errors.Is(err, sql.ErrNoRows) {
		t.Fatalf("创建被拒绝的场次后仍留下记录: %v", err)
	}
	order, err := s.Enroll(ctx, member.ID, exam.ID, "mock", now)
	if err != nil || order.ID == "" {
		t.Fatalf("名单内学生不能报名: %+v %v", order, err)
	}
}
