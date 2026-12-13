package store

import (
	"context"
	"strings"
)

type ExamProgress struct {
	Registration, OrderID, State string
	Expires                      int64
	Review                       bool
}

// ExamProgresses returns the caller's registrations for only the displayed exams.
func (s *Store) ExamProgresses(ctx context.Context, student int64, exams []Exam) (map[string]ExamProgress, error) {
	progress := make(map[string]ExamProgress, len(exams))
	if len(exams) == 0 {
		return progress, nil
	}
	args := make([]any, 1, len(exams)+1)
	args[0] = student
	for _, exam := range exams {
		args = append(args, exam.ID)
	}
	placeholders := strings.Repeat("?,", len(exams)-1) + "?"
	rows, err := s.QueryContext(ctx, `SELECT r.exam_id,r.id,r.state,COALESCE(o.id,''),COALESCE(o.expires_at,0),COALESCE(o.provider='wechat' AND o.gateway_started=1 AND o.code_url IS NULL,0) OR EXISTS(SELECT 1 FROM mock_charges WHERE order_id=o.id)
		FROM registrations r LEFT JOIN orders o ON o.registration_id=r.id AND o.state IN ('pending','paid')
		WHERE r.student_id=? AND r.exam_id IN (`+placeholders+`)`, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	for rows.Next() {
		var id string
		var item ExamProgress
		if err = rows.Scan(&id, &item.Registration, &item.State, &item.OrderID, &item.Expires, &item.Review); err != nil {
			return nil, err
		}
		progress[id] = item
	}
	return progress, rows.Err()
}
