package store

import (
	"context"
	"database/sql"
	"errors"
)

type ContestCache struct {
	Source                string
	Body                  string
	SyncedAt, AttemptedAt int64
	Failed                bool
}

func (s *Store) ContestCaches(ctx context.Context) ([]ContestCache, error) {
	rows, err := s.QueryContext(ctx, `SELECT source,body,synced_at,attempted_at,failed FROM contest_cache ORDER BY source`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	result := []ContestCache{}
	for rows.Next() {
		var c ContestCache
		if err := rows.Scan(&c.Source, &c.Body, &c.SyncedAt, &c.AttemptedAt, &c.Failed); err != nil {
			return nil, err
		}
		result = append(result, c)
	}
	return result, rows.Err()
}

func (s *Store) SaveContestCache(ctx context.Context, c ContestCache) error {
	if c.Failed {
		_, err := s.ExecContext(ctx, `INSERT INTO contest_cache(source,body,synced_at,attempted_at,failed) VALUES(?, '', 0, ?, 1)
 ON CONFLICT(source) DO UPDATE SET attempted_at=excluded.attempted_at,failed=1`, c.Source, c.AttemptedAt)
		return err
	}
	_, err := s.ExecContext(ctx, `INSERT INTO contest_cache(source,body,synced_at,attempted_at,failed) VALUES(?,?,?,?,0)
 ON CONFLICT(source) DO UPDATE SET body=excluded.body,synced_at=excluded.synced_at,attempted_at=excluded.attempted_at,failed=0`, c.Source, c.Body, c.SyncedAt, c.AttemptedAt)
	return err
}

var ErrContestLimit = errors.New("收藏赛事不能超过 100 个")

func (s *Store) SaveContest(ctx context.Context, student int64, id, body string) error {
	if id == "" {
		return errors.New("赛事编号不能为空")
	}
	return s.Transaction(ctx, func(tx *sql.Tx) error {
		var found int
		if err := tx.QueryRowContext(ctx, `SELECT 1 FROM users WHERE id=? AND role='student'`, student).Scan(&found); err != nil {
			return err
		}
		if body == "" {
			_, err := tx.ExecContext(ctx, `DELETE FROM saved_contests WHERE student_id=? AND id=?`, student, id)
			return err
		}
		var count, exists int
		if err := tx.QueryRowContext(ctx, `SELECT COUNT(*),COUNT(CASE WHEN id=? THEN 1 END) FROM saved_contests WHERE student_id=?`, id, student).Scan(&count, &exists); err != nil {
			return err
		}
		if count >= 100 && exists == 0 {
			return ErrContestLimit
		}
		_, err := tx.ExecContext(ctx, `INSERT INTO saved_contests(student_id,id,body) VALUES(?,?,?) ON CONFLICT(student_id,id) DO UPDATE SET body=excluded.body`, student, id, body)
		return err
	})
}

func (s *Store) SavedContests(ctx context.Context, student int64) (map[string]string, error) {
	var found int
	if err := s.QueryRowContext(ctx, `SELECT 1 FROM users WHERE id=? AND role='student'`, student).Scan(&found); err != nil {
		return nil, err
	}
	rows, err := s.QueryContext(ctx, `SELECT id,body FROM saved_contests WHERE student_id=?`, student)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	result := map[string]string{}
	for rows.Next() {
		var id, body string
		if err := rows.Scan(&id, &body); err != nil {
			return nil, err
		}
		result[id] = body
	}
	return result, rows.Err()
}

func (s *Store) ContestInterests(ctx context.Context, id int64) (string, error) {
	var terms string
	err := s.QueryRowContext(ctx, "SELECT keywords FROM contest_interests WHERE student_id=?", id).Scan(&terms)
	if errors.Is(err, sql.ErrNoRows) {
		return "", nil
	}
	return terms, err
}

func (s *Store) SetContestInterests(ctx context.Context, id int64, terms string) error {
	if terms == "" {
		_, err := s.ExecContext(ctx, "DELETE FROM contest_interests WHERE student_id=?", id)
		return err
	}
	res, err := s.ExecContext(ctx, `INSERT INTO contest_interests(student_id,keywords)
 SELECT id,? FROM users WHERE id=? AND role='student'
 ON CONFLICT(student_id) DO UPDATE SET keywords=excluded.keywords`, terms, id)
	return requireChange(res, err)
}
