package store

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"strings"
)

type ExamReport struct{ Registered, Confirmed, PaidCents int }

func (s *Store) Report(ctx context.Context, teacher int64, exam string) (ExamReport, error) {
	var r ExamReport
	err := s.QueryRowContext(ctx, "SELECT registered,confirmed,paid_cents FROM exam_statistics WHERE teacher_id=? AND exam_id=?", teacher, exam).Scan(&r.Registered, &r.Confirmed, &r.PaidCents)
	return r, err
}

type Entry struct {
	ID, StudentNo, Name, State string
	Fee                        int
	Score                      sql.NullInt64
	GradeRevision              int64
}
type EntryFilter struct {
	Search, State string
	Limit, Offset int
}

func (s *Store) Entries(ctx context.Context, teacher int64, exam string, f EntryFilter) ([]Entry, int, error) {
	from := " FROM registrations r JOIN exams e ON e.id=r.exam_id JOIN users u ON u.id=r.student_id LEFT JOIN grades g ON g.registration_id=r.id WHERE e.teacher_id=? AND e.id=?"
	args := []any{teacher, exam}
	if f.Search != "" {
		from += " AND (substr(u.name,1,length(?))=? OR r.id=? OR u.student_no=?)"
		args = append(args, f.Search, f.Search, strings.ToUpper(f.Search), f.Search)
	}
	if f.State != "" {
		from += " AND r.state=?"
		args = append(args, f.State)
	}
	var count int
	if err := s.QueryRowContext(ctx, "SELECT count(*)"+from, args...).Scan(&count); err != nil {
		return nil, 0, err
	}
	rows, err := s.QueryContext(ctx, "SELECT r.id,u.student_no,u.name,r.state,e.fee_cents,g.score,"+gradeRevision+from+" ORDER BY r.created_at,r.id LIMIT ? OFFSET ?", append(args, f.Limit, f.Offset)...)
	if err != nil {
		return nil, 0, err
	}
	defer rows.Close()
	var out []Entry
	for rows.Next() {
		var e Entry
		if err = rows.Scan(&e.ID, &e.StudentNo, &e.Name, &e.State, &e.Fee, &e.Score, &e.GradeRevision); err != nil {
			return nil, 0, err
		}
		out = append(out, e)
	}
	return out, count, rows.Err()
}

type Member struct{ Number, Name string }
type Class struct {
	ID   int64
	Name string
}
type ClassEntry struct {
	Member
	State, Registration string
}
type ClassReport struct {
	Class
	Size, Registered, Pending, Confirmed, PaidCents int
}

func (s *Store) Classes(ctx context.Context, teacher int64) ([]Class, error) {
	rows, err := s.QueryContext(ctx, "SELECT id,name FROM classes WHERE teacher_id=? ORDER BY id", teacher)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []Class
	for rows.Next() {
		var c Class
		if err = rows.Scan(&c.ID, &c.Name); err != nil {
			return nil, err
		}
		out = append(out, c)
	}
	return out, rows.Err()
}
func (s *Store) SaveClass(ctx context.Context, teacher, id int64, name string) error {
	if id == 0 {
		_, err := s.ExecContext(ctx, "INSERT INTO classes(teacher_id,name) VALUES(?,?)", teacher, name)
		return err
	}
	r, err := s.ExecContext(ctx, "UPDATE classes SET name=? WHERE id=? AND teacher_id=?", name, id, teacher)
	return requireChange(r, err)
}

type RosterImport struct{ Added, Existing int }

type RosterConflict struct{ Number string }

func (e *RosterConflict) Error() string {
	return fmt.Sprintf("学号 %s 的名单记录有冲突", e.Number)
}

func (s *Store) AddMembers(ctx context.Context, teacher, class int64, members []Member) (RosterImport, error) {
	var result RosterImport
	err := s.Transaction(ctx, func(tx *sql.Tx) error {
		var id int64
		if err := tx.QueryRowContext(ctx, "SELECT id FROM classes WHERE id=? AND teacher_id=?", class, teacher).Scan(&id); err != nil {
			return err
		}
		for _, m := range members {
			var existingClass int64
			var existingName string
			err := tx.QueryRowContext(ctx, `SELECT m.class_id,m.name FROM class_members m JOIN classes c ON c.id=m.class_id
				WHERE m.student_no=? AND c.teacher_id=?`, m.Number, teacher).Scan(&existingClass, &existingName)
			if err == nil {
				if existingClass != class || existingName != m.Name {
					return &RosterConflict{Number: m.Number}
				}
				result.Existing++
				continue
			}
			if !errors.Is(err, sql.ErrNoRows) {
				return err
			}
			if _, err = tx.ExecContext(ctx, "INSERT INTO class_members VALUES(?,?,?)", class, m.Number, m.Name); err != nil {
				return err
			}
			result.Added++
		}
		return nil
	})
	if err != nil {
		return RosterImport{}, err
	}
	return result, nil
}
func (s *Store) ClassEntries(ctx context.Context, teacher, class int64, exam, state string) ([]ClassEntry, error) {
	rows, err := s.QueryContext(ctx, "SELECT m.student_no,m.name,COALESCE(r.state,'missing'),COALESCE(r.id,'') FROM class_members m JOIN classes c ON c.id=m.class_id JOIN exams e ON e.id=? AND e.teacher_id=c.teacher_id LEFT JOIN users u ON u.student_no=m.student_no LEFT JOIN registrations r ON r.student_id=u.id AND r.exam_id=e.id AND r.state IN ('pending','confirmed') WHERE c.teacher_id=? AND c.id=? AND (?='' OR COALESCE(r.state,'missing')=?) ORDER BY m.student_no", exam, teacher, class, state, state)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []ClassEntry
	for rows.Next() {
		var v ClassEntry
		if err = rows.Scan(&v.Number, &v.Name, &v.State, &v.Registration); err != nil {
			return nil, err
		}
		out = append(out, v)
	}
	return out, rows.Err()
}
func (s *Store) ClassReports(ctx context.Context, teacher, class int64, exam string) ([]ClassReport, error) {
	rows, err := s.QueryContext(ctx, "SELECT c.id,c.name,COUNT(m.student_no),COUNT(r.id),COUNT(CASE WHEN r.state='pending' THEN 1 END),COUNT(CASE WHEN r.state='confirmed' THEN 1 END),COALESCE(SUM(o.fee_cents),0) FROM classes c JOIN exams e ON e.id=? AND e.teacher_id=c.teacher_id LEFT JOIN class_members m ON m.class_id=c.id LEFT JOIN users u ON u.student_no=m.student_no LEFT JOIN registrations r ON r.student_id=u.id AND r.exam_id=e.id AND r.state IN ('pending','confirmed') LEFT JOIN orders o ON o.registration_id=r.id AND o.state='paid' WHERE c.teacher_id=? AND (?=0 OR c.id=?) GROUP BY c.id,c.name ORDER BY c.id", exam, teacher, class, class)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []ClassReport
	for rows.Next() {
		var v ClassReport
		if err = rows.Scan(&v.ID, &v.Name, &v.Size, &v.Registered, &v.Pending, &v.Confirmed, &v.PaidCents); err != nil {
			return nil, err
		}
		out = append(out, v)
	}
	return out, rows.Err()
}
