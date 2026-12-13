package store

import (
	"context"
	"errors"
	"fmt"
	"path/filepath"
	"testing"
)

func TestContestCaches(t *testing.T) {
	ctx := context.Background()
	db, err := Open(ctx, filepath.Join(t.TempDir(), "exam.db"), "mock")
	if err != nil {
		t.Fatal(err)
	}
	defer db.DB.Close()
	if err = db.SaveContestCache(ctx, ContestCache{Source: "a", Body: `[{"id":"one"}]`, SyncedAt: 10, AttemptedAt: 11}); err != nil {
		t.Fatal(err)
	}
	if err = db.SaveContestCache(ctx, ContestCache{Source: "a", Body: "bad", SyncedAt: 99, AttemptedAt: 20, Failed: true}); err != nil {
		t.Fatal(err)
	}
	if err = db.SaveContestCache(ctx, ContestCache{Source: "b", Body: "bad", SyncedAt: 99, AttemptedAt: 21, Failed: true}); err != nil {
		t.Fatal(err)
	}
	got, err := db.ContestCaches(ctx)
	if err != nil || len(got) != 2 {
		t.Fatalf("cache: %+v %v", got, err)
	}
	if got[0] != (ContestCache{Source: "a", Body: `[{"id":"one"}]`, SyncedAt: 10, AttemptedAt: 20, Failed: true}) || got[1] != (ContestCache{Source: "b", AttemptedAt: 21, Failed: true}) {
		t.Fatalf("failure lost cache: %+v", got)
	}
	if err = db.SaveContestCache(ctx, ContestCache{Source: "a", Body: `[]`, SyncedAt: 30, AttemptedAt: 31}); err != nil {
		t.Fatal(err)
	}
	got, err = db.ContestCaches(ctx)
	if err != nil || got[0] != (ContestCache{Source: "a", Body: `[]`, SyncedAt: 30, AttemptedAt: 31}) {
		t.Fatalf("recovery: %+v %v", got, err)
	}
}

func TestSavedContests(t *testing.T) {
	ctx := context.Background()
	db, err := Open(ctx, filepath.Join(t.TempDir(), "exam.db"), "mock")
	if err != nil {
		t.Fatal(err)
	}
	defer db.DB.Close()
	for _, u := range []User{{Username: "s", Name: "s", Email: "s@example.invalid", Role: "student", StudentNo: "1", Password: "h"}, {Username: "other", Name: "other", Email: "o@example.invalid", Role: "student", StudentNo: "2", Password: "h"}, {Username: "t", Name: "t", Email: "t@example.invalid", Role: "teacher", Password: "h"}} {
		if err := db.CreateUser(ctx, u); err != nil {
			t.Fatal(err)
		}
	}
	for i := 0; i < 100; i++ {
		if err := db.SaveContest(ctx, 1, fmt.Sprint(i), `{"name":"old"}`); err != nil {
			t.Fatal(err)
		}
	}
	if err := db.SaveContest(ctx, 1, "100", `{}`); !errors.Is(err, ErrContestLimit) {
		t.Fatalf("limit: %v", err)
	}
	if err := db.SaveContest(ctx, 1, "0", `{"name":"new"}`); err != nil {
		t.Fatal(err)
	}
	got, err := db.SavedContests(ctx, 1)
	if err != nil || len(got) != 100 || got["0"] != `{"name":"new"}` {
		t.Fatalf("saved: %v %v", got, err)
	}
	if err := db.SaveContest(ctx, 1, "0", ""); err != nil {
		t.Fatal(err)
	}
	if err := db.SaveContest(ctx, 1, "0", ""); err != nil {
		t.Fatal(err)
	}
	if err := db.SaveContest(ctx, 1, "100", `{}`); err != nil {
		t.Fatal(err)
	}
	other, err := db.SavedContests(ctx, 2)
	if err != nil || len(other) != 0 {
		t.Fatalf("isolation: %v %v", other, err)
	}
	if err := db.SaveContest(ctx, 3, "x", `{}`); err == nil {
		t.Fatal("teacher saved contest")
	}
	if err := db.SaveContest(ctx, 3, "x", ""); err == nil {
		t.Fatal("teacher deleted contest")
	}
	if _, err := db.SavedContests(ctx, 3); err == nil {
		t.Fatal("teacher read contests")
	}
}
