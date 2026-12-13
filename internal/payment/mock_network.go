package payment

// This demonstration transport is local to the process and has no access to storage.
import (
	"bytes"
	"context"
	"crypto/hmac"
	"crypto/rand"
	"crypto/rsa"
	"crypto/sha256"
	"crypto/tls"
	"crypto/x509"
	"crypto/x509/pkix"
	"encoding/hex"
	"encoding/json"
	"encoding/pem"
	"errors"
	"fmt"
	"io"
	"math/big"
	"net"
	"net/http"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/Xiean730829/System-Exam/internal/store"
)

var ErrMockSignature = errors.New("模拟网关签名验证失败")
var errMockExchange = errors.New("模拟网关请求失败")

const mockLimit = 16 << 10
const mockPath = "/mock/exchange"
const mockSkew = 60 * time.Second

type MockRequest struct {
	Action, OrderID string
	StudentID       int64
	Amount          int
}

type MockGateway struct {
	server   *http.Server
	listener net.Listener
	client   *http.Client
	endpoint string
	key      []byte
	handle   func(context.Context, MockRequest) (store.Receipt, error)
	mu       sync.Mutex
	seen     map[string]time.Time
}

func NewMockGateway(handle func(context.Context, MockRequest) (store.Receipt, error)) (*MockGateway, error) {
	if handle == nil {
		return nil, errMockExchange
	}
	key := make([]byte, 32)
	if _, err := rand.Read(key); err != nil {
		return nil, err
	}
	private, err := rsa.GenerateKey(rand.Reader, 2048)
	if err != nil {
		return nil, err
	}
	serial, err := rand.Int(rand.Reader, new(big.Int).Lsh(big.NewInt(1), 128))
	if err != nil {
		return nil, err
	}
	now := time.Now()
	template := &x509.Certificate{SerialNumber: serial, Subject: pkix.Name{CommonName: "localhost demonstration gateway"}, NotBefore: now.Add(-time.Minute), NotAfter: now.Add(24 * time.Hour), KeyUsage: x509.KeyUsageDigitalSignature | x509.KeyUsageKeyEncipherment | x509.KeyUsageCertSign, ExtKeyUsage: []x509.ExtKeyUsage{x509.ExtKeyUsageServerAuth}, BasicConstraintsValid: true, IsCA: true, IPAddresses: []net.IP{net.ParseIP("127.0.0.1")}}
	der, err := x509.CreateCertificate(rand.Reader, template, template, &private.PublicKey, private)
	if err != nil {
		return nil, err
	}
	cert, err := tls.X509KeyPair(pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: der}), pem.EncodeToMemory(&pem.Block{Type: "RSA PRIVATE KEY", Bytes: x509.MarshalPKCS1PrivateKey(private)}))
	if err != nil {
		return nil, err
	}
	parsed, err := x509.ParseCertificate(der)
	if err != nil {
		return nil, err
	}
	roots := x509.NewCertPool()
	roots.AddCert(parsed)
	listener, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		return nil, err
	}
	g := &MockGateway{listener: listener, endpoint: "https://" + listener.Addr().String() + mockPath, key: key, handle: handle, seen: make(map[string]time.Time)}
	transport := &http.Transport{Proxy: nil, TLSClientConfig: &tls.Config{RootCAs: roots, MinVersion: tls.VersionTLS12}, TLSHandshakeTimeout: 3 * time.Second, ResponseHeaderTimeout: 5 * time.Second, DisableKeepAlives: true}
	g.client = &http.Client{Transport: transport, Timeout: 8 * time.Second, CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}
	g.server = &http.Server{Handler: http.HandlerFunc(g.serve), ReadHeaderTimeout: 3 * time.Second, ReadTimeout: 5 * time.Second, WriteTimeout: 5 * time.Second, IdleTimeout: 5 * time.Second, MaxHeaderBytes: 8192}
	go func() {
		_ = g.server.Serve(tls.NewListener(listener, &tls.Config{Certificates: []tls.Certificate{cert}, MinVersion: tls.VersionTLS12}))
	}()
	return g, nil
}

func (g *MockGateway) signature(direction, nonce, timestamp string, body []byte) string {
	mac := hmac.New(sha256.New, g.key)
	fmt.Fprintf(mac, "%s\n%s\n%s\n", direction, nonce, timestamp)
	_, _ = mac.Write(body)
	return hex.EncodeToString(mac.Sum(nil))
}
func (g *MockGateway) valid(direction string, h http.Header, body []byte) bool {
	for _, key := range []string{"X-Mock-Nonce", "X-Mock-Time", "X-Mock-Signature"} {
		if len(h.Values(key)) != 1 {
			return false
		}
	}
	nonce, ts := h.Get("X-Mock-Nonce"), h.Get("X-Mock-Time")
	raw, err := hex.DecodeString(nonce)
	if err != nil || len(raw) != 32 {
		return false
	}
	n, err := strconv.ParseInt(ts, 10, 64)
	if err != nil {
		return false
	}
	delta := time.Since(time.Unix(n, 0))
	if delta < -mockSkew || delta > mockSkew {
		return false
	}
	given, err := hex.DecodeString(h.Get("X-Mock-Signature"))
	if err != nil {
		return false
	}
	expected, _ := hex.DecodeString(g.signature(direction, nonce, ts, body))
	return hmac.Equal(given, expected)
}
func (g *MockGateway) serve(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost || r.RequestURI != mockPath || r.Host != g.listener.Addr().String() {
		http.NotFound(w, r)
		return
	}
	body, err := io.ReadAll(http.MaxBytesReader(w, r.Body, mockLimit))
	if err != nil || !g.valid("request", r.Header, body) {
		http.Error(w, "invalid request", http.StatusBadRequest)
		return
	}
	nonce := r.Header.Get("X-Mock-Nonce")
	g.mu.Lock()
	now := time.Now()
	for n, expiry := range g.seen {
		if now.After(expiry) {
			delete(g.seen, n)
		}
	}
	_, replay := g.seen[nonce]
	if len(g.seen) >= 10000 {
		replay = true
	}
	if !replay {
		g.seen[nonce] = now.Add(2 * mockSkew)
	}
	g.mu.Unlock()
	if replay {
		http.Error(w, "invalid request", http.StatusBadRequest)
		return
	}
	var request MockRequest
	if json.Unmarshal(body, &request) != nil || (request.Action != "charge" && request.Action != "query" && request.Action != "invalid") {
		http.Error(w, "invalid request", http.StatusBadRequest)
		return
	}
	ctx, cancel := context.WithTimeout(r.Context(), 4*time.Second)
	defer cancel()
	receipt, err := g.handle(ctx, request)
	if err != nil || ctx.Err() != nil {
		http.Error(w, "gateway error", http.StatusBadGateway)
		return
	}
	result, err := json.Marshal(receipt)
	if err != nil || len(result) > mockLimit {
		http.Error(w, "gateway error", http.StatusBadGateway)
		return
	}
	ts := strconv.FormatInt(time.Now().Unix(), 10)
	sig := g.signature("response", nonce, ts, result)
	if request.Action == "invalid" {
		sig = strings.Repeat("0", 64)
	}
	w.Header().Set("Content-Type", "application/json")
	w.Header().Set("X-Mock-Nonce", nonce)
	w.Header().Set("X-Mock-Time", ts)
	w.Header().Set("X-Mock-Signature", sig)
	_, _ = w.Write(result)
}
func (g *MockGateway) Exchange(ctx context.Context, req MockRequest) (store.Receipt, error) {
	var receipt store.Receipt
	if req.Action != "charge" && req.Action != "query" && req.Action != "invalid" {
		return receipt, errMockExchange
	}
	body, err := json.Marshal(req)
	if err != nil || len(body) > mockLimit {
		return receipt, errMockExchange
	}
	random := make([]byte, 32)
	if _, err = rand.Read(random); err != nil {
		return receipt, err
	}
	nonce, ts := hex.EncodeToString(random), strconv.FormatInt(time.Now().Unix(), 10)
	request, err := http.NewRequestWithContext(ctx, http.MethodPost, g.endpoint, bytes.NewReader(body))
	if err != nil {
		return receipt, errMockExchange
	}
	request.Header.Set("Content-Type", "application/json")
	request.Header.Set("X-Mock-Nonce", nonce)
	request.Header.Set("X-Mock-Time", ts)
	request.Header.Set("X-Mock-Signature", g.signature("request", nonce, ts, body))
	response, err := g.client.Do(request)
	if err != nil {
		return receipt, err
	}
	defer response.Body.Close()
	result, err := io.ReadAll(io.LimitReader(response.Body, mockLimit+1))
	if err != nil || len(result) > mockLimit || response.StatusCode != http.StatusOK {
		return receipt, errMockExchange
	}
	if response.Header.Get("X-Mock-Nonce") != nonce || !g.valid("response", response.Header, result) {
		return receipt, ErrMockSignature
	}
	if json.Unmarshal(result, &receipt) != nil {
		return store.Receipt{}, errMockExchange
	}
	return receipt, nil
}
func (g *MockGateway) Shutdown() error {
	g.client.CloseIdleConnections()
	return g.server.Close()
}
