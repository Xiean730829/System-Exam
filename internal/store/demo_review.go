package store

import (
	"context"
	"database/sql"
	"errors"
	"time"
)

func seedGradeReview(ctx context.Context, tx *sql.Tx, now time.Time) error {
	// Existing demo databases keep any changes made after this sample was first added.
	const exam, registration, order = "EX-2701", "BM-DEMO-REVIEW", "MOCK-DEMO-REVIEW"
	var teacher, student int64
	err := tx.QueryRowContext(ctx, `SELECT e.teacher_id,r.student_id FROM registrations r
		JOIN exams e ON e.id=r.exam_id WHERE r.id='BM-DEMO' AND e.id='EX-2608'`).Scan(&teacher, &student)
	if errors.Is(err, sql.ErrNoRows) {
		return nil
	}
	if err != nil {
		return err
	}
	start := now.Add(-24 * time.Hour)
	created := now.Add(-48 * time.Hour).Unix()
	result, err := tx.ExecContext(ctx, `INSERT INTO exams
		(id,teacher_id,title,region,venue,room,starts_at,ends_at,opens_at,closes_at,capacity,fee_cents)
		VALUES(?,?,'校内英语阶段测试','潍坊市','潍坊考点','考务中心',?,?,?,?,20,3000)
		ON CONFLICT(id) DO NOTHING`, exam, teacher, start.Unix(), start.Add(2*time.Hour).Unix(), now.Add(-96*time.Hour).Unix(), start.Add(-time.Hour).Unix())
	if err = requireChange(result, err); errors.Is(err, sql.ErrNoRows) {
		return nil
	}
	if err != nil {
		return err
	}
	if _, err = tx.ExecContext(ctx, "INSERT INTO registrations VALUES(?,?,?,?,?)", registration, student, exam, "confirmed", created); err != nil {
		return err
	}
	if _, err = tx.ExecContext(ctx, `INSERT INTO orders(id,registration_id,provider,fee_cents,state,created_at,expires_at,paid_at,external_id,gateway_started)
		VALUES(?,?,'mock',3000,'paid',?,?,?,?,1)`, order, registration, created, created+1800, created, order+"-PAID"); err != nil {
		return err
	}
	if _, err = tx.ExecContext(ctx, "INSERT INTO grades VALUES(?,?,?)", registration, 88, now.Unix()); err != nil {
		return err
	}
	_, err = tx.ExecContext(ctx, `INSERT INTO grade_activity(exam_id,teacher_id,registration_id,action,occurred_at)
		VALUES(?,?,?,'grade_saved',?)`, exam, teacher, registration, now.Unix())
	return err
}

func seedDemoExtras(ctx context.Context, tx *sql.Tx, now time.Time) error {
	if err := seedGradeReview(ctx, tx, now); err != nil {
		return err
	}
	var teacher, class int64
	err := tx.QueryRowContext(ctx, `SELECT e.teacher_id,c.id FROM registrations r
		JOIN exams e ON e.id=r.exam_id JOIN users u ON u.id=r.student_id
		JOIN classes c ON c.teacher_id=e.teacher_id
		JOIN class_members m ON m.class_id=c.id AND m.student_no=u.student_no
		WHERE r.id='BM-DEMO' ORDER BY c.id LIMIT 1`).Scan(&teacher, &class)
	if errors.Is(err, sql.ErrNoRows) {
		return nil
	}
	if err != nil {
		return err
	}
	const exam = "EX-2702"
	start := now.Add(72 * time.Hour)
	result, err := tx.ExecContext(ctx, `INSERT INTO exams
		(id,teacher_id,title,region,venue,room,starts_at,ends_at,opens_at,closes_at,capacity,fee_cents)
		VALUES(?,?,'班级专场 · 计算机基础','潍坊市','潍坊考点','考务中心',?,?,?,?,20,3000)
		ON CONFLICT(id) DO NOTHING`, exam, teacher, start.Unix(), start.Add(2*time.Hour).Unix(), now.Add(-time.Hour).Unix(), start.Add(-time.Hour).Unix())
	if err = requireChange(result, err); errors.Is(err, sql.ErrNoRows) {
		return nil
	}
	if err != nil {
		return err
	}
	_, err = tx.ExecContext(ctx, "INSERT INTO exam_class_scope(exam_id,class_id) VALUES(?,?)", exam, class)
	return err
}

func seedAuthorizedDemo(ctx context.Context, tx *sql.Tx, now time.Time, fresh bool) error {
	if err := seedDemoExtras(ctx, tx, now); err != nil {
		return err
	}
	entry, err := tx.ExecContext(ctx, "INSERT INTO settings VALUES('demo_authority_initialized','1') ON CONFLICT DO NOTHING")
	if err = requireChange(entry, err); errors.Is(err, sql.ErrNoRows) {
		return nil
	} else if err != nil {
		return err
	}
	if _, err := tx.ExecContext(ctx, `INSERT OR IGNORE INTO campus_exam_organizers
		SELECT id FROM users WHERE role='teacher'`); err != nil {
		return err
	}
	if _, err := tx.ExecContext(ctx, "INSERT OR IGNORE INTO verified_classes SELECT id FROM classes"); err != nil {
		return err
	}
	if _, err = tx.ExecContext(ctx, "INSERT OR IGNORE INTO authorized_exams SELECT id FROM exams"); err != nil {
		return err
	}
	if _, err = tx.ExecContext(ctx, `INSERT INTO teaching_terms(teacher_id,duty,starts_at) SELECT teacher_id,'campus',? FROM campus_exam_organizers`, now.Unix()); err != nil {
		return err
	}
	if _, err = tx.ExecContext(ctx, `INSERT INTO teaching_terms(teacher_id,class_id,duty,starts_at) SELECT c.teacher_id,c.id,'lead',? FROM classes c JOIN verified_classes v ON v.class_id=c.id`, now.Unix()); err != nil {
		return err
	}
	_, err = tx.ExecContext(ctx, `INSERT INTO exam_grants(exam_id,term_id,action,starts_at)
       SELECT e.id,t.id,'owner',? FROM exams e JOIN teaching_terms t ON t.teacher_id=e.teacher_id
       LEFT JOIN exam_class_scope sc ON sc.exam_id=e.id WHERE (sc.class_id IS NULL AND t.duty='campus') OR (sc.class_id=t.class_id AND t.duty='lead')`, now.Unix())
	if err != nil || !fresh {
		return err
	}
	// Only the newly created sample account and sample exams receive demonstration grants.
	_, err = tx.ExecContext(ctx, `INSERT INTO exam_grants(exam_id,term_id,action,starts_at)
      SELECT g.exam_id,g.term_id,a.action,? FROM exam_grants g
      JOIN exams e ON e.id=g.exam_id JOIN users u ON u.id=e.teacher_id
      CROSS JOIN (SELECT 'export_roster' action UNION ALL SELECT 'export_grades') a
      WHERE g.action='owner' AND u.username='admin' AND e.id IN ('EX-2601','EX-2602','EX-2603','EX-2604','EX-2605','EX-2606','EX-2607','EX-2608','EX-2701','EX-2702')`, now.Unix())
	return err
}
