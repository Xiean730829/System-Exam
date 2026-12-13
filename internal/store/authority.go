package store

import (
	"context"
	"database/sql"
	"errors"
	"strconv"
	"strings"
	"time"
)

var ErrClassAssignment = errors.New("需要教务确认的班级或场次权限")

// This expression uses exams alias e. A class assignment never transfers exam ownership.
const activeExam = `EXISTS (SELECT 1 FROM exam_grants g JOIN teaching_terms t ON t.id=g.term_id
 WHERE g.exam_id=e.id AND g.action='owner' AND t.teacher_id=e.teacher_id
 AND t.revoked_at IS NULL AND g.revoked_at IS NULL
 AND t.starts_at<=unixepoch() AND (t.ends_at IS NULL OR t.ends_at>unixepoch())
 AND g.starts_at<=unixepoch() AND (g.ends_at IS NULL OR g.ends_at>unixepoch())
 AND ((t.duty='campus' AND NOT EXISTS (SELECT 1 FROM exam_class_scope WHERE exam_id=e.id)
       AND EXISTS (SELECT 1 FROM campus_exam_organizers WHERE teacher_id=t.teacher_id))
   OR (t.duty='lead' AND EXISTS (SELECT 1 FROM exam_class_scope sc JOIN verified_classes v ON v.class_id=sc.class_id
       JOIN classes c ON c.id=sc.class_id WHERE sc.exam_id=e.id AND c.id=t.class_id AND c.teacher_id=t.teacher_id))))`

// ActiveExamCondition evaluates the current owner grant using exam alias e.
const ActiveExamCondition = activeExam

const activeClassTerm = `EXISTS (SELECT 1 FROM teaching_terms t WHERE t.teacher_id=c.teacher_id AND t.class_id=c.id AND t.duty='lead' AND t.revoked_at IS NULL AND t.starts_at<=unixepoch() AND (t.ends_at IS NULL OR t.ends_at>unixepoch()))`

const teacherExamAccess = "e.teacher_id=? AND " + activeExam

func campusAuthority(ctx context.Context, q queryRower, teacher int64) (bool, error) {
	var allowed bool
	err := q.QueryRowContext(ctx, "SELECT EXISTS(SELECT 1 FROM campus_exam_organizers o JOIN teaching_terms t ON t.teacher_id=o.teacher_id WHERE o.teacher_id=? AND t.duty='campus' AND t.revoked_at IS NULL AND t.starts_at<=unixepoch() AND (t.ends_at IS NULL OR t.ends_at>unixepoch()))", teacher).Scan(&allowed)
	return allowed, err
}

func (s *Store) CampusExamAuthority(ctx context.Context, teacher int64) (bool, error) {
	return campusAuthority(ctx, s.DB, teacher)
}

func teacherID(ctx context.Context, tx *sql.Tx, username string) (int64, error) {
	var id int64
	err := tx.QueryRowContext(ctx, "SELECT id FROM users WHERE username=? AND role='teacher'", username).Scan(&id)
	return id, err
}

func authorityEvent(ctx context.Context, tx *sql.Tx, action, subject, reference string, from, to int64, now time.Time) error {
	_, err := tx.ExecContext(ctx, `INSERT INTO authority_activity(action,subject,previous_teacher,teacher,reference,occurred_at)
		VALUES(?,?,NULLIF(?,0),NULLIF(?,0),?,?)`, action, subject, from, to, reference, now.Unix())
	return err
}

func (s *Store) SetCampusExamAuthority(ctx context.Context, username, reference string, grant bool, now time.Time) error {
	return s.Transaction(ctx, func(tx *sql.Tx) error {
		id, err := teacherID(ctx, tx, username)
		if err != nil {
			return err
		}
		if grant {
			_, err = tx.ExecContext(ctx, "INSERT INTO campus_exam_organizers VALUES(?) ON CONFLICT DO NOTHING", id)
			if err != nil {
				return err
			}
			if _, err = tx.ExecContext(ctx, `INSERT INTO teaching_terms(teacher_id,duty,starts_at)
                SELECT ?, 'campus', ? WHERE NOT EXISTS (SELECT 1 FROM teaching_terms WHERE teacher_id=? AND duty='campus' AND revoked_at IS NULL AND starts_at<=? AND (ends_at IS NULL OR ends_at>?))`, id, now.Unix(), id, now.Unix(), now.Unix()); err != nil {
				return err
			}
			return authorityEvent(ctx, tx, "campus_granted", strconv.FormatInt(id, 10), reference, 0, id, now)
		}
		if _, err = tx.ExecContext(ctx, "DELETE FROM campus_exam_organizers WHERE teacher_id=?", id); err != nil {
			return err
		}
		if _, err = tx.ExecContext(ctx, `UPDATE teaching_terms SET revoked_at=? WHERE teacher_id=? AND duty='campus' AND revoked_at IS NULL`, now.Unix(), id); err != nil {
			return err
		}
		return authorityEvent(ctx, tx, "campus_revoked", strconv.FormatInt(id, 10), reference, id, 0, now)
	})
}

// AssignClass replaces the entire verified roster. Only the operator's local CLI calls it.
func (s *Store) AssignClass(ctx context.Context, class int64, username, name string, roster []Member, reference string, now time.Time) (int64, error) {
	var assigned, previous int64
	err := s.Transaction(ctx, func(tx *sql.Tx) error {
		teacher, err := teacherID(ctx, tx, username)
		if err != nil {
			return err
		}
		if class == 0 {
			result, err := tx.ExecContext(ctx, "INSERT INTO classes(teacher_id,name) VALUES(?,?)", teacher, name)
			if err != nil {
				return err
			}
			assigned, err = result.LastInsertId()
			if err != nil {
				return err
			}
		} else {
			if err = tx.QueryRowContext(ctx, "SELECT teacher_id FROM classes WHERE id=?", class).Scan(&previous); err != nil {
				return err
			}
			assigned = class
			if _, err = tx.ExecContext(ctx, "UPDATE classes SET teacher_id=?,name=COALESCE(NULLIF(?,''),name) WHERE id=?", teacher, strings.TrimSpace(name), class); err != nil {
				return err
			}
		}
		if _, err = tx.ExecContext(ctx, `UPDATE teaching_terms SET revoked_at=? WHERE class_id=? AND duty='lead' AND revoked_at IS NULL AND (teacher_id<>? OR (ends_at IS NOT NULL AND ends_at<=?))`, now.Unix(), assigned, teacher, now.Unix()); err != nil {
			return err
		}
		if _, err = tx.ExecContext(ctx, `INSERT INTO teaching_terms(teacher_id,class_id,duty,starts_at)
            SELECT ?,?,'lead',? WHERE NOT EXISTS (SELECT 1 FROM teaching_terms WHERE class_id=? AND duty='lead' AND revoked_at IS NULL AND starts_at<=? AND (ends_at IS NULL OR ends_at>?))`, teacher, assigned, now.Unix(), assigned, now.Unix(), now.Unix()); err != nil {
			return err
		}
		if _, err = tx.ExecContext(ctx, "DELETE FROM class_members WHERE class_id=?", assigned); err != nil {
			return err
		}
		for _, member := range roster {
			if _, err = tx.ExecContext(ctx, "INSERT INTO class_members(class_id,student_no,name) VALUES(?,?,?)", assigned, member.Number, member.Name); err != nil {
				return err
			}
		}
		if _, err = tx.ExecContext(ctx, "INSERT INTO verified_classes VALUES(?) ON CONFLICT DO NOTHING", assigned); err != nil {
			return err
		}
		return authorityEvent(ctx, tx, "class_assigned", strconv.FormatInt(assigned, 10), reference, previous, teacher, now)
	})
	if err != nil {
		return 0, err
	}
	return assigned, nil
}

func (s *Store) RevokeClass(ctx context.Context, class int64, reference string, now time.Time) error {
	return s.Transaction(ctx, func(tx *sql.Tx) error {
		var previous int64
		err := tx.QueryRowContext(ctx, `DELETE FROM verified_classes WHERE class_id=?
			RETURNING (SELECT teacher_id FROM classes WHERE id=?)`, class, class).Scan(&previous)
		if err != nil {
			return err
		}
		if _, err = tx.ExecContext(ctx, `UPDATE teaching_terms SET revoked_at=? WHERE class_id=? AND duty='lead' AND revoked_at IS NULL`, now.Unix(), class); err != nil {
			return err
		}
		return authorityEvent(ctx, tx, "class_revoked", strconv.FormatInt(class, 10), reference, previous, 0, now)
	})
}

func (s *Store) HandoffExam(ctx context.Context, exam, username, reference string, now time.Time) error {
	return s.Transaction(ctx, func(tx *sql.Tx) error {
		id, err := teacherID(ctx, tx, username)
		if err != nil {
			return err
		}
		var previous, scope int64
		err = tx.QueryRowContext(ctx, `SELECT e.teacher_id,COALESCE(sc.class_id,0) FROM exams e
			LEFT JOIN exam_class_scope sc ON sc.exam_id=e.id WHERE e.id=?`, exam).Scan(&previous, &scope)
		if err != nil {
			return err
		}
		var allowed bool
		if scope == 0 {
			allowed, err = campusAuthority(ctx, tx, id)
		} else {
			err = tx.QueryRowContext(ctx, `SELECT EXISTS(SELECT 1 FROM classes c JOIN verified_classes v ON v.class_id=c.id
				WHERE c.id=? AND c.teacher_id=? AND `+activeClassTerm+`)`, scope, id).Scan(&allowed)
		}
		if err != nil {
			return err
		}
		if !allowed {
			return ErrClassAssignment
		}
		if _, err = tx.ExecContext(ctx, "UPDATE exams SET teacher_id=? WHERE id=?", id, exam); err != nil {
			return err
		}
		if _, err = tx.ExecContext(ctx, "INSERT INTO authorized_exams VALUES(?) ON CONFLICT DO NOTHING", exam); err != nil {
			return err
		}
		if err = grantExamOwner(ctx, tx, exam, id, now); err != nil {
			return err
		}
		return authorityEvent(ctx, tx, "exam_handed_off", exam, reference, previous, id, now)
	})
}

// grantExamOwner binds the responsibility to the currently active assignment.
func grantExamOwner(ctx context.Context, tx *sql.Tx, exam string, teacher int64, now time.Time) error {
	if _, err := tx.ExecContext(ctx, `UPDATE exam_grants SET revoked_at=? WHERE exam_id=? AND action IN ('owner','export_roster','export_grades') AND revoked_at IS NULL`, now.Unix(), exam); err != nil {
		return err
	}
	result, err := tx.ExecContext(ctx, `INSERT INTO exam_grants(exam_id,term_id,action,starts_at,revoked_at)
        SELECT e.id,t.id,'owner',?,NULL FROM exams e JOIN teaching_terms t ON t.teacher_id=e.teacher_id
        WHERE e.id=? AND t.teacher_id=? AND t.revoked_at IS NULL AND t.starts_at<=? AND (t.ends_at IS NULL OR t.ends_at>?)
        AND ((t.duty='campus' AND NOT EXISTS (SELECT 1 FROM exam_class_scope WHERE exam_id=e.id))
        OR (t.duty='lead' AND t.class_id=(SELECT class_id FROM exam_class_scope WHERE exam_id=e.id)))
        ON CONFLICT(exam_id,term_id,action) DO UPDATE SET starts_at=excluded.starts_at, revoked_at=NULL`, now.Unix(), exam, teacher, now.Unix(), now.Unix())
	return requireChange(result, err)
}

// SetExamExportAuthority grants an export action to the current owner's active term.
// A new appointment never inherits an old grant.
func (s *Store) SetExamExportAuthority(ctx context.Context, exam, username, action, reference string, grant bool, now time.Time) error {
	if action != "export_roster" && action != "export_grades" {
		return errors.New("无效的导出职责")
	}
	return s.Transaction(ctx, func(tx *sql.Tx) error {
		id, err := teacherID(ctx, tx, username)
		if err != nil {
			return err
		}
		var term int64
		err = tx.QueryRowContext(ctx, `SELECT g.term_id FROM exam_grants g JOIN teaching_terms t ON t.id=g.term_id JOIN exams e ON e.id=g.exam_id
   WHERE e.id=? AND e.teacher_id=? AND g.action='owner' AND g.revoked_at IS NULL AND t.teacher_id=?
   AND t.revoked_at IS NULL AND t.starts_at<=? AND (t.ends_at IS NULL OR t.ends_at>?)
   AND g.starts_at<=? AND (g.ends_at IS NULL OR g.ends_at>?) AND `+activeExam, exam, id, id, now.Unix(), now.Unix(), now.Unix(), now.Unix()).Scan(&term)
		if err != nil {
			return err
		}
		if grant {
			_, err = tx.ExecContext(ctx, `INSERT INTO exam_grants(exam_id,term_id,action,starts_at,revoked_at) VALUES(?,?,?,?,NULL)
    ON CONFLICT(exam_id,term_id,action) DO UPDATE SET starts_at=excluded.starts_at,ends_at=NULL,revoked_at=NULL`, exam, term, action, now.Unix())
		} else {
			var result sql.Result
			result, err = tx.ExecContext(ctx, `UPDATE exam_grants SET revoked_at=? WHERE exam_id=? AND term_id=? AND action=? AND revoked_at IS NULL`, now.Unix(), exam, term, action)
			if err == nil {
				err = requireChange(result, nil)
			}
		}
		if err != nil {
			return err
		}
		verb := "exam_" + action + "_revoked"
		if grant {
			verb = "exam_" + action + "_granted"
		}
		return authorityEvent(ctx, tx, verb, exam, reference, 0, id, now)
	})
}

// ExamExportAllowed rechecks both the current owner assignment and the separate export grant.
func (s *Store) ExamExportAllowed(ctx context.Context, teacher int64, exam, action string) (bool, error) {
	if action != "export_roster" && action != "export_grades" {
		return false, nil
	}
	var allowed bool
	err := s.QueryRowContext(ctx, `SELECT EXISTS(SELECT 1 FROM exams e JOIN exam_grants x ON x.exam_id=e.id
 JOIN teaching_terms t ON t.id=x.term_id WHERE e.id=? AND `+teacherExamAccess+`
 AND x.action=? AND x.revoked_at IS NULL AND x.starts_at<=unixepoch() AND (x.ends_at IS NULL OR x.ends_at>unixepoch())
 AND t.teacher_id=e.teacher_id AND t.revoked_at IS NULL AND t.starts_at<=unixepoch() AND (t.ends_at IS NULL OR t.ends_at>unixepoch())
 AND EXISTS (SELECT 1 FROM exam_grants owner WHERE owner.exam_id=e.id AND owner.term_id=t.id AND owner.action='owner' AND owner.revoked_at IS NULL AND owner.starts_at<=unixepoch() AND (owner.ends_at IS NULL OR owner.ends_at>unixepoch())))`, exam, teacher, action).Scan(&allowed)
	return allowed, err
}
