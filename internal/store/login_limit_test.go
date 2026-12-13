package store

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"path/filepath"
	"sync"
	"sync/atomic"
	"testing"
	"time"
)

func TestLoginFailureCooldownRestartAndSuccess(t *testing.T) {
	ctx := context.Background()
	path := filepath.Join(t.TempDir(), "login.db")
	db, err := Open(ctx, path, "mock")
	must(t, err)
	now := time.Unix(1800000000, 0)
	key := "account-hash"
	for i := 0; i < 5; i++ {
		token := fmt.Sprint(i)
		wait, err := db.ReserveLogin(ctx, key, token, now)
		if err != nil || wait != 0 {
			t.Fatalf("reserve %d: %d %v", i, wait, err)
		}
		must(t, db.FinishLogin(ctx, key, token, false, now))
	}
	wait, err := db.ReserveLogin(ctx, key, "blocked", now)
	if err != nil || wait != 1 {
		t.Fatalf("cooldown: %d %v", wait, err)
	}
	must(t, db.DB.Close())
	db, err = Open(ctx, path, "mock")
	must(t, err)
	defer db.DB.Close()
	wait, err = db.ReserveLogin(ctx, key, "blocked", now)
	if err != nil || wait != 1 {
		t.Fatalf("重启后冷却消失: %d %v", wait, err)
	}
	wait, err = db.ReserveLogin(ctx, key, "ok", now.Add(time.Second))
	if err != nil || wait != 0 {
		t.Fatal(wait, err)
	}
	must(t, db.FinishLogin(ctx, key, "ok", true, now.Add(time.Second)))
	var count int
	must(t, db.QueryRowContext(ctx, "SELECT COUNT(*) FROM login_attempts WHERE account_hash=?", key).Scan(&count))
	if count != 0 {
		t.Fatal("成功未清除")
	}
	for i := 0; i < 20; i++ {
		token := fmt.Sprint("success", i)
		wait, err = db.ReserveLogin(ctx, key, token, now)
		if err != nil || wait != 0 {
			t.Fatal(wait, err)
		}
		must(t, db.FinishLogin(ctx, key, token, true, now))
	}
}

func TestLoginReservationConcurrencyAndExpiration(t *testing.T) {
	ctx := context.Background()
	db, err := Open(ctx, filepath.Join(t.TempDir(), "race.db"), "mock")
	must(t, err)
	defer db.DB.Close()
	now := time.Now()
	var granted atomic.Int64
	var wg sync.WaitGroup
	for i := 0; i < 30; i++ {
		wg.Add(1)
		go func(i int) {
			defer wg.Done()
			wait, err := db.ReserveLogin(ctx, "same", fmt.Sprint(i), now)
			if err != nil {
				t.Error(err)
				return
			}
			if wait == 0 {
				granted.Add(1)
			}
		}(i)
	}
	wg.Wait()
	if granted.Load() != 1 {
		t.Fatalf("并发预占成功次数 %d", granted.Load())
	}
	var original string
	must(t, db.QueryRowContext(ctx, "SELECT lease_token FROM login_attempts WHERE account_hash='same'").Scan(&original))
	wait, err := db.ReserveLogin(ctx, "same", "replacement", now.Add(121*time.Second))
	if err != nil || wait != 0 {
		t.Fatal(wait, err)
	}
	if err = db.FinishLogin(ctx, "same", original, true, now.Add(121*time.Second)); err == nil {
		t.Fatal("过期请求完成了登录")
	}
	must(t, db.CancelLogin(ctx, "same", "replacement"))
	wait, err = db.ReserveLogin(ctx, "same", "after-cancel", now.Add(121*time.Second))
	if err != nil || wait != 0 {
		t.Fatal(wait, err)
	}
	must(t, db.FinishLogin(ctx, "same", "after-cancel", false, now.Add(121*time.Second)))
	var failures int
	must(t, db.QueryRowContext(ctx, "SELECT failures FROM login_attempts WHERE account_hash='same'").Scan(&failures))
	if failures != 1 {
		t.Fatalf("失败次数 %d", failures)
	}
}

func TestLoginLimitCapacityDoesNotCountFailure(t *testing.T) {
	ctx := context.Background()
	db, err := Open(ctx, filepath.Join(t.TempDir(), "capacity.db"), "mock")
	must(t, err)
	defer db.DB.Close()
	now := time.Now()
	err = db.Transaction(ctx, func(tx *sql.Tx) error {
		for i := 0; i < 4096; i++ {
			if _, err := tx.ExecContext(ctx, "INSERT INTO login_attempts(account_hash,last_failure) VALUES(?,?)", fmt.Sprint(i), now.Unix()); err != nil {
				return err
			}
		}
		return nil
	})
	must(t, err)
	if _, err = db.ReserveLogin(ctx, "extra", "lease", now); !errors.Is(err, ErrLoginLimitCapacity) {
		t.Fatalf("容量耗尽: %v", err)
	}
	var count int
	must(t, db.QueryRowContext(ctx, "SELECT COUNT(*) FROM login_attempts WHERE account_hash='extra'").Scan(&count))
	if count != 0 {
		t.Fatal("容量拒绝计入失败")
	}
}
