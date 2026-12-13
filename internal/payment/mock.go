package payment

import (
	"context"
	"errors"
	"strings"
	"time"

	"github.com/Xiean730829/System-Exam/internal/store"
)

// StartDemo is called before serving any requests, and only with -demo.
func (s *Service) StartDemo() error {
	if s.Mode != "mock" || s.Gateway != nil || s.mock != nil || s.Store == nil {
		return ErrUnavailable
	}
	g, err := NewMockGateway(func(ctx context.Context, req MockRequest) (store.Receipt, error) {
		if req.Amount < 1 || req.Amount > s.MaxCents {
			return store.Receipt{}, ErrUnavailable
		}
		switch req.Action {
		case "charge", "query":
			return s.Store.MockReceipt(ctx, req.StudentID, req.OrderID, req.Amount, req.Action == "charge")
		case "invalid":
			// Generate a broken notification without recording a charge.
			return store.Receipt{OrderID: req.OrderID, Provider: "mock", Currency: "CNY", TransactionID: store.ID("SIM"), Amount: req.Amount, PaidAt: time.Now().Unix()}, nil
		default:
			return store.Receipt{}, ErrUnavailable
		}
	})
	if err == nil {
		s.mock = g
	}
	return err
}

func (s *Service) StopDemo() error {
	if s.mock == nil {
		return nil
	}
	return s.mock.Shutdown()
}

func (s *Service) Simulate(ctx context.Context, o store.Order, action string) error {
	if s.Mode != "mock" || s.mock == nil || o.Provider != "mock" || !o.Started || o.State != "pending" || o.MockRecorded || o.Expires <= time.Now().Unix() {
		return ErrUnavailable
	}
	if !s.acquire(o.ID, foregroundLimit) {
		return ErrBusy
	}
	defer s.release(o.ID)
	switch action {
	case "charge", "lost":
		return s.exchangeMock(ctx, o, "charge", action == "lost")
	case "invalid":
		return s.exchangeMock(ctx, o, "invalid", false)
	default:
		return ErrUnavailable
	}
}

func (s *Service) exchangeMock(ctx context.Context, o store.Order, action string, drop bool) error {
	if s.mock == nil || s.Mode != "mock" || o.Provider != "mock" || !o.Started || o.Fee <= 0 || o.Fee > s.MaxCents {
		return ErrUnavailable
	}
	receipt, err := s.mock.Exchange(ctx, MockRequest{Action: action, OrderID: o.ID, StudentID: o.StudentID, Amount: o.Fee})
	if action == "query" {
		if e := s.Store.RecordPaymentCheck(ctx, o.ID, time.Now()); e != nil {
			return e
		}
	}
	if err != nil {
		return err
	}
	if action == "invalid" {
		return ErrUnavailable
	}
	// Simulate a lost notification at the boundary before the school's transaction.
	if drop {
		return ErrReview
	}
	if !validMockReceipt(o, receipt, time.Now()) {
		return store.ErrPaymentMismatch
	}
	return s.Store.Confirm(ctx, receipt)
}

func validMockReceipt(o store.Order, r store.Receipt, now time.Time) bool {
	return r.OrderID == o.ID && r.Provider == "mock" && r.Currency == "CNY" && r.Amount == o.Fee &&
		strings.HasPrefix(r.TransactionID, "SIM") && len(r.TransactionID) == 27 &&
		r.PaidAt >= o.Created && r.PaidAt < o.Expires && r.PaidAt <= now.Unix()
}

func (s *Service) checkMock(ctx context.Context, o store.Order) (string, error) {
	if !o.MockRecorded {
		return "waiting", nil
	}
	err := s.exchangeMock(ctx, o, "query", false)
	if errors.Is(err, store.ErrPaymentMismatch) {
		return "mismatch", err
	}
	if err != nil {
		return "query_failed", err
	}
	return "confirmed", nil
}
