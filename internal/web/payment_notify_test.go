package web

import (
	"context"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/Xiean730829/System-Exam/internal/payment"
	"github.com/Xiean730829/System-Exam/internal/store"
)

type notificationGateway struct {
	payment.Gateway
	receipt store.Receipt
	calls   int
}

func (g *notificationGateway) Verify(context.Context, *http.Request) (store.Receipt, error) {
	g.calls++
	return g.receipt, nil
}

func TestNotificationAdmissionAndRetry(t *testing.T) {
	ctx := context.Background()
	db, err := store.Open(ctx, filepath.Join(t.TempDir(), "notify.db"), "mock")
	if err != nil {
		t.Fatal(err)
	}
	defer db.DB.Close()
	now := time.Now()
	if err = db.SeedDemo(ctx, "a", "b", now); err != nil {
		t.Fatal(err)
	}
	student, err := db.UserByUsername(ctx, "student")
	if err != nil {
		t.Fatal(err)
	}
	order, err := db.Enroll(ctx, student.ID, "EX-2601", "wechat", now)
	if err != nil {
		t.Fatal(err)
	}
	if err = db.MarkStarted(ctx, order.ID, student.ID, now); err != nil {
		t.Fatal(err)
	}

	gateway := &notificationGateway{receipt: store.Receipt{OrderID: order.ID, Provider: "wechat", TransactionID: "fixture-payment",
		Currency: "CNY", Amount: order.Fee, PaidAt: now.Unix()}}
	s := Server{callbacks: make(chan struct{}, 1), config: Config{Store: db, Logger: slog.New(slog.NewTextHandler(io.Discard, nil)),
		Payments: &payment.Service{Gateway: gateway}}}
	call := func(body string) *httptest.ResponseRecorder {
		w := httptest.NewRecorder()
		s.notify(w, httptest.NewRequest(http.MethodPost, "/payments/wechat/notify", strings.NewReader(body)))
		return w
	}
	if w := call(strings.Repeat("x", maxNotificationBytes+1)); w.Code != 413 || gateway.calls != 0 {
		t.Fatalf("oversized request status=%d, calls=%d", w.Code, gateway.calls)
	}
	s.callbacks <- struct{}{}
	if w := call("{}"); w.Code != 503 || w.Header().Get("Retry-After") == "" || gateway.calls != 0 {
		t.Fatalf("exceeded capacity status=%d, calls=%d", w.Code, gateway.calls)
	}
	<-s.callbacks
	for range 2 {
		if w := call("{}"); w.Code != 204 {
			t.Fatalf("payment retry status=%d", w.Code)
		}
	}
	if verified, err := db.Order(ctx, student.ID, order.ID); err != nil || verified.State != "paid" {
		t.Fatalf("order = %+v, %v", verified, err)
	}
}
