package store

import (
	"context"
	"database/sql"
	"errors"
	"time"
)

type PaymentCheck struct {
	OrderID        string
	StudentID      int64
	Expires        int64
	FailedAttempts int
	LastOutcome    string
	Due            int64
}

func (s *Store) DuePaymentChecks(ctx context.Context, now time.Time) ([]PaymentCheck, error) {
	return s.paymentChecks(ctx, "p.due_at<=?", now.Unix(), 48)
}

func (s *Store) PaymentReview(ctx context.Context, now time.Time) ([]PaymentCheck, error) {
	return s.paymentChecks(ctx, "(o.expires_at<=? OR p.last_outcome IN ('mismatch','unhandled','missing_after_qr','persist_failed'))", now.Unix(), -1)
}

func (s *Store) paymentChecks(ctx context.Context, condition string, cutoff int64, limit int) ([]PaymentCheck, error) {
	rows, err := s.QueryContext(ctx, `SELECT p.order_id,r.student_id,o.expires_at,p.failed_attempts,p.last_outcome,p.due_at
		FROM payment_checks p JOIN orders o ON o.id=p.order_id JOIN registrations r ON r.id=o.registration_id
		WHERE o.state='pending' AND `+condition+` ORDER BY p.due_at,p.order_id LIMIT ?`, cutoff, limit)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var checks []PaymentCheck
	for rows.Next() {
		var item PaymentCheck
		if err = rows.Scan(&item.OrderID, &item.StudentID, &item.Expires, &item.FailedAttempts, &item.LastOutcome, &item.Due); err != nil {
			return nil, err
		}
		checks = append(checks, item)
	}
	return checks, rows.Err()
}

func (s *Store) DelayPaymentCheck(ctx context.Context, check PaymentCheck) error {
	// A verified callback may have already removed this queue entry.
	_, err := s.ExecContext(ctx, "UPDATE payment_checks SET due_at=?,failed_attempts=?,last_outcome=? WHERE order_id=?",
		check.Due, check.FailedAttempts, check.LastOutcome, check.OrderID)
	return err
}

func (s *Store) CloseIdleExpiredOrders(ctx context.Context, now time.Time) error {
	return s.Transaction(ctx, func(tx *sql.Tx) error {
		rows, err := tx.QueryContext(ctx, `SELECT id FROM orders WHERE state='pending' AND expires_at<=?
			AND (provider='mock' OR gateway_started=0) AND NOT EXISTS(SELECT 1 FROM mock_charges WHERE order_id=orders.id) ORDER BY expires_at,id LIMIT 100`, now.Unix())
		if err != nil {
			return err
		}
		var ids []string
		for rows.Next() {
			var id string
			if err = rows.Scan(&id); err != nil {
				_ = rows.Close()
				return err
			}
			ids = append(ids, id)
		}
		err = rows.Err()
		_ = rows.Close()
		if err != nil {
			return err
		}
		for _, id := range ids {
			if err = closePendingOrder(ctx, tx, id); err != nil {
				return err
			}
		}
		return nil
	})
}

func (s *Store) BindWeChat(ctx context.Context, merchant, app string) error {
	key := merchant + "/" + app
	return s.Transaction(ctx, func(tx *sql.Tx) error {
		if _, err := tx.ExecContext(ctx, "INSERT INTO settings VALUES('wechat_account',?) ON CONFLICT DO NOTHING", key); err != nil {
			return err
		}
		var current string
		if err := tx.QueryRowContext(ctx, "SELECT value FROM settings WHERE key='wechat_account'").Scan(&current); err != nil {
			return err
		}
		if current != key {
			return errors.New("当前数据库绑定了不同的微信支付商户或 AppID")
		}
		return nil
	})
}

// RecordPaymentDiscrepancy is only for authenticated channel responses.
// It stores no payment payload or credentials and cannot mark an order paid.
func (s *Store) RecordPaymentDiscrepancy(ctx context.Context, orderID, source, reason string, now time.Time) error {
	if orderID == "" || len(orderID) > 128 {
		return errors.New("invalid order identifier")
	}
	_, err := s.ExecContext(ctx, `INSERT INTO payment_discrepancies(order_id,source,reason,first_seen,last_seen)
 VALUES(?,?,?,?,?) ON CONFLICT(order_id,source,reason) DO UPDATE SET last_seen=excluded.last_seen,occurrences=occurrences+1`, orderID, source, reason, now.Unix(), now.Unix())
	return err
}

// RecordPaymentCheck records an actual attempted channel query, never a fabricated historical time.
func (s *Store) RecordPaymentCheck(ctx context.Context, id string, now time.Time) error {
	_, err := s.ExecContext(ctx, `INSERT INTO payment_activity(order_id,last_checked_at) VALUES(?,?) ON CONFLICT(order_id) DO UPDATE SET last_checked_at=MAX(COALESCE(last_checked_at,0),excluded.last_checked_at)`, id, now.Unix())
	return err
}
