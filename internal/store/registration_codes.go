package store

import (
	"context"
	"crypto/subtle"
	"database/sql"
	"errors"
	"time"
)

const RegistrationCodeLifetime = 10 * time.Minute

var ErrRegistrationCode = errors.New("验证码无效、已过期或尝试次数已用尽")

func (s *Store) SaveRegistrationCode(ctx context.Context, email, digest string, now time.Time) error {
	result, err := s.ExecContext(ctx, `INSERT INTO registration_codes(email,code_hash,issued_at,expires_at) VALUES(?,?,?,?)
		ON CONFLICT(email) DO UPDATE SET code_hash=excluded.code_hash, issued_at=excluded.issued_at,
		expires_at=excluded.expires_at, attempts=0 WHERE registration_codes.issued_at<=?`,
		email, digest, now.Unix(), now.Add(RegistrationCodeLifetime).Unix(), now.Add(-time.Minute).Unix())
	return requireChange(result, err)
}

func (s *Store) DiscardRegistrationCode(ctx context.Context, email, digest string) error {
	_, err := s.ExecContext(ctx, "DELETE FROM registration_codes WHERE email=? AND code_hash=?", email, digest)
	return err
}

func (s *Store) RegisterStudent(ctx context.Context, u User, digest string, now time.Time) error {
	verified := false
	err := s.Transaction(ctx, func(tx *sql.Tx) error {
		var stored string
		err := tx.QueryRowContext(ctx, `UPDATE registration_codes SET attempts=attempts+1
			WHERE email=? AND expires_at>? AND attempts<5 RETURNING code_hash`, u.Email, now.Unix()).Scan(&stored)
		if errors.Is(err, sql.ErrNoRows) {
			return nil
		}
		if err != nil {
			return err
		}
		if subtle.ConstantTimeCompare([]byte(stored), []byte(digest)) != 1 {
			return nil
		}
		verified = true
		// Self-registration verifies email ownership. School IDs are assigned by staff.
		result, err := tx.ExecContext(ctx, `INSERT INTO users(username,name,email,student_no,role,password_hash)
			VALUES(?,?,?,?,'student',?) ON CONFLICT DO NOTHING`, u.Username, u.Name, u.Email, ID("R-")[:24], u.Password)
		if err = requireChange(result, err); errors.Is(err, sql.ErrNoRows) {
			return ErrConflict
		}
		if err != nil {
			return err
		}
		_, err = tx.ExecContext(ctx, "DELETE FROM registration_codes WHERE email=?", u.Email)
		return err
	})
	if err == nil && !verified {
		return ErrRegistrationCode
	}
	return err
}
