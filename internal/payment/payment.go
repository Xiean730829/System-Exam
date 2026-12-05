package payment

import (
	"context"
	"errors"
	"log/slog"
	"sync"
	"time"

	"github.com/Xiean730829/System-Exam/internal/store"
)

var ErrUnavailable = errors.New("支付暂不可用")

type Service struct {
	Store    *store.Store
	WeChat   *WeChat
	Mode     string
	MaxCents int
	sync.Mutex
}

func (s *Service) Open(ctx context.Context, o store.Order, now time.Time) error {
	if o.State != "pending" || o.Provider != s.Mode || o.Fee < 1 || o.Fee > s.MaxCents || o.Expires <= now.Unix() {
		return ErrUnavailable
	}
	if s.Mode == "mock" {
		return s.Store.MarkStarted(ctx, o.ID, o.StudentID, now)
	}
	if s.WeChat == nil {
		return ErrUnavailable
	}
	s.Lock()
	defer s.Unlock()
	current, err := s.Store.Order(ctx, o.StudentID, o.ID)
	if err != nil {
		return err
	}
	if current.State != "pending" {
		return nil
	}
	if current.CodeURL != "" {
		return nil
	}
	if err = s.Store.MarkStarted(ctx, o.ID, o.StudentID, time.Now()); err != nil {
		return err
	}
	code, err := s.WeChat.Prepay(ctx, current)
	if err != nil {
		if errors.Is(err, ErrAlreadyPaid) {
			return s.Sync(ctx, current)
		}
		return err
	}
	return s.Store.SetCode(ctx, o.ID, code)
}
func (s *Service) MockConfirm(ctx context.Context, o store.Order, now time.Time) error {
	if s.Mode != "mock" || o.Provider != "mock" || !o.Started || o.Expires < now.Unix() {
		return ErrUnavailable
	}
	return s.Store.Confirm(ctx, store.Receipt{OrderID: o.ID, Provider: "mock", TransactionID: "MOCK-" + o.ID, Currency: "CNY", Amount: o.Fee, PaidAt: now.Unix()})
}
func (s *Service) Sync(ctx context.Context, o store.Order) error {
	if s.WeChat == nil || o.Provider != "wechat" || !o.Started || o.State != "pending" {
		return nil
	}
	state, receipt, err := s.WeChat.Query(ctx, o.ID)
	if err != nil {
		return err
	}
	if state == "SUCCESS" {
		return s.Store.Confirm(ctx, receipt)
	}
	if state == "CLOSED" {
		return s.Store.Close(ctx, o.ID)
	}
	return nil
}
func (s *Service) Run(ctx context.Context, logger *slog.Logger) {
	ticker := time.NewTicker(20 * time.Second)
	defer ticker.Stop()
	for {
		if err := s.reconcile(ctx, time.Now()); err != nil && ctx.Err() == nil {
			logger.Warn("有到期订单待重试")
		}
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
		}
	}
}
func (s *Service) reconcile(ctx context.Context, now time.Time) error {
	orders, err := s.Store.Expired(ctx, now)
	if err != nil {
		return err
	}
	var pending error
	for _, o := range orders {
		if err = s.expire(ctx, o, now); err != nil {
			pending = err
		}
	}
	return pending
}
func (s *Service) expire(ctx context.Context, o store.Order, now time.Time) error {
	if o.Provider == "mock" || !o.Started {
		return s.Store.Close(ctx, o.ID)
	}
	if s.WeChat == nil {
		return ErrUnavailable
	}
	state, receipt, err := s.WeChat.Query(ctx, o.ID)
	if errors.Is(err, ErrOrderMissing) && now.Unix() >= o.Expires+120 {
		return s.Store.Close(ctx, o.ID)
	}
	if err != nil {
		return err
	}
	switch state {
	case "SUCCESS":
		return s.Store.Confirm(ctx, receipt)
	case "CLOSED":
		return s.Store.Close(ctx, o.ID)
	case "NOTPAY":
		if err = s.WeChat.Close(ctx, o.ID); err != nil {
			return err
		}
		return s.Store.Close(ctx, o.ID)
	default:
		return ErrUnavailable
	}
}
