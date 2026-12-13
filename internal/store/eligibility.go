package store

import (
	"context"
	"database/sql"
	"errors"
)

var ErrExamScope = errors.New("报名范围不匹配")

type queryRower interface {
	QueryRowContext(context.Context, string, ...any) *sql.Row
}

func canEnroll(ctx context.Context, q queryRower, student int64, exam string) (bool, error) {
	var allowed bool
	err := q.QueryRowContext(ctx, `SELECT EXISTS (
		SELECT 1 FROM users u WHERE u.id=? AND u.role='student' AND (
			NOT EXISTS (SELECT 1 FROM exam_class_scope WHERE exam_id=e.id)
			OR EXISTS (
				SELECT 1 FROM exam_class_scope sc
				JOIN classes c ON c.id=sc.class_id AND c.teacher_id=e.teacher_id
				JOIN class_members m ON m.class_id=c.id AND m.student_no=u.student_no
				WHERE sc.exam_id=e.id
			)
		)) FROM exams e WHERE e.id=?`, student, exam).Scan(&allowed)
	return allowed, err
}

func (s *Store) CanEnroll(ctx context.Context, student int64, exam string) (bool, error) {
	return canEnroll(ctx, s.DB, student, exam)
}
