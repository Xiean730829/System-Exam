package web

import (
	"crypto/hmac"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"net/http"
	"strconv"
	"strings"
	"time"

	"github.com/Xiean730829/System-Exam/internal/auth"
	"github.com/Xiean730829/System-Exam/internal/payment"
	"github.com/Xiean730829/System-Exam/internal/store"
)

func (s *Server) intentMAC(r *http.Request, o store.Order, payload string) string {
	mac := hmac.New(sha256.New, []byte(s.mockKey))
	fmt.Fprintf(mac, "%s\n%d\n%s\n%d\n%s", payload, o.StudentID, o.ID, o.Fee, s.cookies.Read(r, "session"))
	return hex.EncodeToString(mac.Sum(nil))
}

func (s *Server) mockIntents(r *http.Request, o store.Order, now int64) map[string]string {
	nonce := auth.Token()
	expiry := min(o.Expires, now+300)
	intents := make(map[string]string)
	for _, action := range []string{"charge", "failure", "invalid", "lost"} {
		payload := fmt.Sprintf("%s.%d.%s", action, expiry, nonce)
		intents[action] = payload + "." + s.intentMAC(r, o, payload)
	}
	return intents
}

func (s *Server) consumeIntent(r *http.Request, o store.Order, now int64) (string, error) {
	if len(r.PostForm) != 2 || len(r.PostForm["csrf"]) != 1 || len(r.PostForm["intent"]) != 1 {
		return "", store.ErrConflict
	}
	parts := strings.Split(r.PostForm.Get("intent"), ".")
	if len(parts) != 4 || !auth.ValidToken(parts[2]) {
		return "", store.ErrConflict
	}
	expiry, err := strconv.ParseInt(parts[1], 10, 64)
	if err != nil || expiry <= now || expiry > o.Expires || !hmac.Equal([]byte(parts[3]), []byte(s.intentMAC(r, o, strings.Join(parts[:3], ".")))) {
		return "", store.ErrConflict
	}
	return parts[0], s.config.Store.ConsumeMockIntent(r.Context(), auth.TokenHash(parts[2]), expiry, now)
}

func (s *Server) mockPay(w http.ResponseWriter, r *http.Request, u store.User) {
	o, ok := s.paymentOrder(w, r, u)
	if !ok {
		return
	}
	if !s.demoMode() || o.Provider != "mock" || !o.Started {
		http.NotFound(w, r)
		return
	}
	if o.State != "pending" || o.MockRecorded {
		http.Redirect(w, r, "/student/pay/"+o.ID, http.StatusSeeOther)
		return
	}
	now := time.Now()
	if !s.limiter.Allow("simulate:"+o.ID, 12, time.Minute, now) {
		s.fail(w, r, u, 429, "操作频繁，请稍后重试。")
		return
	}
	action, err := s.consumeIntent(r, o, now.Unix())
	if err != nil {
		s.showPaymentError(w, r, u, o, store.ErrConflict, "操作凭证已使用、过期或与订单不符。请核对下方订单再操作。")
		return
	}
	if action == "failure" {
		s.view(w, r, "pay", Data{Title: "报名缴费", View: "mine", User: u, Order: o, Message: "模拟付款失败，报名仍为待缴费。"}, 0)
		return
	}
	err = s.config.Payments.Simulate(r.Context(), o, action)
	switch {
	case err == nil, errors.Is(err, payment.ErrReview):
		http.Redirect(w, r, "/student/pay/"+o.ID, http.StatusSeeOther)
	case errors.Is(err, payment.ErrMockSignature):
		s.showPaymentError(w, r, u, o, err, "回执签名无效，系统已拒绝入账。模拟订单仍为待缴费。")
	default:
		s.showPaymentError(w, r, u, o, err, "未能确认模拟支付。请刷新订单，查看最新状态。")
	}
}
