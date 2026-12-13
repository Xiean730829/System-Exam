package web

// This gateway exists only in tests and is never registered by the application.
import (
	"bytes"
	"context"
	"crypto/hmac"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"sort"
	"sync"
	"testing"
	"time"

	"github.com/Xiean730829/System-Exam/internal/payment"
	"github.com/Xiean730829/System-Exam/internal/store"
)

type wireGateway struct {
	url    string
	client *http.Client
	key    []byte
}

func (g *wireGateway) request(ctx context.Context, method, path string, data any, out any) error {
	var body io.Reader
	if data != nil {
		b, _ := json.Marshal(data)
		body = bytes.NewReader(b)
	}
	req, err := http.NewRequestWithContext(ctx, method, g.url+path, body)
	if err != nil {
		return err
	}
	resp, err := g.client.Do(req)
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	if resp.StatusCode == http.StatusConflict {
		return payment.ErrAlreadyPaid
	}
	if resp.StatusCode != http.StatusOK {
		return payment.ErrUnavailable
	}
	if out != nil {
		return json.NewDecoder(resp.Body).Decode(out)
	}
	return nil
}
func (g *wireGateway) Prepay(ctx context.Context, o store.Order) (string, error) {
	var code string
	err := g.request(ctx, "POST", "/prepay", o, &code)
	return code, err
}
func (g *wireGateway) Query(ctx context.Context, id string) (string, store.Receipt, error) {
	var result struct {
		State   string
		Receipt store.Receipt
	}
	err := g.request(ctx, "GET", "/query?id="+id, nil, &result)
	return result.State, result.Receipt, err
}
func (g *wireGateway) Close(ctx context.Context, id string) error {
	return g.request(ctx, "POST", "/close?id="+id, nil, nil)
}
func (g *wireGateway) Verify(ctx context.Context, r *http.Request) (store.Receipt, error) {
	var receipt store.Receipt
	body, err := io.ReadAll(r.Body)
	if err != nil {
		return receipt, err
	}
	mac := hmac.New(sha256.New, g.key)
	mac.Write(body)
	sig, err := hex.DecodeString(r.Header.Get("X-Test-Signature"))
	if err != nil || !hmac.Equal(sig, mac.Sum(nil)) {
		return receipt, payment.ErrNotification
	}
	err = json.Unmarshal(body, &receipt)
	return receipt, err
}

func TestNetworkGatewayLostNotificationAndRetries(t *testing.T) {
	ctx := context.Background()
	now := time.Now()
	path := filepath.Join(t.TempDir(), "checkout.db")
	db, err := store.Open(ctx, path, "wechat")
	if err != nil {
		t.Fatal(err)
	}
	for _, u := range []store.User{{Username: "teacher", Email: "t@example.invalid", Name: "老师", Role: "teacher", Password: "x"}, {Username: "student", Email: "s@example.invalid", Name: "学生", StudentNo: "S01", Role: "student", Password: "x"}} {
		if err = db.CreateUser(ctx, u); err != nil {
			t.Fatal(err)
		}
	}
	if err = db.SetCampusExamAuthority(ctx, "teacher", "TEST", true, now); err != nil {
		t.Fatal(err)
	}
	exam := store.Exam{ID: "NETWORK", Title: "考试", Region: "校区", Venue: "教学楼", Room: "101", Opens: now.Add(-time.Hour).Unix(), Closes: now.Add(time.Hour).Unix(), Starts: now.Add(2 * time.Hour).Unix(), Ends: now.Add(3 * time.Hour).Unix(), Fee: 3000, Capacity: 1}
	if err = db.CreateExam(ctx, 1, exam); err != nil {
		t.Fatal(err)
	}
	order, err := db.Enroll(ctx, 2, exam.ID, "wechat", now)
	if err != nil {
		t.Fatal(err)
	}
	var mu sync.Mutex
	var gatewayReceipt store.Receipt
	state := "NOTPAY"
	gatewayServer := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		mu.Lock()
		defer mu.Unlock()
		switch r.URL.Path {
		case "/prepay":
			var o store.Order
			if json.NewDecoder(r.Body).Decode(&o) != nil || o.ID != order.ID {
				w.WriteHeader(400)
				return
			}
			json.NewEncoder(w).Encode("weixin://test/checkout")
		case "/query":
			json.NewEncoder(w).Encode(struct {
				State   string
				Receipt store.Receipt
			}{state, gatewayReceipt})
		case "/close":
			if state == "SUCCESS" {
				w.WriteHeader(http.StatusConflict)
				return
			}
			state = "CLOSED"
			w.Write([]byte("ok"))
		default:
			w.WriteHeader(404)
		}
	}))
	defer gatewayServer.Close()
	gateway := &wireGateway{url: gatewayServer.URL, client: gatewayServer.Client(), key: []byte("test-only-independent-key")}
	svc := &payment.Service{Store: db, Gateway: gateway, Mode: "wechat", MaxCents: 3000}
	if err = svc.Open(ctx, order, now); err != nil {
		t.Fatal(err)
	}
	mu.Lock()
	state = "SUCCESS"
	gatewayReceipt = store.Receipt{OrderID: order.ID, Provider: "wechat", TransactionID: "network-payment", Currency: "CNY", Amount: order.Fee, PaidAt: now.Unix()}
	mu.Unlock()
	// The network notification is deliberately dropped, then the application database is reopened.
	if err = db.DB.Close(); err != nil {
		t.Fatal(err)
	}
	db, err = store.Open(ctx, path, "wechat")
	if err != nil {
		t.Fatal(err)
	}
	defer db.DB.Close()
	checks, err := db.DuePaymentChecks(ctx, now.Add(time.Minute))
	if err != nil || len(checks) != 1 {
		t.Fatalf("重启后核对任务: %+v %v", checks, err)
	}
	svc = &payment.Service{Store: db, Gateway: gateway, Mode: "wechat", MaxCents: 3000}
	current, err := db.Order(ctx, 2, order.ID)
	if err != nil {
		t.Fatal(err)
	}
	if err = svc.Sync(ctx, current); err != nil {
		t.Fatal(err)
	}
	if err = gateway.Close(ctx, order.ID); !errors.Is(err, payment.ErrAlreadyPaid) {
		t.Fatalf("关单冲突: %v", err)
	}
	server := Server{callbacks: make(chan struct{}, 12), config: Config{Store: db, Logger: slog.New(slog.NewTextHandler(io.Discard, nil)), Payments: svc}}
	app := httptest.NewTLSServer(http.HandlerFunc(server.notify))
	defer app.Close()
	send := func(receipt store.Receipt, good bool) (int, time.Duration) {
		b, _ := json.Marshal(receipt)
		mac := hmac.New(sha256.New, gateway.key)
		mac.Write(b)
		signature := hex.EncodeToString(mac.Sum(nil))
		if !good {
			signature = "00"
		}
		req, _ := http.NewRequest("POST", app.URL, bytes.NewReader(b))
		req.Header.Set("X-Test-Signature", signature)
		start := time.Now()
		res, err := app.Client().Do(req)
		if err != nil {
			t.Fatal(err)
		}
		io.Copy(io.Discard, res.Body)
		res.Body.Close()
		return res.StatusCode, time.Since(start)
	}
	if status, _ := send(gatewayReceipt, false); status != 400 {
		t.Fatalf("伪造签名: %d", status)
	}
	invalid := gatewayReceipt
	invalid.Amount++
	if status, _ := send(invalid, true); status != 400 {
		t.Fatalf("金额错误: %d", status)
	}
	var discrepancies int
	if err := db.QueryRowContext(ctx, "SELECT COUNT(*) FROM payment_discrepancies WHERE order_id=? AND source='notification'", order.ID).Scan(&discrepancies); err != nil || discrepancies != 1 {
		t.Fatalf("差异记录: %d %v", discrepancies, err)
	}

	durations := make([]time.Duration, 0, 100)
	for range 100 {
		status, d := send(gatewayReceipt, true)
		if status != 204 {
			t.Fatalf("重复通知: %d", status)
		}
		durations = append(durations, d)
	}
	sort.Slice(durations, func(i, j int) bool { return durations[i] < durations[j] })
	t.Logf("100 次本地 TLS 重复通知端到端延迟：P95=%s，最大=%s", durations[94], durations[99])
	if durations[99] >= 5*time.Second {
		t.Fatal("超过实验目标")
	}
	report, err := db.Report(ctx, 1, exam.ID)
	if err != nil || report.Confirmed != 1 || report.PaidCents != order.Fee {
		t.Fatal(fmt.Sprintf("重复入账: %+v %v", report, err))
	}
}
