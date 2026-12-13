package payment

import (
	"context"
	"errors"
	"log/slog"
	"net/http"
	"sync"
	"time"

	"github.com/Xiean730829/System-Exam/internal/store"
)

var (
	ErrUnavailable = errors.New("支付暂不可用")
	ErrBusy        = errors.New("支付请求正在处理，请稍后刷新")
	ErrReview      = errors.New("付款结果待核对")
)

type Gateway interface {
	Prepay(context.Context, store.Order) (string, error)
	Query(context.Context, string) (string, store.Receipt, error)
	Close(context.Context, string) error
	Verify(context.Context, *http.Request) (store.Receipt, error)
}

const (
	foregroundLimit = 5
	backgroundLimit = 3
)

type Service struct {
	Store    *store.Store
	Gateway  Gateway
	Mode     string
	MaxCents int

	mu     sync.Mutex
	active map[string]struct{}
}

func (s *Service) acquire(id string, limit int) bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	if _, busy := s.active[id]; busy || len(s.active) >= limit {
		return false
	}
	if s.active == nil {
		s.active = make(map[string]struct{})
	}
	s.active[id] = struct{}{}
	return true
}

func (s *Service) release(id string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	delete(s.active, id)
}

func (s *Service) Open(ctx context.Context, o store.Order, now time.Time) error {
	if o.State != "pending" || o.Provider != s.Mode || o.Fee < 1 || o.Fee > s.MaxCents || o.Expires <= now.Unix() {
		return ErrUnavailable
	}
	if s.Mode == "mock" {
		return s.Store.MarkStarted(ctx, o.ID, o.StudentID, now)
	}
	if s.Gateway == nil {
		return ErrUnavailable
	}
	if !s.acquire(o.ID, foregroundLimit) {
		return ErrBusy
	}
	defer s.release(o.ID)
	current, err := s.Store.Order(ctx, o.StudentID, o.ID)
	if err != nil || current.State != "pending" || current.CodeURL != "" {
		return err
	}
	if current.Started {
		return ErrReview
	}
	// The queue is committed before contacting the gateway, even if it never answers.
	if err = s.Store.MarkStarted(ctx, o.ID, o.StudentID, time.Now()); err != nil {
		return err
	}
	code, err := s.Gateway.Prepay(ctx, current)
	if errors.Is(err, ErrAlreadyPaid) {
		_, err = s.check(ctx, current, time.Now())
		return err
	}
	if err != nil {
		return err
	}
	return s.Store.SetCode(ctx, o.ID, code)
}

func (s *Service) MockConfirm(ctx context.Context, o store.Order, now time.Time) error {
	if s.Mode != "mock" || o.Provider != "mock" || !o.Started || o.Expires <= now.Unix() {
		return ErrUnavailable
	}
	return s.Store.Confirm(ctx, store.Receipt{OrderID: o.ID, Provider: "mock", TransactionID: "MOCK-" + o.ID, Currency: "CNY", Amount: o.Fee, PaidAt: now.Unix()})
}

func (s *Service) Sync(ctx context.Context, o store.Order) error {
	if s.Gateway == nil || o.Provider != "wechat" || !o.Started || o.State != "pending" {
		return nil
	}
	if !s.acquire(o.ID, foregroundLimit) {
		return ErrBusy
	}
	defer s.release(o.ID)
	current, err := s.Store.Order(ctx, o.StudentID, o.ID)
	if err != nil || current.State != "pending" {
		return err
	}
	outcome, err := s.check(ctx, current, time.Now())
	if err == nil && outcome == "processing" {
		return ErrReview
	}
	return err
}

func (s *Service) check(ctx context.Context, o store.Order, now time.Time) (string, error) {
	state, receipt, err := s.Gateway.Query(ctx, o.ID)
	if recordErr := s.Store.RecordPaymentCheck(ctx, o.ID, time.Now()); recordErr != nil {
		return "record_failed", recordErr
	}
	if errors.Is(err, store.ErrPaymentMismatch) {
		if recordErr := s.Store.RecordPaymentDiscrepancy(ctx, o.ID, "query", "order_mismatch", time.Now()); recordErr != nil {
			return "record_failed", recordErr
		}
	}
	switch {
	case errors.Is(err, ErrOrderMissing):
		if now.Unix() >= o.Expires+120 && o.CodeURL == "" {
			return "missing", s.Store.Close(ctx, o.ID)
		}
		if o.CodeURL != "" {
			// The gateway issued a QR code earlier. Absence alone cannot release this seat.
			return "missing_after_qr", ErrUnavailable
		}
		return "missing", nil
	case errors.Is(err, store.ErrPaymentMismatch):
		return "mismatch", err
	case err != nil:
		return "query_failed", err
	}
	switch state {
	case "SUCCESS":
		if receipt.OrderID != o.ID {
			if recordErr := s.Store.RecordPaymentDiscrepancy(ctx, o.ID, "query", "order_mismatch", time.Now()); recordErr != nil {
				return "record_failed", recordErr
			}
			return "mismatch", store.ErrPaymentMismatch
		}
		err = s.Store.Confirm(ctx, receipt)
		if errors.Is(err, store.ErrPaymentMismatch) {
			if recordErr := s.Store.RecordPaymentDiscrepancy(ctx, o.ID, "query", "order_mismatch", time.Now()); recordErr != nil {
				return "record_failed", recordErr
			}
			return "mismatch", err
		}
		if err != nil {
			return "persist_failed", err
		}
		return "confirmed", nil
	case "CLOSED":
		return "closed", s.Store.Close(ctx, o.ID)
	case "NOTPAY":
		if now.Unix() < o.Expires {
			return "waiting", nil
		}
		if err = s.Gateway.Close(ctx, o.ID); err != nil {
			// Payment may win the race against close; keep the seat until the next verified result.
			return "close_failed", err
		}
		return "closed", s.Store.Close(ctx, o.ID)
	case "USERPAYING":
		return "processing", nil
	default:
		return "unhandled", ErrUnavailable
	}
}

func (s *Service) Run(ctx context.Context, logger *slog.Logger) {
	ticker := time.NewTicker(5 * time.Second)
	defer ticker.Stop()
	slots := make(chan struct{}, backgroundLimit)
	var workers sync.WaitGroup
	defer workers.Wait()
	for {
		if ctx.Err() != nil {
			return
		}
		now := time.Now()
		if err := s.Store.CloseIdleExpiredOrders(ctx, now); err != nil && ctx.Err() == nil {
			logger.Warn("本地过期订单清理失败")
		}
		if s.Gateway != nil {
			s.dispatch(ctx, logger, now, slots, &workers)
		}
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
		}
	}
}

func (s *Service) dispatch(ctx context.Context, logger *slog.Logger, now time.Time, slots chan struct{}, workers *sync.WaitGroup) {
	if len(slots) >= cap(slots) {
		return
	}
	jobs, err := s.Store.DuePaymentChecks(ctx, now)
	if err != nil {
		if ctx.Err() == nil {
			logger.Warn("支付核对队列读取失败")
		}
		return
	}
	for _, job := range jobs {
		if len(slots) >= cap(slots) {
			return
		}
		if ctx.Err() != nil || !s.acquire(job.OrderID, foregroundLimit+backgroundLimit) {
			continue
		}
		slots <- struct{}{}
		workers.Go(func() {
			defer func() {
				s.release(job.OrderID)
				<-slots
			}()
			s.recheck(ctx, logger, job)
		})
	}
}

func (s *Service) recheck(ctx context.Context, logger *slog.Logger, job store.PaymentCheck) {
	request, cancel := context.WithTimeout(ctx, 18*time.Second)
	defer cancel()
	order, err := s.Store.Order(request, job.StudentID, job.OrderID)
	outcome := "read_failed"
	if err == nil {
		if order.State != "pending" {
			return
		}
		outcome, err = s.check(request, order, time.Now())
	}
	if ctx.Err() != nil {
		return
	}
	delay := 20 * time.Second
	if err != nil {
		if job.LastOutcome != outcome || job.FailedAttempts == 0 {
			logger.Warn("支付状态待核对", "order", job.OrderID, "outcome", outcome)
		}
		job.FailedAttempts = min(job.FailedAttempts+1, 4)
		delay = min(15*time.Second<<job.FailedAttempts, 2*time.Minute)
	} else {
		job.FailedAttempts = 0
	}
	job.LastOutcome, job.Due = outcome, time.Now().Add(delay).Unix()
	if err := s.Store.DelayPaymentCheck(ctx, job); err != nil && ctx.Err() == nil {
		logger.Warn("保存支付重试计划失败", "order", job.OrderID)
	}
}
