package store

import (
	"context"
	"database/sql"
	"errors"
	"time"
)

// ConsumeMockIntent accepts a form only once, even if two requests race.
func (s *Store) ConsumeMockIntent(ctx context.Context, digest string, expires, now int64) error {
	return s.Transaction(ctx, func(tx *sql.Tx) error {
		if expires <= now {
			return ErrConflict
		}
		if _, err := tx.ExecContext(ctx, "DELETE FROM mock_intents WHERE expires_at<=?", now); err != nil {
			return err
		}
		result, err := tx.ExecContext(ctx, "INSERT INTO mock_intents VALUES(?,?) ON CONFLICT DO NOTHING", digest, expires)
		return requireChange(result, err)
	})
}

// MockReceipt is the simulator's ledger. It cannot change the school order or registration.
// A retry always sees the original transaction, including after the payment deadline.
func (s *Store) MockReceipt(ctx context.Context, owner int64, id string, amount int, charge bool) (Receipt, error) {
	var r Receipt
	err := s.Transaction(ctx, func(tx *sql.Tx) error {
		o, err := scanOrder(tx.QueryRowContext(ctx, "SELECT "+orderFields+fromOrder+"WHERE r.student_id=? AND o.id=?", owner, id))
		if err != nil {
			return err
		}
		if o.Provider != "mock" || !o.Started || o.Fee != amount || o.State == "closed" {
			return ErrPaymentMismatch
		}
		r.OrderID, r.Currency, r.Provider = id, "CNY", "mock"
		err = tx.QueryRowContext(ctx, "SELECT transaction_id,amount,paid_at FROM mock_charges WHERE order_id=?", id).Scan(&r.TransactionID, &r.Amount, &r.PaidAt)
		if !errors.Is(err, sql.ErrNoRows) || !charge {
			return err
		}
		now := time.Now().Unix()
		if o.State != "pending" || now < o.Created || now >= o.Expires {
			return ErrUnavailable
		}
		r.TransactionID, r.Amount, r.PaidAt = ID("SIM"), o.Fee, now
		if _, err = tx.ExecContext(ctx, "INSERT INTO mock_charges VALUES(?,?,?,?)", id, r.TransactionID, r.Amount, now); err != nil {
			return err
		}
		_, err = tx.ExecContext(ctx, "INSERT INTO payment_checks(order_id,due_at) VALUES(?,?)", id, now+30)
		return err
	})
	return r, err
}
