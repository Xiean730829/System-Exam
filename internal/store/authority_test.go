package store

import (
	"context"
	"database/sql"
	"errors"
	"path/filepath"
	"testing"
	"time"
)

func TestVerifiedTeacherAssignmentAndHandoff(t *testing.T) {
	ctx := context.Background()
	db, err := Open(ctx, filepath.Join(t.TempDir(), "authority.db"), "mock")
	if err != nil {
		t.Fatal(err)
	}
	defer db.DB.Close()
	now := time.Now()
	for _, user := range []User{
		{Username: "teacher_a", Email: "a@example.invalid", Name: "教师甲", Role: "teacher", Password: "test"},
		{Username: "teacher_b", Email: "b@example.invalid", Name: "教师乙", Role: "teacher", Password: "test"},
		{Username: "pupil_a", Email: "pa@example.invalid", Name: "甲同学", StudentNo: "202601", Role: "student", Password: "test"},
		{Username: "pupil_b", Email: "pb@example.invalid", Name: "乙同学", StudentNo: "202602", Role: "student", Password: "test"},
	} {
		must(t, db.CreateUser(ctx, user))
	}
	const first, second, inRoster, outside = 1, 2, 3, 4
	const classID = 41
	_, err = db.ExecContext(ctx, "INSERT INTO classes(id,teacher_id,name) VALUES(?,?,?)", classID, first, "旧库班级")
	must(t, err)
	_, err = db.ExecContext(ctx, "INSERT INTO class_members VALUES(?,?,?)", classID, "202602", "自填名单")
	must(t, err)
	if classes, err := db.Classes(ctx, first); err != nil || len(classes) != 0 {
		t.Fatalf("历史自填班级获得了正式权限: %v %v", classes, err)
	}
	if err = db.SaveClass(ctx, first, 0, "未经授权"); !errors.Is(err, ErrClassAssignment) {
		t.Fatalf("正式库自建班: %v", err)
	}
	if _, err = db.AddMembers(ctx, first, classID, []Member{{"202601", "甲同学"}}); !errors.Is(err, ErrClassAssignment) {
		t.Fatalf("正式库自填名单: %v", err)
	}
	exam := Exam{ID: "EX-CLASS", ClassID: classID, Title: "班级资格验证", Region: "校区", Venue: "教学楼", Room: "101",
		Opens: now.Add(-time.Hour).Unix(), Closes: now.Add(time.Hour).Unix(), Starts: now.Add(2 * time.Hour).Unix(),
		Ends: now.Add(3 * time.Hour).Unix(), Fee: 3000, Capacity: 20}
	if err = db.CreateExam(ctx, first, exam); !errors.Is(err, ErrExamScope) {
		t.Fatalf("未核验班级可以发布专场: %v", err)
	}
	_, err = db.AssignClass(ctx, classID, "teacher_a", "", []Member{{"202601", "甲同学"}}, "SCHOOL-1", now)
	must(t, err)
	must(t, db.CreateExam(ctx, first, exam))
	if _, err = db.StudentExam(ctx, outside, exam.ID); !errors.Is(err, sql.ErrNoRows) {
		t.Fatalf("旧名单学生仍可看到考试: %v", err)
	}
	if _, err = db.Enroll(ctx, outside, exam.ID, "mock", now); !errors.Is(err, ErrExamScope) {
		t.Fatalf("旧名单学生可以报名: %v", err)
	}
	if records, err := db.ClassEntries(ctx, second, classID, "", ""); err != nil || len(records) != 0 {
		t.Fatalf("未授课教师读取班级: %v %v", records, err)
	}
	o, err := db.Enroll(ctx, inRoster, exam.ID, "mock", now)
	must(t, err)
	must(t, db.MarkStarted(ctx, o.ID, inRoster, now))
	must(t, db.Confirm(ctx, Receipt{OrderID: o.ID, Provider: "mock", TransactionID: "MOCK-TEST", Currency: "CNY", Amount: 3000, PaidAt: now.Unix()}))
	if err = db.HandoffExam(ctx, exam.ID, "teacher_b", "SCHOOL-2", now); !errors.Is(err, ErrClassAssignment) {
		t.Fatalf("未授权教师接手场次: %v", err)
	}
	_, err = db.AssignClass(ctx, classID, "teacher_b", "", []Member{{"202602", "乙同学"}}, "SCHOOL-3", now)
	must(t, err)
	for _, teacher := range []int64{first, second} {
		if _, err = db.OwnExam(ctx, teacher, exam.ID); !errors.Is(err, sql.ErrNoRows) {
			t.Fatalf("未交接场次向教师 %d 开放: %v", teacher, err)
		}
	}
	if allowed, err := db.CanEnroll(ctx, outside, exam.ID); err != nil || allowed {
		t.Fatalf("未交接场次仍开放报名: %v %v", allowed, err)
	}
	if existing, err := db.Order(ctx, inRoster, o.ID); err != nil || existing.State != "paid" {
		t.Fatalf("调班影响已付订单: %+v %v", existing, err)
	}
	must(t, db.HandoffExam(ctx, exam.ID, "teacher_b", "SCHOOL-4", now))
	if _, err = db.OwnExam(ctx, second, exam.ID); err != nil {
		t.Fatalf("授权接手后场次不可读: %v", err)
	}
	if _, err = db.Report(ctx, first, exam.ID); !errors.Is(err, sql.ErrNoRows) {
		t.Fatalf("原教师读取统计: %v", err)
	}
	if err = db.SaveGrade(ctx, first, exam.ID, o.Registration, 91, 0, now.Add(4*time.Hour)); !errors.Is(err, sql.ErrNoRows) {
		t.Fatalf("原教师可以改成绩: %v", err)
	}
	must(t, db.SaveGrade(ctx, second, exam.ID, o.Registration, 91, 0, now.Add(4*time.Hour)))
	must(t, db.RevokeClass(ctx, classID, "SCHOOL-5", now))
	if _, err = db.OwnExam(ctx, second, exam.ID); !errors.Is(err, sql.ErrNoRows) {
		t.Fatalf("撤销后可以查看场次: %v", err)
	}
	if entries, count, err := db.Entries(ctx, second, exam.ID, EntryFilter{Limit: 99}); err != nil || count != 0 || len(entries) != 0 {
		t.Fatalf("撤销后可以导出场次: %v %d %v", entries, count, err)
	}
	if records, err := db.ClassEntries(ctx, second, classID, "", ""); err != nil || len(records) != 0 {
		t.Fatalf("撤销后可以查看名单: %v %v", records, err)
	}
	var audit int
	must(t, db.QueryRowContext(ctx, "SELECT COUNT(*) FROM authority_activity").Scan(&audit))
	if audit != 4 {
		t.Fatalf("权限审计事件 = %d，预期 4", audit)
	}
}

func must(t *testing.T, err error) {
	t.Helper()
	if err != nil {
		t.Fatal(err)
	}
}

func TestCampusExamAuthorityIsIndependent(t *testing.T) {
	ctx := context.Background()
	db, err := Open(ctx, filepath.Join(t.TempDir(), "campus.db"), "mock")
	if err != nil {
		t.Fatal(err)
	}
	defer db.DB.Close()
	now := time.Now()
	must(t, db.CreateUser(ctx, User{Username: "teacher", Email: "teacher@example.invalid", Name: "老师", Role: "teacher", Password: "test"}))
	must(t, db.CreateUser(ctx, User{Username: "pupil", Email: "pupil@example.invalid", Name: "同学", StudentNo: "202606", Role: "student", Password: "test"}))
	_, err = db.AssignClass(ctx, 0, "teacher", "教学班", []Member{{"202606", "同学"}}, "SCHOOL-1", now)
	must(t, err)
	exam := Exam{ID: "EX-CAMPUS", Title: "公开场次", Region: "校区", Venue: "教学楼", Room: "101",
		Opens: now.Add(-time.Hour).Unix(), Closes: now.Add(time.Hour).Unix(), Starts: now.Add(2 * time.Hour).Unix(),
		Ends: now.Add(3 * time.Hour).Unix(), Fee: 3000, Capacity: 10}
	if err = db.CreateExam(ctx, 1, exam); !errors.Is(err, ErrExamScope) {
		t.Fatalf("任课关系被用于发布公开场次: %v", err)
	}
	_, err = db.ExecContext(ctx, `INSERT INTO exams(id,teacher_id,title,region,venue,room,starts_at,ends_at,opens_at,closes_at,capacity,fee_cents)
		VALUES('EX-LEGACY',1,'旧库场次','校区','教学楼','102',?,?,?,?,10,3000)`, exam.Starts, exam.Ends, exam.Opens, exam.Closes)
	must(t, err)
	must(t, db.SetCampusExamAuthority(ctx, "teacher", "SCHOOL-2", true, now))
	if _, err = db.OwnExam(ctx, 1, "EX-LEGACY"); !errors.Is(err, sql.ErrNoRows) {
		t.Fatalf("升级后旧场次获得隐式授权: %v", err)
	}
	must(t, db.HandoffExam(ctx, "EX-LEGACY", "teacher", "SCHOOL-LEGACY", now))
	if _, err = db.OwnExam(ctx, 1, "EX-LEGACY"); err != nil {
		t.Fatal(err)
	}
	must(t, db.CreateExam(ctx, 1, exam))
	if _, err = db.StudentExam(ctx, 2, exam.ID); err != nil {
		t.Fatal(err)
	}
	must(t, db.SetCampusExamAuthority(ctx, "teacher", "SCHOOL-3", false, now))
	if _, err = db.OwnExam(ctx, 1, exam.ID); !errors.Is(err, sql.ErrNoRows) {
		t.Fatalf("公开场次权限撤销未生效: %v", err)
	}
	if _, err = db.StudentExam(ctx, 2, exam.ID); !errors.Is(err, sql.ErrNoRows) {
		t.Fatalf("撤销后仍公开场次: %v", err)
	}
	if classes, err := db.Classes(ctx, 1); err != nil || len(classes) != 1 {
		t.Fatalf("公开权限撤销影响班级分配: %v %v", classes, err)
	}
}

func TestReassignmentNeverRestoresOldExamGrant(t *testing.T) {
	ctx := context.Background()
	db, err := Open(ctx, filepath.Join(t.TempDir(), "terms.db"), "mock")
	must(t, err)
	defer db.DB.Close()
	now := time.Now()
	must(t, db.CreateUser(ctx, User{Username: "teacher", Email: "t@example.invalid", Name: "教师", Role: "teacher", Password: "test"}))
	class, err := db.AssignClass(ctx, 0, "teacher", "班级", nil, "A1", now)
	must(t, err)
	mkExam := func(id string, classID int64) Exam {
		return Exam{ID: id, ClassID: classID, Title: "考试", Region: "校区", Venue: "楼", Room: "101", Opens: now.Add(-time.Hour).Unix(), Closes: now.Add(time.Hour).Unix(), Starts: now.Add(2 * time.Hour).Unix(), Ends: now.Add(3 * time.Hour).Unix(), Fee: 100, Capacity: 10}
	}
	must(t, db.CreateExam(ctx, 1, mkExam("CLASS", class)))
	must(t, db.RevokeClass(ctx, class, "A1-end", now))
	_, err = db.AssignClass(ctx, class, "teacher", "", nil, "A2", now)
	must(t, err)
	if classes, err := db.Classes(ctx, 1); err != nil || len(classes) != 1 {
		t.Fatalf("新任期不能读取班级: %v %v", classes, err)
	}
	if _, err := db.OwnExam(ctx, 1, "CLASS"); !errors.Is(err, sql.ErrNoRows) {
		t.Fatalf("旧班级场次权限恢复: %v", err)
	}
	must(t, db.HandoffExam(ctx, "CLASS", "teacher", "approve", now))
	if _, err := db.OwnExam(ctx, 1, "CLASS"); err != nil {
		t.Fatalf("重新授权失败: %v", err)
	}
	must(t, db.SetCampusExamAuthority(ctx, "teacher", "P1", true, now))
	must(t, db.CreateExam(ctx, 1, mkExam("PUBLIC", 0)))
	must(t, db.SetCampusExamAuthority(ctx, "teacher", "P1-end", false, now))
	must(t, db.SetCampusExamAuthority(ctx, "teacher", "P2", true, now))
	if _, err := db.OwnExam(ctx, 1, "PUBLIC"); !errors.Is(err, sql.ErrNoRows) {
		t.Fatalf("旧公开场次权限恢复: %v", err)
	}
	must(t, db.CreateExam(ctx, 1, mkExam("PUBLIC-NEW", 0)))
	var terms int
	must(t, db.QueryRowContext(ctx, "SELECT COUNT(*) FROM teaching_terms WHERE teacher_id=1").Scan(&terms))
	if terms != 4 {
		t.Fatalf("任期数 %d", terms)
	}
}

func TestExpiredTermRequiresNewAssignment(t *testing.T) {
	ctx := context.Background()
	db, err := Open(ctx, filepath.Join(t.TempDir(), "expiry.db"), "mock")
	must(t, err)
	defer db.DB.Close()
	now := time.Now()
	must(t, db.CreateUser(ctx, User{Username: "teacher", Email: "expiry@example.invalid", Name: "教师", Role: "teacher", Password: "test"}))
	class, err := db.AssignClass(ctx, 0, "teacher", "班级", []Member{{"001", "学生"}}, "A", now)
	must(t, err)
	exam := Exam{ID: "EXPIRY", ClassID: class, Title: "考试", Region: "校区", Venue: "楼", Room: "101", Opens: now.Add(-time.Hour).Unix(), Closes: now.Add(time.Hour).Unix(), Starts: now.Add(2 * time.Hour).Unix(), Ends: now.Add(3 * time.Hour).Unix(), Fee: 100, Capacity: 1}
	must(t, db.CreateExam(ctx, 1, exam))
	_, err = db.ExecContext(ctx, "UPDATE teaching_terms SET ends_at=? WHERE class_id=?", now.Add(-time.Second).Unix(), class)
	must(t, err)
	if classes, err := db.Classes(ctx, 1); err != nil || len(classes) != 0 {
		t.Fatalf("过期班级仍可读: %v %v", classes, err)
	}
	if members, err := db.ClassEntries(ctx, 1, class, "", ""); err != nil || len(members) != 0 {
		t.Fatalf("过期名单仍可读: %v %v", members, err)
	}
	if _, err := db.OwnExam(ctx, 1, exam.ID); !errors.Is(err, sql.ErrNoRows) {
		t.Fatalf("过期场次仍可读: %v", err)
	}
	_, err = db.AssignClass(ctx, class, "teacher", "", nil, "B", now)
	must(t, err)
	if _, err := db.OwnExam(ctx, 1, exam.ID); !errors.Is(err, sql.ErrNoRows) {
		t.Fatalf("新任期恢复旧场次: %v", err)
	}
	must(t, db.HandoffExam(ctx, exam.ID, "teacher", "renew", now))
	if _, err := db.OwnExam(ctx, 1, exam.ID); err != nil {
		t.Fatal(err)
	}
}

func TestLegacyExamNeedsReapproval(t *testing.T) {
	ctx := context.Background()
	path := filepath.Join(t.TempDir(), "legacy.db")
	db, err := Open(ctx, path, "mock")
	must(t, err)
	now := time.Now()
	must(t, db.CreateUser(ctx, User{Username: "teacher", Email: "legacy@example.invalid", Name: "教师", Role: "teacher", Password: "test"}))
	_, err = db.ExecContext(ctx, "INSERT INTO classes(id,teacher_id,name) VALUES(7,1,'旧班')")
	must(t, err)
	_, err = db.ExecContext(ctx, "INSERT INTO verified_classes VALUES(7)")
	must(t, err)
	_, err = db.ExecContext(ctx, `INSERT INTO exams(id,teacher_id,title,region,venue,room,starts_at,ends_at,opens_at,closes_at,capacity,fee_cents) VALUES('LEGACY',1,'旧考','校区','楼','101',?,?,?,?,1,100)`, now.Add(2*time.Hour).Unix(), now.Add(3*time.Hour).Unix(), now.Add(-time.Hour).Unix(), now.Add(time.Hour).Unix())
	must(t, err)
	_, err = db.ExecContext(ctx, "INSERT INTO exam_class_scope VALUES('LEGACY',7)")
	must(t, err)
	_, err = db.ExecContext(ctx, "INSERT INTO authorized_exams VALUES('LEGACY')")
	must(t, err)
	must(t, db.DB.Close())
	db, err = Open(ctx, path, "mock")
	must(t, err)
	defer db.DB.Close()
	if classes, err := db.Classes(ctx, 1); err != nil || len(classes) != 0 {
		t.Fatalf("旧名单未核验: %v %v", classes, err)
	}
	if _, err := db.OwnExam(ctx, 1, "LEGACY"); !errors.Is(err, sql.ErrNoRows) {
		t.Fatalf("旧考试隐式授权: %v", err)
	}
	_, err = db.AssignClass(ctx, 7, "teacher", "", nil, "school-approved", now)
	must(t, err)
	if _, err := db.OwnExam(ctx, 1, "LEGACY"); !errors.Is(err, sql.ErrNoRows) {
		t.Fatalf("只重新任命便恢复场次: %v", err)
	}
	must(t, db.HandoffExam(ctx, "LEGACY", "teacher", "exam-approved", now))
	if _, err := db.OwnExam(ctx, 1, "LEGACY"); err != nil {
		t.Fatal(err)
	}
}

func TestExportGrantFollowsAppointment(t *testing.T) {
	ctx := context.Background()
	db, err := Open(ctx, filepath.Join(t.TempDir(), "export.db"), "mock")
	must(t, err)
	defer db.DB.Close()
	now := time.Now().Add(-time.Second)
	must(t, db.CreateUser(ctx, User{Username: "exportteacher", Name: "教师", Email: "export@example.invalid", Role: "teacher", Password: "hash"}))
	class, err := db.AssignClass(ctx, 0, "exportteacher", "班级", []Member{{Number: "10001", Name: "学生"}}, "REF-1", now)
	must(t, err)
	teacher, err := db.UserByUsername(ctx, "exportteacher")
	must(t, err)
	exam := Exam{ID: "EXPORT", Title: "考试", Region: "区", Venue: "地点", Room: "教室", Opens: now.Unix(), Closes: now.Add(time.Hour).Unix(), Starts: now.Add(2 * time.Hour).Unix(), Ends: now.Add(3 * time.Hour).Unix(), Capacity: 10, Fee: 100, ClassID: class}
	must(t, db.CreateExam(ctx, teacher.ID, exam))
	allowed, err := db.ExamExportAllowed(ctx, teacher.ID, exam.ID, "export_roster")
	must(t, err)
	if allowed {
		t.Fatal("查看权限不能自动导出")
	}
	must(t, db.SetExamExportAuthority(ctx, exam.ID, "exportteacher", "export_roster", "REF-2", true, time.Now()))
	allowed, err = db.ExamExportAllowed(ctx, teacher.ID, exam.ID, "export_roster")
	must(t, err)
	if !allowed {
		t.Fatal("授权后应可导出")
	}
	allowed, err = db.ExamExportAllowed(ctx, teacher.ID, exam.ID, "export_grades")
	must(t, err)
	if allowed {
		t.Fatal("名单授权不能导出成绩")
	}
	must(t, db.RevokeClass(ctx, class, "REF-3", time.Now()))
	_, err = db.AssignClass(ctx, class, "exportteacher", "班级", []Member{{Number: "10001", Name: "学生"}}, "REF-4", time.Now())
	must(t, err)
	must(t, db.HandoffExam(ctx, exam.ID, "exportteacher", "REF-5", time.Now()))
	allowed, err = db.ExamExportAllowed(ctx, teacher.ID, exam.ID, "export_roster")
	must(t, err)
	if allowed {
		t.Fatal("新任期不能继承旧导出授权")
	}
}

func TestHandoffBackDoesNotRestoreExport(t *testing.T) {
	ctx := context.Background()
	db, err := Open(ctx, filepath.Join(t.TempDir(), "handoff.db"), "mock")
	must(t, err)
	defer db.DB.Close()
	for _, name := range []string{"alice", "bob"} {
		must(t, db.CreateUser(ctx, User{Username: name, Name: name, Email: name + "@example.invalid", Role: "teacher", Password: "hash"}))
		must(t, db.SetCampusExamAuthority(ctx, name, "REF", true, time.Now()))
	}
	alice, err := db.UserByUsername(ctx, "alice")
	must(t, err)
	now := time.Now()
	exam := Exam{ID: "HANDOFF", Title: "考试", Region: "区", Venue: "地点", Room: "教室", Opens: now.Unix(), Closes: now.Add(time.Hour).Unix(), Starts: now.Add(2 * time.Hour).Unix(), Ends: now.Add(3 * time.Hour).Unix(), Capacity: 10, Fee: 100}
	must(t, db.CreateExam(ctx, alice.ID, exam))
	must(t, db.SetExamExportAuthority(ctx, exam.ID, "alice", "export_roster", "REF", true, now))
	must(t, db.HandoffExam(ctx, exam.ID, "bob", "REF", now))
	must(t, db.HandoffExam(ctx, exam.ID, "alice", "REF", now))
	allowed, err := db.ExamExportAllowed(ctx, alice.ID, exam.ID, "export_roster")
	must(t, err)
	if allowed {
		t.Fatal("交接返回后不能恢复原导出权")
	}
}
