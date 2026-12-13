package store

import (
	"context"
	"database/sql"
	"errors"
	"time"
)

const WeChatMinLifetime = 90 * time.Second

type Order struct {
	ID, Registration, ExamID, Title, Provider, State, CodeURL, ExternalID string
	StudentID                                                             int64
	Fee                                                                   int
	Expires, Created, PaidAt, LastChecked, ClosedAt                       int64
	Started, MockRecorded                                                 bool
}

const orderFields = "o.id,r.id,e.id,e.title,o.provider,o.state,COALESCE(o.code_url,''),COALESCE(o.external_id,''),r.student_id,o.fee_cents,o.expires_at,o.created_at,o.gateway_started,COALESCE(o.paid_at,0),COALESCE((SELECT last_checked_at FROM payment_activity WHERE order_id=o.id),0),COALESCE((SELECT closed_at FROM payment_activity WHERE order_id=o.id),0),EXISTS(SELECT 1 FROM mock_charges WHERE order_id=o.id)"
const fromOrder = " FROM orders o JOIN registrations r ON r.id=o.registration_id JOIN exams e ON e.id=r.exam_id "

func scanOrder(row interface{ Scan(...any) error }) (Order, error) {
	var o Order
	err := row.Scan(&o.ID, &o.Registration, &o.ExamID, &o.Title, &o.Provider, &o.State, &o.CodeURL, &o.ExternalID, &o.StudentID, &o.Fee, &o.Expires, &o.Created, &o.Started, &o.PaidAt, &o.LastChecked, &o.ClosedAt, &o.MockRecorded)
	return o, err
}
func (s *Store) Order(ctx context.Context, owner int64, id string) (Order, error) {
	return scanOrder(s.QueryRowContext(ctx, "SELECT "+orderFields+fromOrder+"WHERE r.student_id=? AND o.id=?", owner, id))
}

func (s *Store) Enroll(ctx context.Context, student int64, examID, provider string, now time.Time) (Order, error) {
	var result Order
	err := s.Transaction(ctx, func(tx *sql.Tx) error {
		existing, err := scanOrder(tx.QueryRowContext(ctx, "SELECT "+orderFields+fromOrder+"WHERE r.student_id=? AND r.exam_id=? AND o.state IN ('pending','paid')", student, examID))
		if err == nil {
			result = existing
			return nil
		}
		if !errors.Is(err, sql.ErrNoRows) {
			return err
		}
		var opens, closes int64
		var capacity, used, fee int
		var title string
		err = tx.QueryRowContext(ctx, "SELECT e.opens_at,e.closes_at,e.capacity,e.fee_cents,e.title,t.registered FROM exams e JOIN exam_statistics t ON t.exam_id=e.id WHERE e.id=?", examID).
			Scan(&opens, &closes, &capacity, &fee, &title, &used)
		if err != nil {
			return err
		}
		eligible, err := canEnroll(ctx, tx, student, examID)
		if err != nil {
			return err
		}
		if !eligible {
			return ErrExamScope
		}
		if now.Unix() < opens || now.Unix() >= closes || used >= capacity ||
			(provider == "wechat" && closes <= now.Add(WeChatMinLifetime).Unix()) {
			return ErrUnavailable
		}
		var registration string
		err = tx.QueryRowContext(ctx, "SELECT id FROM registrations WHERE student_id=? AND exam_id=?", student, examID).Scan(&registration)
		switch {
		case errors.Is(err, sql.ErrNoRows):
			registration = ID("BM")
			_, err = tx.ExecContext(ctx, "INSERT INTO registrations VALUES(?,?,?,?,?)", registration, student, examID, "pending", now.Unix())
		case err == nil:
			res, e := tx.ExecContext(ctx, "UPDATE registrations SET state='pending',created_at=? WHERE id=? AND state='expired'", now.Unix(), registration)
			err = requireChange(res, e)
		}
		if err != nil {
			return err
		}
		id := ID("EXAM")
		expires := min(closes, now.Add(30*time.Minute).Unix())
		_, err = tx.ExecContext(ctx, "INSERT INTO orders(id,registration_id,provider,fee_cents,state,created_at,expires_at) VALUES(?,?,?,?,?,?,?)", id, registration, provider, fee, "pending", now.Unix(), expires)
		if err == nil {
			result = Order{ID: id, Registration: registration, ExamID: examID, Title: title, Provider: provider, State: "pending", StudentID: student, Fee: fee, Expires: expires, Created: now.Unix()}
		}
		return err
	})
	return result, err
}

func (s *Store) MarkStarted(ctx context.Context, id string, owner int64, now time.Time) error {
	return s.Transaction(ctx, func(tx *sql.Tx) error {
		var provider string
		err := tx.QueryRowContext(ctx, `UPDATE orders SET gateway_started=1 WHERE id=? AND state='pending'
			AND expires_at>CASE WHEN provider='wechat' THEN ? ELSE ? END
			AND registration_id IN (SELECT id FROM registrations WHERE student_id=?)
			RETURNING provider`, id, now.Add(WeChatMinLifetime).Unix(), now.Unix(), owner).Scan(&provider)
		if err != nil || provider != "wechat" {
			return err
		}
		_, err = tx.ExecContext(ctx, "INSERT INTO payment_checks(order_id,due_at) VALUES(?,?) ON CONFLICT DO NOTHING",
			id, now.Add(15*time.Second).Unix())
		return err
	})
}
func (s *Store) SetCode(ctx context.Context, id, code string) error {
	_, err := s.ExecContext(ctx, "UPDATE orders SET code_url=? WHERE id=? AND state='pending'", code, id)
	return err
}

type Receipt struct {
	OrderID, Provider, TransactionID, Currency string
	Amount                                     int
	PaidAt                                     int64
}

func (s *Store) Confirm(ctx context.Context, r Receipt) error {
	if r.TransactionID == "" || r.Currency != "CNY" || r.PaidAt <= 0 {
		return ErrPaymentMismatch
	}
	return s.Transaction(ctx, func(tx *sql.Tx) error {
		order, err := scanOrder(tx.QueryRowContext(ctx, "SELECT "+orderFields+fromOrder+"WHERE o.id=?", r.OrderID))
		if err != nil {
			return err
		}
		if order.Fee != r.Amount || order.Provider != r.Provider || !order.Started {
			return ErrPaymentMismatch
		}
		if order.State == "paid" && order.ExternalID == r.TransactionID {
			return nil
		}
		if order.State != "pending" {
			return ErrPaymentMismatch
		}
		var linked string
		err = tx.QueryRowContext(ctx, "SELECT id FROM orders WHERE external_id=?", r.TransactionID).Scan(&linked)
		if err == nil {
			return ErrPaymentMismatch
		}
		if !errors.Is(err, sql.ErrNoRows) {
			return err
		}
		result, err := tx.ExecContext(ctx, "UPDATE orders SET state='paid',external_id=?,paid_at=?,code_url=NULL WHERE id=? AND state='pending'", r.TransactionID, r.PaidAt, r.OrderID)
		if err = requireChange(result, err); err != nil {
			return err
		}
		result, err = tx.ExecContext(ctx, "UPDATE registrations SET state='confirmed' WHERE id=? AND state='pending'", order.Registration)
		if err = requireChange(result, err); err != nil {
			return err
		}
		_, err = tx.ExecContext(ctx, "DELETE FROM payment_checks WHERE order_id=?", order.ID)
		return err
	})
}

var ErrPaymentStarted = errors.New("订单已开始处理付款")

func (s *Store) ReleaseSeat(ctx context.Context, student int64, id string) error {
	return s.Transaction(ctx, func(tx *sql.Tx) error {
		var state string
		var started bool
		err := tx.QueryRowContext(ctx, `SELECT o.state,o.gateway_started FROM orders o
			JOIN registrations r ON r.id=o.registration_id WHERE o.id=? AND r.student_id=?`,
			id, student).Scan(&state, &started)
		if err != nil || state == "closed" {
			return err
		}
		if state != "pending" || started {
			return ErrPaymentStarted
		}
		return closePendingOrder(ctx, tx, id)
	})
}

func (s *Store) Close(ctx context.Context, id string) error {
	return s.Transaction(ctx, func(tx *sql.Tx) error {
		return closePendingOrder(ctx, tx, id)
	})
}

func closePendingOrder(ctx context.Context, tx *sql.Tx, id string) error {
	var registration string
	err := tx.QueryRowContext(ctx, "UPDATE orders SET state='closed',code_url=NULL WHERE id=? AND state='pending' AND NOT EXISTS(SELECT 1 FROM mock_charges WHERE order_id=orders.id) RETURNING registration_id", id).Scan(&registration)
	if errors.Is(err, sql.ErrNoRows) {
		return nil
	}
	if err != nil {
		return err
	}
	result, err := tx.ExecContext(ctx, "UPDATE registrations SET state='expired' WHERE id=? AND state='pending'", registration)
	if err = requireChange(result, err); err != nil {
		return err
	}
	_, err = tx.ExecContext(ctx, "DELETE FROM payment_checks WHERE order_id=?", id)
	return err
}

type Registration struct {
	ID, ExamID, Title, State, OrderID, Region, Venue string
	Starts, Published, Expires                       int64
	Fee                                              int
	Review                                           bool
}

func (s *Store) Mine(ctx context.Context, student int64) ([]Registration, error) {
	rows, err := s.QueryContext(ctx, "SELECT r.id,e.id,e.title,r.state,COALESCE(o.id,''),e.region,e.venue,e.starts_at,COALESCE(e.published_at,0),COALESCE(o.expires_at,0),e.fee_cents,COALESCE(o.provider='wechat' AND o.gateway_started=1 AND o.code_url IS NULL,0) OR EXISTS(SELECT 1 FROM mock_charges WHERE order_id=o.id) FROM registrations r JOIN exams e ON r.exam_id=e.id LEFT JOIN orders o ON o.registration_id=r.id AND o.state IN ('pending','paid') WHERE r.student_id=? ORDER BY r.created_at DESC,r.id", student)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []Registration
	for rows.Next() {
		var r Registration
		if err = rows.Scan(&r.ID, &r.ExamID, &r.Title, &r.State, &r.OrderID, &r.Region, &r.Venue, &r.Starts, &r.Published, &r.Expires, &r.Fee, &r.Review); err != nil {
			return nil, err
		}
		out = append(out, r)
	}
	return out, rows.Err()
}

type GradeResult struct {
	Registration, Title, State string
	Score                      sql.NullInt64
	Published                  int64
}

func (s *Store) Score(ctx context.Context, student int64, examID, registration string) (GradeResult, error) {
	var g GradeResult
	err := s.QueryRowContext(ctx, "SELECT r.id,e.title,r.state,CASE WHEN e.published_at IS NOT NULL AND r.state='confirmed' THEN g.score END,COALESCE(e.published_at,0) FROM registrations r JOIN exams e ON e.id=r.exam_id LEFT JOIN grades g ON g.registration_id=r.id WHERE r.student_id=? AND e.id=? AND (?='' OR r.id=?)",
		student, examID, registration, registration).Scan(&g.Registration, &g.Title, &g.State, &g.Score, &g.Published)
	return g, err
}
