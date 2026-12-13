package web

import (
	"net/http"
	"net/http/httptest"
	"net/url"
	"testing"
	"time"

	"github.com/Xiean730829/System-Exam/internal/auth"
	"github.com/Xiean730829/System-Exam/internal/payment"
	"github.com/Xiean730829/System-Exam/internal/store"
)

func TestMockIntentScope(t *testing.T) {
	s := &Server{mockKey: auth.Token()}
	now := time.Now().Unix()
	o := store.Order{ID: "order", StudentID: 1, Fee: 3000, Expires: now + 1800}
	request := func(session string) *http.Request {
		r := httptest.NewRequest("POST", "/student/pay/order/mock", nil)
		r.AddCookie(&http.Cookie{Name: "exam_session", Value: session})
		return r
	}
	session := auth.Token()
	intent := s.mockIntents(request(session), o, now)["charge"]
	for _, field := range []string{"session", "order", "student", "fee", "elapsed"} {
		x, key, at := o, session, now
		switch field {
		case "session":
			key = auth.Token()
		case "order":
			x.ID = "another"
		case "student":
			x.StudentID++
		case "fee":
			x.Fee++
		case "elapsed":
			at += 300
		}
		r := request(key)
		r.PostForm = url.Values{"csrf": {auth.Token()}, "intent": {intent}}
		if _, err := s.consumeIntent(r, x, at); err == nil {
			t.Fatalf("unbound: %s", field)
		}
	}
}

func TestMockRouteOnlyInDemo(t *testing.T) {
	handler, err := New(Config{Origin: "http://127.0.0.1:8080", Payments: &payment.Service{Mode: "mock"}})
	if err != nil {
		t.Fatal(err)
	}
	w := httptest.NewRecorder()
	handler.ServeHTTP(w, httptest.NewRequest("POST", "http://127.0.0.1:8080/student/pay/order/mock", nil))
	if w.Code != 404 {
		t.Fatalf("mock route status %d", w.Code)
	}
}
