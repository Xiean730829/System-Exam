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

func TestTOTPChallengeReplayAndRevocation(t *testing.T) {
	ctx := context.Background()
	db, e := Open(ctx, filepath.Join(t.TempDir(), "db.sqlite"), "mock")
	if e != nil {
		t.Fatal(e)
	}
	defer db.DB.Close()
	e = db.CreateUser(ctx, User{Username: "teacher", Name: "Teacher", Email: "t@example.test", Role: "teacher", Password: "hash"})
	if e != nil {
		t.Fatal(e)
	}
	u, e := db.UserByUsername(ctx, "teacher")
	if e != nil {
		t.Fatal(e)
	}
	if e = db.BindTOTP(ctx, u.ID, []byte("encrypted"), 1); e != nil {
		t.Fatal(e)
	}
	now := time.Now()
	for _, token := range []string{"a", "b"} {
		if e = db.NewTOTPChallenge(ctx, u.ID, u.Password, token, "", now); e != nil {
			t.Fatal(e)
		}
	} // second challenge invalidates first
	if _, _, _, e = db.ClaimChallenge(ctx, "a", now); !errors.Is(e, sql.ErrNoRows) {
		t.Fatal(e)
	}
	if _, _, _, e = db.ClaimChallenge(ctx, "b", now); e != nil {
		t.Fatal(e)
	}
	var wg sync.WaitGroup
	results := make(chan error, 2)
	for i := 0; i < 2; i++ {
		wg.Add(1)
		go func() { defer wg.Done(); results <- db.CompleteChallenge(ctx, "b", u.ID, 2, "session", "", now) }()
	}
	wg.Wait()
	close(results)
	success := 0
	for e := range results {
		if e == nil {
			success++
		}
	}
	if success != 1 {
		t.Fatalf("successes: %d", success)
	}
	if e = db.NewTOTPChallenge(ctx, u.ID, u.Password, "c", "", now); e != nil {
		t.Fatal(e)
	}
	if _, _, _, e = db.ClaimChallenge(ctx, "c", now); e != nil {
		t.Fatal(e)
	}
	if e = db.CompleteChallenge(ctx, "c", u.ID, 2, "session2", "", now); !errors.Is(e, sql.ErrNoRows) {
		t.Fatal("replay", e)
	}
	if e = db.BindTOTP(ctx, u.ID, []byte("new"), 3); e != nil {
		t.Fatal(e)
	}
	if _, e = db.SessionUser(ctx, "session", now); !errors.Is(e, sql.ErrNoRows) {
		t.Fatal("session not revoked", e)
	}
}
