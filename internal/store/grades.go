package store

import (
	"context"
	"database/sql"
	"errors"
	"time"
)

type GradeRelease struct {
	Confirmed, Pending, Graded int
	Revision                   int64
}

func (s *Store) GradeRelease(ctx context.Context, teacher int64, exam string) (GradeRelease, error) {
	var release GradeRelease
	err := s.QueryRowContext(ctx, `SELECT t.confirmed,t.registered-t.confirmed,
		(SELECT COUNT(*) FROM grades g JOIN registrations r ON r.id=g.registration_id
		  WHERE r.exam_id=t.exam_id AND r.state='confirmed'),
		(SELECT COALESCE(MAX(a.id),0) FROM grade_activity a WHERE a.exam_id=t.exam_id)
		FROM exam_statistics t JOIN exams e ON e.id=t.exam_id WHERE `+teacherExamAccess+` AND e.id=?`,
		teacher, exam).Scan(&release.Confirmed, &release.Pending, &release.Graded, &release.Revision)
	return release, err
}

type GradeEvent struct {
	Action, Registration string
	Occurred             int64
}

func (s *Store) GradeEvents(ctx context.Context, teacher int64, exam string) ([]GradeEvent, error) {
	rows, err := s.QueryContext(ctx, `SELECT a.action,COALESCE(a.registration_id,''),a.occurred_at
		FROM grade_activity a JOIN exams e ON e.id=a.exam_id
		WHERE `+teacherExamAccess+` AND a.exam_id=? ORDER BY a.id DESC LIMIT 12`, teacher, exam)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var events []GradeEvent
	for rows.Next() {
		var event GradeEvent
		if err = rows.Scan(&event.Action, &event.Registration, &event.Occurred); err != nil {
			return nil, err
		}
		events = append(events, event)
	}
	return events, rows.Err()
}

const gradeRevision = "(SELECT COALESCE(MAX(id),0) FROM grade_activity WHERE registration_id=r.id)"

var ErrGradeChanged = errors.New("成绩草稿已更新")

func (s *Store) SaveGrade(ctx context.Context, teacher int64, exam, registration string, score int, expectedRevision int64, now time.Time) error {
	return s.Transaction(ctx, func(tx *sql.Tx) error {
		var current sql.NullInt64
		var revision int64
		err := tx.QueryRowContext(ctx, `SELECT g.score,`+gradeRevision+` FROM registrations r
			JOIN exams e ON e.id=r.exam_id LEFT JOIN grades g ON g.registration_id=r.id
			WHERE r.id=? AND e.id=? AND `+teacherExamAccess+` AND r.state='confirmed'
			AND e.ends_at<=? AND e.published_at IS NULL`, registration, exam, teacher, now.Unix()).Scan(&current, &revision)
		if err != nil {
			return err
		}
		if current.Valid && current.Int64 == int64(score) {
			return nil
		}
		if revision != expectedRevision {
			return ErrGradeChanged
		}
		if _, err = tx.ExecContext(ctx, `INSERT INTO grades(registration_id,score,updated_at) VALUES(?,?,?)
			ON CONFLICT(registration_id) DO UPDATE SET score=excluded.score,updated_at=excluded.updated_at`, registration, score, now.Unix()); err != nil {
			return err
		}
		_, err = tx.ExecContext(ctx, `INSERT INTO grade_activity(exam_id,teacher_id,registration_id,action,occurred_at)
			VALUES(?,?,?,'grade_saved',?)`, exam, teacher, registration, now.Unix())
		return err
	})
}

var ErrSessionExpired = errors.New("教师会话已失效")

func (s *Store) Publish(ctx context.Context, teacher int64, tokenHash, exam string, revision int64, now time.Time) error {
	return s.Transaction(ctx, func(tx *sql.Tx) error {
		var active bool
		if err := tx.QueryRowContext(ctx, `SELECT EXISTS(SELECT 1 FROM sessions s JOIN users u ON u.id=s.user_id
			WHERE s.token_hash=? AND u.id=? AND u.role='teacher' AND s.expires_at>?)`, tokenHash, teacher, now.Unix()).Scan(&active); err != nil {
			return err
		}
		if !active {
			return ErrSessionExpired
		}
		// Verify the reviewed revision and completeness within the same write transaction.
		result, err := tx.ExecContext(ctx, `UPDATE exams AS e SET published_at=?
			WHERE e.id=? AND `+teacherExamAccess+` AND ends_at<=? AND published_at IS NULL
			AND (SELECT COALESCE(MAX(id),0) FROM grade_activity WHERE exam_id=e.id)=?
			AND NOT EXISTS (SELECT 1 FROM registrations WHERE exam_id=e.id AND state='pending')
			AND EXISTS (SELECT 1 FROM registrations WHERE exam_id=e.id AND state='confirmed')
			AND NOT EXISTS (SELECT 1 FROM registrations r LEFT JOIN grades g ON g.registration_id=r.id
				WHERE r.exam_id=e.id AND r.state='confirmed' AND g.registration_id IS NULL)`,
			now.Unix(), exam, teacher, now.Unix(), revision)
		if err = requireChange(result, err); err != nil {
			return err
		}
		_, err = tx.ExecContext(ctx, `INSERT INTO grade_activity(exam_id,teacher_id,action,occurred_at)
			VALUES(?,?,'grades_published',?)`, exam, teacher, now.Unix())
		return err
	})
}
