package store

import (
	"context"
	"database/sql"
)

func (s *Store) ChangePassword(ctx context.Context, user int64, oldHash, newHash string) error {
	return s.Transaction(ctx, func(tx *sql.Tx) error {
		result, err := tx.ExecContext(ctx, "UPDATE users SET password_hash=? WHERE id=? AND password_hash=?", newHash, user, oldHash)
		if err = requireChange(result, err); err != nil {
			return err
		}
		return revokeAccountAccess(ctx, tx, user)
	})
}

func revokeAccountAccess(ctx context.Context, tx *sql.Tx, user int64) error {
	if _, err := tx.ExecContext(ctx, "DELETE FROM teacher_challenges WHERE user_id=?", user); err != nil {
		return err
	}
	if _, err := tx.ExecContext(ctx, "DELETE FROM reset_tokens WHERE user_id=?", user); err != nil {
		return err
	}
	_, err := tx.ExecContext(ctx, "DELETE FROM sessions WHERE user_id=?", user)
	return err
}

func (s *Store) DeleteOtherSessions(ctx context.Context, user int64, currentTokenHash string) error {
	_, err := s.ExecContext(ctx, "DELETE FROM sessions WHERE user_id=? AND token_hash<>?", user, currentTokenHash)
	return err
}
