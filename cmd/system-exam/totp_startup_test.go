package main

import (
	"context"
	"database/sql"
	"errors"
	"path/filepath"
	"testing"
	"time"

	"github.com/Xiean730829/System-Exam/internal/store"
)

func TestRevokeLegacyTeacherSessions(t *testing.T) {
	ctx := context.Background()
	db, err := store.Open(ctx, filepath.Join(t.TempDir(), "exam.db"), "mock")
	if err != nil {
		t.Fatal(err)
	}
	defer db.DB.Close()
	for _, u := range []store.User{{Username: "student", Name: "Student", Email: "s@example.test", StudentNo: "S001", Role: "student", Password: "hash"}, {Username: "oldteacher", Name: "Old", Email: "o@example.test", Role: "teacher", Password: "hash"}, {Username: "boundteacher", Name: "Bound", Email: "b@example.test", Role: "teacher", Password: "hash"}} {
		if err = db.CreateUser(ctx, u); err != nil {
			t.Fatal(err)
		}
	}
	bound, err := db.UserByUsername(ctx, "boundteacher")
	if err != nil {
		t.Fatal(err)
	}
	if err = db.BindTOTP(ctx, bound.ID, []byte("encrypted"), 1); err != nil {
		t.Fatal(err)
	}
	for _, name := range []string{"student", "oldteacher", "boundteacher"} {
		u, e := db.UserByUsername(ctx, name)
		if e != nil {
			t.Fatal(e)
		}
		if e = db.CreateSession(ctx, u.ID, u.Password, name, "", time.Now().Add(time.Hour)); e != nil {
			t.Fatal(e)
		}
	}
	if err = revokeLegacyTeacherSessions(ctx, db, true); err != nil {
		t.Fatal(err)
	}
	for _, name := range []string{"student", "oldteacher", "boundteacher"} {
		if _, err = db.SessionUser(ctx, name, time.Now()); err != nil {
			t.Fatalf("demo session %s: %v", name, err)
		}
	}
	if err = revokeLegacyTeacherSessions(ctx, db, false); err != nil {
		t.Fatal(err)
	}
	if _, err = db.SessionUser(ctx, "oldteacher", time.Now()); !errors.Is(err, sql.ErrNoRows) {
		t.Fatalf("unbound session: %v", err)
	}
	for _, name := range []string{"student", "boundteacher"} {
		if _, err = db.SessionUser(ctx, name, time.Now()); err != nil {
			t.Fatalf("preserved session %s: %v", name, err)
		}
	}
}
