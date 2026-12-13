package payment

import (
	"context"
	"errors"
	"io"
	"log/slog"
	"net/http"
	"path/filepath"
	"testing"
	"time"

	"github.com/Xiean730829/System-Exam/internal/store"
)

type simulatedGateway struct {
	prepay func(context.Context, store.Order) (string, error)
	query  func(context.Context, string) (string, store.Receipt, error)
	close  func(context.Context, string) error
}

func (g simulatedGateway) Prepay(ctx context.Context, o store.Order) (string, error) {
	return g.prepay(ctx, o)
}
func (g simulatedGateway) Query(ctx context.Context, id string) (string, store.Receipt, error) {
	return g.query(ctx, id)
}
func (g simulatedGateway) Close(ctx context.Context, id string) error {
	return g.close(ctx, id)
}
func (simulatedGateway) Verify(context.Context, *http.Request) (store.Receipt, error) {
	return store.Receipt{}, ErrNotification
}

func testCheckout(t *testing.T) (*store.Store, string, store.Exam, []store.Order) {
	t.Helper()
	ctx := context.Background()
	path := filepath.Join(t.TempDir(), "pay.db")
	db, err := store.Open(ctx, path, "wechat")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = db.DB.Close() })
	for _, u := range []store.User{
		{Username: "teacher", Name: "老师", Email: "teacher@example.invalid", Role: "teacher", Password: "fixture"},
		{Username: "one", Name: "考生一", Email: "one@example.invalid", Role: "student", StudentNo: "A01", Password: "fixture"},
		{Username: "two", Name: "考生二", Email: "two@example.invalid", Role: "student", StudentNo: "A02", Password: "fixture"},
	} {
		if err = db.CreateUser(ctx, u); err != nil {
			t.Fatal(err)
		}
	}
	now := time.Now()
	exam := store.Exam{ID: "EX-PAY", Title: "校内考务", Region: "潍坊市", Venue: "考点", Room: "考场",
		Opens: now.Add(-time.Hour).Unix(), Closes: now.Add(time.Hour).Unix(), Starts: now.Add(2 * time.Hour).Unix(),
		Ends: now.Add(3 * time.Hour).Unix(), Capacity: 2, Fee: 3000}
	if err = db.SetCampusExamAuthority(ctx, "teacher", "TEST", true, now); err != nil {
		t.Fatal(err)
	}
	if err = db.CreateExam(ctx, 1, exam); err != nil {
		t.Fatal(err)
	}
	var orders []store.Order
	for _, id := range []int64{2, 3} {
		order, err := db.Enroll(ctx, id, exam.ID, "wechat", now)
		if err != nil {
			t.Fatal(err)
		}
		orders = append(orders, order)
	}
	return db, path, exam, orders
}

func TestLostCallbackAndRestart(t *testing.T) {
	ctx := context.Background()
	db, path, exam, orders := testCheckout(t)
	order := orders[0]
	receipt := store.Receipt{OrderID: order.ID, Provider: "wechat", TransactionID: "fixture-transaction",
		Currency: "CNY", Amount: order.Fee, PaidAt: time.Now().Unix()}
	gateway := simulatedGateway{
		prepay: func(context.Context, store.Order) (string, error) { return "weixin://example.invalid/session", nil },
		query:  func(context.Context, string) (string, store.Receipt, error) { return "SUCCESS", receipt, nil },
	}
	service := &Service{Store: db, Gateway: gateway, Mode: "wechat", MaxCents: 3000}
	if err := service.Open(ctx, order, time.Now()); err != nil {
		t.Fatal(err)
	}
	if err := db.DB.Close(); err != nil {
		t.Fatal(err)
	}
	reopened, err := store.Open(ctx, path, "wechat")
	if err != nil {
		t.Fatal(err)
	}
	defer reopened.DB.Close()
	service = &Service{Store: reopened, Gateway: gateway, Mode: "wechat", MaxCents: 3000}
	jobs, err := reopened.DuePaymentChecks(ctx, time.Now().Add(time.Minute))
	if err != nil || len(jobs) != 1 {
		t.Fatalf("restarted queue: %+v, %v", jobs, err)
	}
	service.recheck(ctx, slog.New(slog.NewTextHandler(io.Discard, nil)), jobs[0])
	for range 2 {
		if err = reopened.Confirm(ctx, receipt); err != nil {
			t.Fatal(err)
		}
	}
	report, err := reopened.Report(ctx, 1, exam.ID)
	if err != nil || report.Confirmed != 1 || report.PaidCents != order.Fee {
		t.Fatalf("duplicate credit or missing registration: %+v, %v", report, err)
	}
	if jobs, err = reopened.DuePaymentChecks(ctx, time.Now().Add(time.Hour)); err != nil || len(jobs) != 0 {
		t.Fatalf("terminal order still in queue: %+v, %v", jobs, err)
	}
}

func TestCloseRaceKeepsUnverifiedSeat(t *testing.T) {
	ctx := context.Background()
	db, _, exam, orders := testCheckout(t)
	order := orders[0]
	if err := db.MarkStarted(ctx, order.ID, order.StudentID, time.Now()); err != nil {
		t.Fatal(err)
	}
	if err := db.SetCode(ctx, order.ID, "weixin://example.invalid/session"); err != nil {
		t.Fatal(err)
	}
	after := time.Unix(order.Expires+180, 0)
	if err := db.CloseIdleExpiredOrders(ctx, after); err != nil {
		t.Fatal(err)
	}

	// An order that already had a payment code must not be released on a missing result.
	service := &Service{Store: db, Mode: "wechat", Gateway: simulatedGateway{
		query: func(context.Context, string) (string, store.Receipt, error) {
			return "", store.Receipt{}, ErrOrderMissing
		},
	}}
	current, err := db.Order(ctx, order.StudentID, order.ID)
	if err != nil || current.State != "pending" {
		t.Fatalf("closed a started order locally: %+v, %v", current, err)
	}
	if outcome, err := service.check(ctx, current, after); outcome != "missing_after_qr" || err == nil {
		t.Fatalf("missing order unexpectedly trusted: %s %v", outcome, err)
	}

	service.Gateway = simulatedGateway{
		query: func(context.Context, string) (string, store.Receipt, error) { return "NOTPAY", store.Receipt{}, nil },
		close: func(context.Context, string) error { return ErrAlreadyPaid },
	}
	if outcome, err := service.check(ctx, current, after); outcome != "close_failed" || !errors.Is(err, ErrAlreadyPaid) {
		t.Fatalf("close race not handled: %s %v", outcome, err)
	}
	report, err := db.Report(ctx, 1, exam.ID)
	if err != nil || report.Registered != 1 || report.Confirmed != 0 {
		t.Fatalf("seat lost or an uncertain order marked paid: %+v, %v", report, err)
	}
}

func TestCheckoutUsesPerOrderAdmission(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	db, _, _, orders := testCheckout(t)
	started := make(chan string, 2)
	release := make(chan struct{})
	finished := make(chan error, 2)
	service := &Service{Store: db, Mode: "wechat", MaxCents: 3000, Gateway: simulatedGateway{
		prepay: func(ctx context.Context, o store.Order) (string, error) {
			started <- o.ID
			select {
			case <-release:
				return "weixin://example.invalid/session", nil
			case <-ctx.Done():
				return "", ctx.Err()
			}
		},
	}}
	for _, order := range orders {
		go func() { finished <- service.Open(ctx, order, time.Now()) }()
	}
	for range 2 {
		select {
		case <-started:
		case <-ctx.Done():
			t.Fatal("different orders wait on one shared gateway lock")
		}
	}
	if err := service.Open(ctx, orders[0], time.Now()); !errors.Is(err, ErrBusy) {
		t.Fatalf("the same order started again: %v", err)
	}
	close(release)
	for range 2 {
		if err := <-finished; err != nil {
			t.Fatal(err)
		}
	}
}

func TestPaymentConflictsDoNotCredit(t *testing.T) {
	ctx := context.Background()
	db, _, exam, orders := testCheckout(t)
	now := time.Now()
	for _, order := range orders {
		if err := db.MarkStarted(ctx, order.ID, order.StudentID, now); err != nil {
			t.Fatal(err)
		}
	}
	receipt := store.Receipt{OrderID: orders[0].ID, Provider: "wechat", TransactionID: "same-transaction", Currency: "CNY", Amount: orders[0].Fee + 1, PaidAt: now.Unix()}
	if err := db.Confirm(ctx, receipt); !errors.Is(err, store.ErrPaymentMismatch) {
		t.Fatalf("金额错误: %v", err)
	}
	receipt.Amount = orders[0].Fee
	if err := db.Confirm(ctx, receipt); err != nil {
		t.Fatal(err)
	}
	if err := db.Confirm(ctx, receipt); err != nil {
		t.Fatal(err)
	}
	receipt.OrderID = orders[1].ID
	if err := db.Confirm(ctx, receipt); !errors.Is(err, store.ErrPaymentMismatch) {
		t.Fatalf("交易号重复: %v", err)
	}
	receipt.OrderID = orders[0].ID
	receipt.TransactionID = "another-transaction"
	if err := db.Confirm(ctx, receipt); !errors.Is(err, store.ErrPaymentMismatch) {
		t.Fatalf("已付款订单流水冲突: %v", err)
	}
	report, err := db.Report(ctx, 1, exam.ID)
	if err != nil || report.Confirmed != 1 || report.PaidCents != orders[0].Fee {
		t.Fatalf("入账结果: %+v %v", report, err)
	}
}

func TestPrepayTimeoutRequiresReview(t *testing.T) {
	ctx := context.Background()
	db, _, _, orders := testCheckout(t)
	order := orders[0]
	calls := 0
	gateway := simulatedGateway{
		prepay: func(context.Context, store.Order) (string, error) { calls++; return "", context.DeadlineExceeded },
		query: func(context.Context, string) (string, store.Receipt, error) {
			return "USERPAYING", store.Receipt{}, nil
		},
	}
	service := &Service{Store: db, Gateway: gateway, Mode: "wechat", MaxCents: 3000}
	if err := service.Open(ctx, order, time.Now()); !errors.Is(err, context.DeadlineExceeded) {
		t.Fatalf("首次请求: %v", err)
	}
	if err := service.Open(ctx, order, time.Now()); !errors.Is(err, ErrReview) {
		t.Fatalf("重试应先核对: %v", err)
	}
	if calls != 1 {
		t.Fatalf("重复发起付款: %d", calls)
	}
	current, err := db.Order(ctx, order.StudentID, order.ID)
	if err != nil || !current.Started {
		t.Fatalf("核对状态未保留: %+v %v", current, err)
	}
	if err = service.Sync(ctx, current); !errors.Is(err, ErrReview) {
		t.Fatalf("处理中应继续核对: %v", err)
	}
}

func TestQueryMismatchRecordsActivity(t *testing.T) {
	ctx := context.Background()
	db, _, _, orders := testCheckout(t)
	order := orders[0]
	if err := db.MarkStarted(ctx, order.ID, order.StudentID, time.Now()); err != nil {
		t.Fatal(err)
	}
	current, err := db.Order(ctx, order.StudentID, order.ID)
	if err != nil {
		t.Fatal(err)
	}
	gateway := simulatedGateway{query: func(context.Context, string) (string, store.Receipt, error) {
		return "SUCCESS", store.Receipt{OrderID: "wrong"}, nil
	}}
	service := &Service{Store: db, Gateway: gateway, Mode: "wechat", MaxCents: 3000}
	if err = service.Sync(ctx, current); !errors.Is(err, store.ErrPaymentMismatch) {
		t.Fatalf("未拒绝差异: %v", err)
	}
	current, err = db.Order(ctx, order.StudentID, order.ID)
	if err != nil || current.LastChecked == 0 || current.State != "pending" {
		t.Fatalf("查询时间或状态错误: %+v %v", current, err)
	}
	var count int
	if err = db.QueryRowContext(ctx, "SELECT COUNT(*) FROM payment_discrepancies WHERE order_id=? AND source='query'", order.ID).Scan(&count); err != nil || count != 1 {
		t.Fatalf("差异未记录: %d %v", count, err)
	}
	if err = db.Close(ctx, order.ID); err != nil {
		t.Fatal(err)
	}
	current, err = db.Order(ctx, order.StudentID, order.ID)
	if err != nil || current.ClosedAt == 0 {
		t.Fatalf("关闭时间未记录: %+v %v", current, err)
	}
}
