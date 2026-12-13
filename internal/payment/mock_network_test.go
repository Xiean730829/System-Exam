package payment

import (
	"bytes"
	"context"
	"encoding/hex"
	"encoding/json"
	"errors"
	"net/http"
	"strconv"
	"testing"
	"time"

	"github.com/Xiean730829/System-Exam/internal/store"
)

func TestMockGatewayExchangeAndInvalidSignature(t *testing.T) {
	gateway, err := NewMockGateway(func(_ context.Context, r MockRequest) (store.Receipt, error) {
		return store.Receipt{OrderID: r.OrderID, Amount: r.Amount, Provider: "mock", Currency: "CNY", TransactionID: "test", PaidAt: time.Now().Unix()}, nil
	})
	if err != nil {
		t.Fatal(err)
	}
	defer gateway.Shutdown()
	req := MockRequest{Action: "charge", OrderID: "order", StudentID: 7, Amount: 123}
	got, err := gateway.Exchange(context.Background(), req)
	if err != nil || got.OrderID != req.OrderID || got.Amount != req.Amount {
		t.Fatalf("exchange: %+v %v", got, err)
	}
	req.Action = "invalid"
	got, err = gateway.Exchange(context.Background(), req)
	if !errors.Is(err, ErrMockSignature) || got.OrderID != "" {
		t.Fatalf("invalid signature: %+v %v", got, err)
	}
	req.Action = "other"
	if _, err = gateway.Exchange(context.Background(), req); err == nil {
		t.Fatal("invalid action accepted")
	}
}
func TestMockGatewayRejectsReplayAndTampering(t *testing.T) {
	calls := 0
	gateway, err := NewMockGateway(func(context.Context, MockRequest) (store.Receipt, error) { calls++; return store.Receipt{}, nil })
	if err != nil {
		t.Fatal(err)
	}
	defer gateway.Shutdown()
	body, _ := json.Marshal(MockRequest{Action: "query", OrderID: "order"})
	nonce := hex.EncodeToString(bytes.Repeat([]byte{3}, 32))
	ts := strconv.FormatInt(time.Now().Unix(), 10)
	send := func(data []byte) int {
		req, _ := http.NewRequest(http.MethodPost, gateway.endpoint, bytes.NewReader(data))
		req.Header.Set("X-Mock-Nonce", nonce)
		req.Header.Set("X-Mock-Time", ts)
		req.Header.Set("X-Mock-Signature", gateway.signature("request", nonce, ts, body))
		resp, e := gateway.client.Do(req)
		if e != nil {
			t.Fatal(e)
		}
		defer resp.Body.Close()
		return resp.StatusCode
	}
	if code := send([]byte("tampered")); code != http.StatusBadRequest {
		t.Fatalf("tampered: %d", code)
	}
	if code := send(body); code != http.StatusOK {
		t.Fatalf("valid: %d", code)
	}
	if code := send(body); code != http.StatusBadRequest || calls != 1 {
		t.Fatalf("replay: %d, calls %d", code, calls)
	}
}
func TestMockGatewayCancelAndShutdown(t *testing.T) {
	gateway, err := NewMockGateway(func(ctx context.Context, _ MockRequest) (store.Receipt, error) {
		<-ctx.Done()
		return store.Receipt{}, ctx.Err()
	})
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	if _, err = gateway.Exchange(ctx, MockRequest{Action: "query"}); err == nil {
		t.Fatal("cancelled request succeeded")
	}
	if err = gateway.Shutdown(); err != nil {
		t.Fatal(err)
	}
	if _, err = gateway.Exchange(context.Background(), MockRequest{Action: "query"}); err == nil {
		t.Fatal("closed gateway accepted request")
	}
}
