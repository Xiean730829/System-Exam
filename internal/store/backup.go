package store

import (
	"context"
	"database/sql"
	"errors"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"time"
)

func CheckDatabase(ctx context.Context, path string) error {
	abs, err := filepath.Abs(path)
	if err != nil {
		return err
	}
	uri := sqliteFileURI(abs)
	uri.RawQuery = "mode=ro"
	db, err := sql.Open("sqlite", uri.String())
	if err != nil {
		return err
	}
	defer db.Close()
	db.SetMaxOpenConns(1)
	var result string
	if err = db.QueryRowContext(ctx, "PRAGMA quick_check").Scan(&result); err != nil {
		return err
	}
	if result != "ok" {
		return errors.New("SQLite 完整性检查未通过")
	}
	rows, err := db.QueryContext(ctx, "PRAGMA foreign_key_check")
	if err != nil {
		return err
	}
	defer rows.Close()
	if rows.Next() {
		return errors.New("SQLite 外键检查未通过")
	}
	return rows.Err()
}

func (s *Store) Backup(ctx context.Context, directory string, now time.Time) (string, error) {
	abs, err := filepath.Abs(directory)
	if err != nil {
		return "", err
	}
	if err = os.MkdirAll(abs, 0700); err != nil {
		return "", err
	}
	f, err := os.CreateTemp(abs, "system-exam-"+now.UTC().Format("20060102T150405Z")+"-*.partial")
	if err != nil {
		return "", err
	}
	partial := f.Name()
	defer os.Remove(partial)
	if err = f.Close(); err != nil {
		return "", err
	}
	uri := sqliteFileURI(partial)
	if _, err = s.ExecContext(ctx, "VACUUM INTO ?", uri.String()); err != nil {
		return "", err
	}
	if err = clearBackupAccess(ctx, uri); err != nil {
		return "", err
	}
	if err = CheckDatabase(ctx, partial); err != nil {
		return "", err
	}
	if err = ctx.Err(); err != nil {
		return "", err
	}
	// Only publish a completed, checked snapshot to the generated path.
	path := strings.TrimSuffix(partial, ".partial") + ".db"
	if _, err = os.Lstat(path); !errors.Is(err, os.ErrNotExist) {
		if err == nil {
			err = os.ErrExist
		}
		return "", err
	}
	if err = os.Rename(partial, path); err != nil {
		return "", err
	}
	return path, nil
}

func clearBackupAccess(ctx context.Context, uri url.URL) error {
	uri.RawQuery = "mode=rw&_pragma=journal_mode(DELETE)&_pragma=synchronous(FULL)"
	copy, err := sql.Open("sqlite", uri.String())
	if err != nil {
		return err
	}
	defer copy.Close()
	// A restored snapshot must not revive old sessions, reset links or unused codes.
	db := &Store{copy}
	return db.Transaction(ctx, func(tx *sql.Tx) error {
		for _, statement := range []string{"DELETE FROM sessions", "DELETE FROM reset_tokens", "DELETE FROM registration_codes"} {
			if _, err := tx.ExecContext(ctx, statement); err != nil {
				return err
			}
		}
		return nil
	})
}
