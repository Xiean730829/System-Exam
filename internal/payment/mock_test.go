package payment

import (
	"context"
	"errors"
	"io"
	"log/slog"
	"path/filepath"
	"sync"
	"testing"
	"time"

	"github.com/Xiean730829/System-Exam/internal/store"
)

func TestMockLostReceiptRestartAndRetry(t *testing.T) {
	ctx := context.Background()
	path := filepath.Join(t.TempDir(), "demo.db")
	must := func(err error) {
		t.Helper()
		if err != nil {
			t.Fatal(err)
		}
	}
	start := func() *Service {
		db, err := store.Open(ctx, path, "mock")
		must(err)
		s := &Service{Store: db, Mode: "mock", MaxCents: 100000}
		must(s.StartDemo())
		t.Cleanup(func() { s.StopDemo(); db.DB.Close() })
		return s
	}
	s := start()
	now := time.Now()
	must(s.Store.SeedDemo(ctx, "student", "teacher", now))
	student, err := s.Store.UserByUsername(ctx, "student")
	must(err)
	o, err := s.Store.Enroll(ctx, student.ID, "EX-2601", "mock", now)
	must(err)
	must(s.Open(ctx, o, now))
	o, err = s.Store.Order(ctx, student.ID, o.ID)
	must(err)
	if err = s.Simulate(ctx, o, "invalid"); !errors.Is(err, ErrMockSignature) {
		t.Fatalf("signature error: %v", err)
	}
	verified, err := s.Store.Order(ctx, student.ID, o.ID)
	must(err)
	if verified.State != "pending" || verified.MockRecorded {
		t.Fatal("broken signature recorded")
	}
	if err = s.Simulate(ctx, o, "lost"); !errors.Is(err, ErrReview) {
		t.Fatalf("lost: %v", err)
	}
	if _, err = s.Store.MockReceipt(ctx, o.StudentID, o.ID, o.Fee+1, true); err == nil {
		t.Fatal("wrong fee accepted")
	}
	if _, err = s.Store.MockReceipt(ctx, o.StudentID+1, o.ID, o.Fee, false); err == nil {
		t.Fatal("wrong owner accepted")
	}
	// Concurrent repeat requests must all observe one ledger transaction.
	var wg sync.WaitGroup
	results := make(chan store.Receipt, 8)
	for range cap(results) {
		wg.Go(func() {
			r, e := s.Store.MockReceipt(ctx, o.StudentID, o.ID, o.Fee, true)
			if e != nil {
				t.Error(e)
			}
			results <- r
		})
	}
	wg.Wait()
	close(results)
	receipt := <-results
	for r := range results {
		if r != receipt {
			t.Fatal("different duplicate transaction")
		}
	}
	must(s.StopDemo())
	must(s.Store.DB.Close())
	resumed := start()
	// Exercise expiry cleanup before a delayed verification.
	future := time.Unix(o.Expires+1, 0)
	must(resumed.Store.CloseIdleExpiredOrders(ctx, future))
	must(resumed.Store.Close(ctx, o.ID))
	pending, err := resumed.Store.Order(ctx, o.StudentID, o.ID)
	must(err)
	if pending.State != "pending" || !pending.MockRecorded {
		t.Fatal("released seat with recorded charge")
	}
	jobs, err := resumed.Store.DuePaymentChecks(ctx, future)
	must(err)
	if len(jobs) != 1 || jobs[0].OrderID != o.ID {
		t.Fatalf("jobs %+v", jobs)
	}
	resumed.recheck(ctx, slog.New(slog.NewTextHandler(io.Discard, nil)), jobs[0])
	paid, err := resumed.Store.Order(ctx, o.StudentID, o.ID)
	must(err)
	if paid.State != "paid" || paid.ExternalID != receipt.TransactionID || paid.LastChecked == 0 {
		t.Fatalf("not reconciled: %+v", paid)
	}
	jobs, err = resumed.Store.DuePaymentChecks(ctx, future)
	must(err)
	if len(jobs) != 0 {
		t.Fatal("completed order queued")
	}
	_, err = resumed.Store.AdmissionTicket(ctx, o.StudentID, o.Registration)
	must(err)
}
func TestMockReceiptBinding(t *testing.T) {
	now := time.Now()
	o := store.Order{ID: "test", Fee: 3100, Created: now.Unix() - 1, Expires: now.Unix() + 10}
	good := store.Receipt{OrderID: o.ID, Amount: o.Fee, Currency: "CNY", TransactionID: store.ID("SIM"), Provider: "mock", PaidAt: now.Unix()}
	if !validMockReceipt(o, good, now) {
		t.Fatal("valid receipt rejected")
	}
	for _, change := range []func(*store.Receipt){
		func(r *store.Receipt) { r.OrderID = "other" }, func(r *store.Receipt) { r.Amount++ },
		func(r *store.Receipt) { r.Currency = "other" }, func(r *store.Receipt) { r.Provider = "wechat" },
		func(r *store.Receipt) { r.TransactionID = "" }, func(r *store.Receipt) { r.PaidAt = o.Created - 1 },
		func(r *store.Receipt) { r.PaidAt = o.Expires }, func(r *store.Receipt) { r.PaidAt = now.Unix() + 1 },
	} {
		r := good
		change(&r)
		if validMockReceipt(o, r, now) {
			t.Fatalf("bad receipt: %+v", r)
		}
	}
	if err := (&Service{Mode: "wechat"}).StartDemo(); err == nil {
		t.Fatal("mixed modes allowed")
	}
}
