package store

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"
)

func TestBackupAndPasswordRecovery(t *testing.T) {
	ctx := context.Background()
	dir := t.TempDir()
	s, err := Open(ctx, filepath.Join(dir, "live.db"), "mock")
	if err != nil {
		t.Fatal(err)
	}
	defer s.DB.Close()
	now := time.Now()
	if err = s.SeedDemo(ctx, "original-hash", "admin-hash", now); err != nil {
		t.Fatal(err)
	}
	user, err := s.UserByUsername(ctx, "student")
	if err != nil {
		t.Fatal(err)
	}
	if err = s.CreateSession(ctx, user.ID, user.Password, "session", "", now.Add(time.Hour)); err != nil {
		t.Fatal(err)
	}
	if err = s.SaveReset(ctx, user.ID, "older-link", now, now.Add(time.Hour)); err != nil {
		t.Fatal(err)
	}
	if err = s.SaveReset(ctx, user.ID, "failed-delivery", now, now.Add(time.Hour)); err != nil {
		t.Fatal(err)
	}
	if err = s.RevokeResetToken(ctx, "failed-delivery"); err != nil {
		t.Fatal(err)
	}
	if err = s.SaveReset(ctx, user.ID, "another-link", now, now.Add(time.Hour)); err != nil {
		t.Fatal(err)
	}
	path, err := s.Backup(ctx, dir, now)
	if err != nil {
		t.Fatal(err)
	}
	copy, err := OpenExisting(ctx, path, "mock")
	if err != nil {
		t.Fatal(err)
	}
	defer copy.DB.Close()
	if _, err = copy.SessionUser(ctx, "session", now); !errors.Is(err, sql.ErrNoRows) {
		t.Fatalf("backup preserves live session: %v", err)
	}
	if _, err = copy.Reset(ctx, "older-link", "invalid", now); !errors.Is(err, sql.ErrNoRows) {
		t.Fatalf("backup preserves recovery token: %v", err)
	}
	if _, err = copy.AdmissionTicket(ctx, user.ID, "BM-DEMO"); err != nil {
		t.Fatalf("backup lost confirmed registration: %v", err)
	}
	if _, err = s.SessionUser(ctx, "session", now); err != nil {
		t.Fatalf("backup changed live sessions: %v", err)
	}
	if role, err := s.Reset(ctx, "older-link", "changed-hash", now); err != nil || role != "student" {
		t.Fatalf("reset role = %q, error = %v", role, err)
	}
	for _, token := range []string{"older-link", "another-link"} {
		if _, err = s.Reset(ctx, token, "invalid", now); !errors.Is(err, sql.ErrNoRows) {
			t.Fatalf("reset token survives successful reset: %v", err)
		}
	}
	if _, err = s.SessionUser(ctx, "session", now); !errors.Is(err, sql.ErrNoRows) {
		t.Fatalf("session survives successful reset: %v", err)
	}
	untouched, err := copy.UserByUsername(ctx, "student")
	if err != nil || untouched.Password != "original-hash" {
		t.Fatalf("snapshot did not preserve point in time: %v", err)
	}
}

func TestConcurrentSeatAndPaymentBurst(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
	defer cancel()
	s, err := Open(ctx, filepath.Join(t.TempDir(), "burst.db"), "mock")
	if err != nil {
		t.Fatal(err)
	}
	defer s.DB.Close()
	if err = s.CreateUser(ctx, User{Username: "teacher", Name: "老师", Email: "teacher@example.invalid", Role: "teacher", Password: "fixture"}); err != nil {
		t.Fatal(err)
	}
	const students, seats, fee = 96, 24, 3000
	for i := range students {
		key := fmt.Sprintf("s%03d", i)
		if err = s.CreateUser(ctx, User{Username: key, Name: key, Email: key + "@example.invalid",
			Role: "student", StudentNo: key, Password: "fixture"}); err != nil {
			t.Fatal(err)
		}
	}
	now := time.Now()
	exam := Exam{ID: "EX-BURST", Title: "并发演示", Region: "潍坊市", Venue: "考点", Room: "考场",
		Opens: now.Add(-time.Hour).Unix(), Closes: now.Add(time.Hour).Unix(), Starts: now.Add(2 * time.Hour).Unix(),
		Ends: now.Add(3 * time.Hour).Unix(), Capacity: seats, Fee: fee}
	if err = s.SetCampusExamAuthority(ctx, "teacher", "TEST", true, now); err != nil {
		t.Fatal(err)
	}
	if err = s.CreateExam(ctx, 1, exam); err != nil {
		t.Fatal(err)
	}
	var wg sync.WaitGroup
	failures := make(chan error, students)
	for i := range students {
		wg.Go(func() {
			student := int64(i + 2)
			first, err := s.Enroll(ctx, student, exam.ID, "mock", now)
			if errors.Is(err, ErrUnavailable) {
				return
			}
			if err != nil {
				failures <- err
				return
			}
			again, err := s.Enroll(ctx, student, exam.ID, "mock", now)
			if err != nil || first.ID != again.ID {
				failures <- fmt.Errorf("duplicate enrollment produced a different order: %w", err)
				return
			}
			if err = s.MarkStarted(ctx, first.ID, student, now); err != nil {
				failures <- err
				return
			}
			receipt := Receipt{OrderID: first.ID, Provider: "mock", Currency: "CNY", Amount: fee, PaidAt: now.Unix(), TransactionID: "pay-" + first.ID}
			for range 3 {
				if err = s.Confirm(ctx, receipt); err != nil {
					failures <- err
					return
				}
			}
		})
	}
	wg.Wait()
	close(failures)
	for failure := range failures {
		t.Error(failure)
	}
	report, err := s.Report(ctx, 1, exam.ID)
	if err != nil || report.Registered != seats || report.Confirmed != seats || report.PaidCents != seats*fee {
		t.Fatalf("seat or amount invariant failed: %+v, %v", report, err)
	}
}

func TestReopenAfterInterruptedWrite(t *testing.T) {
	const flag = "SYSTEM_EXAM_TEST_CRASH_DB"
	ctx := context.Background()
	if path := os.Getenv(flag); path != "" {
		s, err := OpenExisting(ctx, path, "mock")
		if err != nil {
			t.Fatal(err)
		}
		if _, err = s.ExecContext(ctx, "PRAGMA cache_size=8"); err != nil {
			t.Fatal(err)
		}
		tx, err := s.BeginTx(ctx, nil)
		if err != nil {
			t.Fatal(err)
		}
		for i := range 30 {
			if _, err = tx.ExecContext(ctx, "INSERT INTO settings VALUES(?,?)", fmt.Sprint("unfinished-", i), strings.Repeat("A", 8192)); err != nil {
				t.Fatal(err)
			}
		}
		os.Exit(0) // Emulate a stopped process while the SQLite transaction is still open.
	}
	path := filepath.Join(t.TempDir(), "crash.db")
	s, err := Open(ctx, path, "mock")
	if err != nil {
		t.Fatal(err)
	}
	if _, err = s.ExecContext(ctx, "INSERT INTO settings VALUES('committed','kept')"); err != nil {
		t.Fatal(err)
	}
	if err = s.DB.Close(); err != nil {
		t.Fatal(err)
	}
	child := exec.Command(os.Args[0], "-test.run=^TestReopenAfterInterruptedWrite$")
	child.Env = append(os.Environ(), flag+"="+path)
	if out, err := child.CombinedOutput(); err != nil {
		t.Fatalf("child process: %v %s", err, out)
	}
	s, err = OpenExisting(ctx, path, "mock")
	if err != nil {
		t.Fatal(err)
	}
	defer s.DB.Close()
	var written, uncommitted, syncMode int
	if err = s.QueryRowContext(ctx, "SELECT count(*) FROM settings WHERE key='committed' AND value='kept'").Scan(&written); err != nil {
		t.Fatal(err)
	}
	if err = s.QueryRowContext(ctx, "SELECT count(*) FROM settings WHERE key LIKE 'unfinished-%'").Scan(&uncommitted); err != nil {
		t.Fatal(err)
	}
	if err = s.QueryRowContext(ctx, "PRAGMA synchronous").Scan(&syncMode); err != nil {
		t.Fatal(err)
	}
	if written != 1 || uncommitted != 0 || syncMode != 2 {
		t.Fatalf("wrong state after reopening: %d committed, %d unfinished, synchronous=%d", written, uncommitted, syncMode)
	}
}

func TestRosterImportRetryAndConflictRollback(t *testing.T) {
	ctx := context.Background()
	s, err := Open(ctx, filepath.Join(t.TempDir(), "roster.db"), "mock")
	if err != nil {
		t.Fatal(err)
	}
	defer s.DB.Close()
	now := time.Now()
	if err = s.SeedDemo(ctx, "student-hash", "teacher-hash", now); err != nil {
		t.Fatal(err)
	}
	teacher, err := s.UserByUsername(ctx, "admin")
	if err != nil {
		t.Fatal(err)
	}
	classes, err := s.Classes(ctx, teacher.ID)
	if err != nil || len(classes) != 1 {
		t.Fatalf("class fixture = %v, %v", classes, err)
	}
	class := classes[0].ID
	data := []Member{{"270001", "同学甲"}, {"270002", "同学乙"}}
	if result, err := s.AddMembers(ctx, teacher.ID, class, data); err != nil || result.Added != 2 {
		t.Fatalf("first import = %+v, %v", result, err)
	}
	if result, err := s.AddMembers(ctx, teacher.ID, class, data); err != nil || result.Existing != 2 || result.Added != 0 {
		t.Fatalf("replayed import = %+v, %v", result, err)
	}
	_, err = s.AddMembers(ctx, teacher.ID, class, []Member{{"270003", "同学丙"}, {"270001", "异名记录"}})
	var conflict *RosterConflict
	if !errors.As(err, &conflict) || conflict.Number != "270001" {
		t.Fatalf("import conflict = %v", err)
	}
	if result, err := s.AddMembers(ctx, teacher.ID, class, []Member{{"270003", "同学丙"}}); err != nil || result.Added != 1 {
		t.Fatalf("failed batch left new members = %+v, %v", result, err)
	}
}

func TestReleaseSeatAndStartingPaymentAreExclusive(t *testing.T) {
	ctx := context.Background()
	s, err := Open(ctx, filepath.Join(t.TempDir(), "release.db"), "mock")
	if err != nil {
		t.Fatal(err)
	}
	defer s.DB.Close()
	now := time.Now()
	if err = s.SeedDemo(ctx, "student-hash", "teacher-hash", now); err != nil {
		t.Fatal(err)
	}
	student, err := s.UserByUsername(ctx, "student")
	if err != nil {
		t.Fatal(err)
	}
	for _, exam := range []string{"EX-2601", "EX-2602", "EX-2603"} {
		order, err := s.Enroll(ctx, student.ID, exam, "mock", now)
		if err != nil {
			t.Fatal(err)
		}
		if err = s.ReleaseSeat(ctx, student.ID+1, order.ID); !errors.Is(err, sql.ErrNoRows) {
			t.Fatalf("released another student's seat: %v", err)
		}
		release, payment := make(chan error, 1), make(chan error, 1)
		go func() { release <- s.ReleaseSeat(ctx, student.ID, order.ID) }()
		go func() { payment <- s.MarkStarted(ctx, order.ID, student.ID, now) }()
		released, started := <-release, <-payment
		switch {
		case released == nil && errors.Is(started, sql.ErrNoRows):
			replacement, err := s.Enroll(ctx, student.ID, exam, "mock", now)
			if err != nil || replacement.ID == order.ID || replacement.Registration != order.Registration {
				t.Fatalf("replacement = %+v, %v", replacement, err)
			}
			if err = s.ReleaseSeat(ctx, student.ID, order.ID); err != nil {
				t.Fatalf("repeat release = %v", err)
			}
			if current, err := s.Order(ctx, student.ID, replacement.ID); err != nil || current.State != "pending" {
				t.Fatalf("repeat release touched replacement = %+v, %v", current, err)
			}
		case started == nil && errors.Is(released, ErrPaymentStarted):
			if current, err := s.Order(ctx, student.ID, order.ID); err != nil || current.State != "pending" || !current.Started {
				t.Fatalf("started order = %+v, %v", current, err)
			}
		default:
			t.Fatalf("release = %v, payment start = %v", released, started)
		}
	}
}
