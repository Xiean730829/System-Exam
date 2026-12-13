package web

import (
	"context"
	"database/sql"
	"errors"
	"net/http"
	"time"

	"github.com/Xiean730829/System-Exam/internal/store"
)

const maxNotificationBytes = 128 << 10

func (s *Server) notify(w http.ResponseWriter, r *http.Request) {
	if r.ContentLength > maxNotificationBytes {
		http.Error(w, "notification too large", http.StatusRequestEntityTooLarge)
		return
	}
	select {
	case s.callbacks <- struct{}{}:
		defer func() { <-s.callbacks }()
	default:
		callbackBusy(w)
		return
	}
	r.Body = http.MaxBytesReader(w, r.Body, maxNotificationBytes)
	receipt, err := s.config.Payments.Gateway.Verify(r.Context(), r)
	if err != nil {
		http.Error(w, "invalid notification", http.StatusBadRequest)
		return
	}
	ctx, cancel := context.WithTimeout(r.Context(), 2*time.Second)
	defer cancel()
	if err = s.config.Store.Confirm(ctx, receipt); err != nil {
		switch {
		case errors.Is(err, store.ErrPaymentMismatch), errors.Is(err, sql.ErrNoRows):
			s.config.Logger.Warn("回调订单不匹配", "order", receipt.OrderID)
			http.Error(w, "order mismatch", http.StatusBadRequest)
		case store.IsBusy(err), errors.Is(err, context.DeadlineExceeded):
			callbackBusy(w)
		default:
			s.config.Logger.Error("保存支付回调失败", "order", receipt.OrderID)
			http.Error(w, "retry", http.StatusInternalServerError)
		}
		return
	}
	w.WriteHeader(http.StatusNoContent)
}

func callbackBusy(w http.ResponseWriter) {
	w.Header().Set("Retry-After", "3")
	http.Error(w, "retry", http.StatusServiceUnavailable)
}
