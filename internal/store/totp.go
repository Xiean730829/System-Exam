package store

import (
	"context"
	"database/sql"
	"time"
)

func (s *Store) TOTPSecret(ctx context.Context, id int64) ([]byte, error) {
	var b []byte
	e := s.QueryRowContext(ctx, "SELECT secret FROM teacher_totp WHERE user_id=?", id).Scan(&b)
	return b, e
}
func (s *Store) BindTOTP(ctx context.Context, id int64, secret []byte, step int64) error {
	return s.Transaction(ctx, func(tx *sql.Tx) error {
		res, e := tx.ExecContext(ctx, `INSERT INTO teacher_totp(user_id,secret,last_step) SELECT id,?,? FROM users WHERE id=? AND role='teacher' ON CONFLICT(user_id) DO UPDATE SET secret=excluded.secret,last_step=excluded.last_step`, secret, step, id)
		if e = requireChange(res, e); e != nil {
			return e
		}
		return revokeAccountAccess(ctx, tx, id)
	})
}
func (s *Store) NewTOTPChallenge(ctx context.Context, id int64, password, token, back string, now time.Time) error {
	return s.Transaction(ctx, func(tx *sql.Tx) error {
		if _, e := tx.ExecContext(ctx, "DELETE FROM teacher_challenges WHERE expires_at<=? OR user_id=?", now.Unix(), id); e != nil {
			return e
		}
		res, e := tx.ExecContext(ctx, `INSERT INTO teacher_challenges(token_hash,user_id,password_hash,expires_at,return_to) SELECT ?,id,password_hash,?,? FROM users WHERE id=? AND role='teacher' AND password_hash=? AND EXISTS(SELECT 1 FROM teacher_totp WHERE user_id=users.id)`, token, now.Add(2*time.Minute).Unix(), back, id, password)
		return requireChange(res, e)
	})
}
func (s *Store) Challenge(ctx context.Context, token string, now time.Time) (int64, []byte, string, error) {
	var id int64
	var b []byte
	var back string
	e := s.QueryRowContext(ctx, `SELECT c.user_id,t.secret,c.return_to FROM teacher_challenges c JOIN teacher_totp t ON t.user_id=c.user_id JOIN users u ON u.id=c.user_id AND u.password_hash=c.password_hash AND u.role='teacher' WHERE c.token_hash=? AND c.expires_at>? AND c.attempts<5`, token, now.Unix()).Scan(&id, &b, &back)
	return id, b, back, e
}
func (s *Store) CompleteChallenge(ctx context.Context, token string, id, step int64, session, previous string, now time.Time) error {
	return s.Transaction(ctx, func(tx *sql.Tx) error {
		res, e := tx.ExecContext(ctx, `UPDATE teacher_totp SET last_step=? WHERE user_id=? AND last_step<? AND EXISTS(SELECT 1 FROM teacher_challenges c JOIN users u ON u.id=c.user_id AND u.password_hash=c.password_hash AND u.role='teacher' WHERE c.token_hash=? AND c.user_id=? AND c.expires_at>? AND c.attempts<=5)`, step, id, step, token, id, now.Unix())
		if e = requireChange(res, e); e != nil {
			return e
		}
		if _, e = tx.ExecContext(ctx, "DELETE FROM teacher_challenges WHERE token_hash=?", token); e != nil {
			return e
		}
		if previous != "" {
			if _, e = tx.ExecContext(ctx, "DELETE FROM sessions WHERE token_hash=?", previous); e != nil {
				return e
			}
		}
		_, e = tx.ExecContext(ctx, "INSERT INTO sessions(token_hash,user_id,expires_at) VALUES(?,?,?)", session, id, now.Add(2*time.Hour).Unix())
		return e
	})
}

func (s *Store) ClaimChallenge(ctx context.Context, token string, now time.Time) (int64, []byte, string, error) {
	var id int64
	var secret []byte
	var back string
	err := s.Transaction(ctx, func(tx *sql.Tx) error {
		res, e := tx.ExecContext(ctx, `UPDATE teacher_challenges SET attempts=attempts+1 WHERE token_hash=? AND expires_at>? AND attempts<5`, token, now.Unix())
		if e = requireChange(res, e); e != nil {
			return e
		}
		return tx.QueryRowContext(ctx, `SELECT c.user_id,t.secret,c.return_to FROM teacher_challenges c JOIN teacher_totp t ON t.user_id=c.user_id JOIN users u ON u.id=c.user_id AND u.password_hash=c.password_hash AND u.role='teacher' WHERE c.token_hash=?`, token).Scan(&id, &secret, &back)
	})
	return id, secret, back, err
}

// RevokeUnboundTeacherSessions removes sessions issued before mandatory MFA enrollment.
func (s *Store) RevokeUnboundTeacherSessions(ctx context.Context) error {
	_, err := s.ExecContext(ctx, `DELETE FROM sessions WHERE user_id IN (SELECT u.id FROM users u WHERE u.role='teacher' AND NOT EXISTS (SELECT 1 FROM teacher_totp t WHERE t.user_id=u.id))`)
	return err
}
