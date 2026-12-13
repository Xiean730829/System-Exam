package store

import "context"

// ExamAccessSummary contains only information the current teacher can use.
// Approval references and other teachers' appointments remain private.
type ExamAccessSummary struct {
	TermID, End                       int64
	Campus, RosterExport, GradeExport bool
}

func (s *Store) AccessSummary(ctx context.Context, teacher int64, exam string) (ExamAccessSummary, error) {
	var a ExamAccessSummary
	err := s.QueryRowContext(ctx, `SELECT t.id, t.duty='campus',
        CASE WHEN g.ends_at IS NULL THEN COALESCE(t.ends_at,0)
             WHEN t.ends_at IS NULL THEN g.ends_at ELSE min(t.ends_at,g.ends_at) END,
        EXISTS(SELECT 1 FROM exam_grants r WHERE r.exam_id=e.id AND r.term_id=t.id AND r.action='export_roster'
          AND r.revoked_at IS NULL AND r.starts_at<=unixepoch() AND (r.ends_at IS NULL OR r.ends_at>unixepoch())),
        EXISTS(SELECT 1 FROM exam_grants r WHERE r.exam_id=e.id AND r.term_id=t.id AND r.action='export_grades'
          AND r.revoked_at IS NULL AND r.starts_at<=unixepoch() AND (r.ends_at IS NULL OR r.ends_at>unixepoch()))
      FROM exams e JOIN exam_grants g ON g.exam_id=e.id AND g.action='owner'
      JOIN teaching_terms t ON t.id=g.term_id AND t.teacher_id=e.teacher_id
      WHERE e.id=? AND `+teacherExamAccess+`
        AND t.revoked_at IS NULL AND t.starts_at<=unixepoch() AND (t.ends_at IS NULL OR t.ends_at>unixepoch())
        AND g.revoked_at IS NULL AND g.starts_at<=unixepoch() AND (g.ends_at IS NULL OR g.ends_at>unixepoch())`, exam, teacher).Scan(&a.TermID, &a.Campus, &a.End, &a.RosterExport, &a.GradeExport)
	return a, err
}
