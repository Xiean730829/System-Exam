package store

import (
	"context"
	"database/sql"
	"errors"
	"time"
)

var ErrLoginLimitCapacity = errors.New("登录限流容量不足")

// ReserveLogin serializes password checks for an account across requests and restarts.
// A lease expires after a process failure; a live lease never counts as a password failure.
func (s *Store) ReserveLogin(ctx context.Context, key, token string, now time.Time) (int64, error) {
	var wait int64
	err := s.Transaction(ctx, func(tx *sql.Tx) error {
		n := now.Unix()
		if _, err := tx.ExecContext(ctx, `DELETE FROM login_attempts WHERE lease_until<=? AND last_failure<=?`, n, n-600); err != nil {
			return err
		}
		var failures int
		var last, cooldown, lease int64
		err := tx.QueryRowContext(ctx, `SELECT failures,last_failure,cooldown_until,lease_until FROM login_attempts WHERE account_hash=?`, key).Scan(&failures, &last, &cooldown, &lease)
		if errors.Is(err, sql.ErrNoRows) {
			var count int
			if err = tx.QueryRowContext(ctx, "SELECT COUNT(*) FROM login_attempts").Scan(&count); err != nil {
				return err
			}
			if count >= 4096 {
				return ErrLoginLimitCapacity
			}
			_, err = tx.ExecContext(ctx, `INSERT INTO login_attempts(account_hash,lease_token,lease_until) VALUES(?,?,?)`, key, token, n+120)
			return err
		}
		if err != nil {
			return err
		}
		if lease > n {
			wait = lease - n
			return nil
		}
		if cooldown > n {
			wait = cooldown - n
			return nil
		}
		if last <= n-600 {
			failures = 0
			last = 0
		}
		_, err = tx.ExecContext(ctx, `UPDATE login_attempts SET failures=?,last_failure=?,cooldown_until=0,lease_token=?,lease_until=? WHERE account_hash=?`, failures, last, token, n+120, key)
		return err
	})
	return wait, err
}

// FinishLogin commits a verified result only while this request owns the lease.
func (s *Store) FinishLogin(ctx context.Context, key, token string, success bool, now time.Time) error {
	return s.Transaction(ctx, func(tx *sql.Tx) error {
		if success {
			r, err := tx.ExecContext(ctx, "DELETE FROM login_attempts WHERE account_hash=? AND lease_token=? AND lease_until>?", key, token, now.Unix())
			return requireChange(r, err)
		}
		var failures int
		err := tx.QueryRowContext(ctx, "SELECT failures FROM login_attempts WHERE account_hash=? AND lease_token=? AND lease_until>?", key, token, now.Unix()).Scan(&failures)
		if err != nil {
			return err
		}
		failures++
		delay := int64(0)
		if failures >= 5 {
			delay = 1 << min(failures-5, 6)
			if delay > 60 {
				delay = 60
			}
		}
		r, err := tx.ExecContext(ctx, `UPDATE login_attempts SET failures=?,last_failure=?,cooldown_until=?,lease_token='',lease_until=0 WHERE account_hash=? AND lease_token=?`, failures, now.Unix(), now.Unix()+delay, key, token)
		return requireChange(r, err)
	})
}

func (s *Store) CancelLogin(ctx context.Context, key, token string) error {
	_, err := s.ExecContext(ctx, "UPDATE login_attempts SET lease_token='',lease_until=0 WHERE account_hash=? AND lease_token=?", key, token)
	return err
}
