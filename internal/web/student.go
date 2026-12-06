package web

import (
	"database/sql"
	"encoding/json"
	"errors"
	"net/http"
	"sort"
	"strings"
	"time"

	"github.com/Xiean730829/System-Exam/internal/payment"
	"github.com/Xiean730829/System-Exam/internal/store"
	"github.com/skip2/go-qrcode"
)

func (s *Server) exams(w http.ResponseWriter, r *http.Request, u store.User) {
	q := r.URL.Query()
	page := number(q.Get("page"), 1, 10000, 1)
	size := number(q.Get("size"), 1, 5, 5)
	now := time.Now()
	f := store.ExamFilter{Search: trim(q.Get("q"), 100), Region: trim(q.Get("region"), 60), Venue: trim(q.Get("venue"), 90),
		Open: q.Get("all") != "1", Now: now.Unix(), Student: u.ID, Limit: size, Offset: (page - 1) * size}
	month := q.Get("month")
	if from, e := time.ParseInLocation("2006-01", month, zone); e == nil {
		f.From = from.Unix()
		f.Until = from.AddDate(0, 1, 0).Unix()
	}
	options, err := s.config.Store.Regions(r.Context())
	if err != nil {
		s.dbError(w, r, u, err)
		return
	}
	out, count, err := s.config.Store.Exams(r.Context(), f)
	if err != nil {
		s.dbError(w, r, u, err)
		return
	}
	pages, prev, next := pageLinks(r, count, page, size)
	if page > pages {
		q.Set("page", "1")
		http.Redirect(w, r, r.URL.Path+"?"+q.Encode(), 303)
		return
	}
	progress, err := s.config.Store.ExamProgresses(r.Context(), u.ID, out)
	if err != nil {
		s.dbError(w, r, u, err)
		return
	}
	regions, venues := locationOptions(options, f.Region)
	s.view(w, r, "exams", Data{Title: "考试报名", View: "exams", User: u, Exams: out, Progress: progress, Search: f.Search, Region: f.Region, Venue: f.Venue, Month: month, Regions: regions, Venues: venues, Open: f.Open, Page: page, Pages: pages, Count: count, Size: size, Previous: prev, Next: next, Now: now.Unix()}, 0)
}
func locationOptions(options map[string][]string, region string) ([]string, []string) {
	var regions, venues []string
	for city, points := range options {
		regions = append(regions, city)
		if region == "" || region == city {
			venues = append(venues, points...)
		}
	}
	sort.Strings(regions)
	sort.Strings(venues)
	return regions, venues
}
func (s *Server) exam(w http.ResponseWriter, r *http.Request, u store.User) {
	exam, err := s.config.Store.Exam(r.Context(), r.PathValue("exam"))
	if err != nil {
		s.dbError(w, r, u, err)
		return
	}
	progress, err := s.config.Store.ExamProgresses(r.Context(), u.ID, []store.Exam{exam})
	if err != nil {
		s.dbError(w, r, u, err)
		return
	}
	eligible, err := s.config.Store.CanEnroll(r.Context(), u.ID, exam.ID)
	if err != nil {
		s.dbError(w, r, u, err)
		return
	}
	s.view(w, r, "exam", Data{Title: "场次详情", View: "exams", User: u, Exam: exam, Progress: progress, CanEnroll: eligible}, 0)
}
func (s *Server) enroll(w http.ResponseWriter, r *http.Request, u store.User) {
	o, err := s.config.Store.Enroll(r.Context(), u.ID, r.PathValue("exam"), s.config.Payments.Mode, time.Now())
	if err != nil {
		s.dbError(w, r, u, err)
		return
	}
	http.Redirect(w, r, "/student/pay/"+o.ID, 303)
}
func (s *Server) mine(w http.ResponseWriter, r *http.Request, u store.User) {
	rows, err := s.config.Store.Mine(r.Context(), u.ID)
	if err != nil {
		s.dbError(w, r, u, err)
		return
	}
	s.view(w, r, "mine", Data{Title: "我的报名", View: "mine", User: u, Mine: rows}, 0)
}
func (s *Server) score(w http.ResponseWriter, r *http.Request, u store.User) {
	records, err := s.config.Store.Mine(r.Context(), u.ID)
	if err != nil {
		s.dbError(w, r, u, err)
		return
	}
	d := Data{Title: "成绩查询", View: "scores", User: u, Mine: records, ExamID: r.URL.Query().Get("exam"), Search: trim(r.URL.Query().Get("no"), 36)}
	if d.ExamID != "" {
		g, err := s.config.Store.Score(r.Context(), u.ID, d.ExamID, strings.ToUpper(d.Search))
		if err == nil {
			d.Result = &g
		} else if errors.Is(err, sql.ErrNoRows) {
			d.Message = "未找到匹配的本人报名记录。"
		} else {
			s.dbError(w, r, u, err)
			return
		}
	}
	s.view(w, r, "scores", d, 0)
}
func (s *Server) paymentOrder(w http.ResponseWriter, r *http.Request, u store.User) (store.Order, bool) {
	o, err := s.config.Store.Order(r.Context(), u.ID, r.PathValue("id"))
	if err != nil {
		s.dbError(w, r, u, err)
		return o, false
	}
	return o, true
}
func (s *Server) payPage(w http.ResponseWriter, r *http.Request, u store.User) {
	o, ok := s.paymentOrder(w, r, u)
	if !ok {
		return
	}
	s.view(w, r, "pay", Data{Title: "报名缴费", View: "mine", User: u, Order: o}, 0)
}
func (s *Server) qr(w http.ResponseWriter, r *http.Request, u store.User) {
	o, ok := s.paymentOrder(w, r, u)
	if !ok {
		return
	}
	if o.Provider != "wechat" || o.State != "pending" || o.Expires <= time.Now().Unix() || o.CodeURL == "" {
		http.NotFound(w, r)
		return
	}
	image, err := qrcode.Encode(o.CodeURL, qrcode.Medium, 240)
	if err != nil {
		http.Error(w, "二维码暂不可用", 500)
		return
	}
	w.Header().Set("Content-Type", "image/png")
	_, _ = w.Write(image)
}
func (s *Server) payStatus(w http.ResponseWriter, r *http.Request, u store.User) {
	o, ok := s.paymentOrder(w, r, u)
	if !ok {
		return
	}
	w.Header().Set("Content-Type", "application/json")
	_ = json.NewEncoder(w).Encode(struct {
		State string `json:"state"`
	}{o.State})
}
func (s *Server) openPay(w http.ResponseWriter, r *http.Request, u store.User) {
	o, ok := s.paymentOrder(w, r, u)
	if !ok {
		return
	}
	if !s.limiter.Allow("checkout:"+o.ID, 6, time.Minute, time.Now()) {
		s.fail(w, r, u, 429, "操作频繁，请稍后重试。")
		return
	}
	if err := s.config.Payments.Open(r.Context(), o, time.Now()); err != nil {
		s.view(w, r, "pay", Data{Title: "报名缴费", View: "mine", User: u, Order: o, Error: "无法创建支付，请检查支付时间或稍后重试。"}, 409)
		return
	}
	http.Redirect(w, r, "/student/pay/"+o.ID, 303)
}
func (s *Server) syncPay(w http.ResponseWriter, r *http.Request, u store.User) {
	o, ok := s.paymentOrder(w, r, u)
	if !ok {
		return
	}
	if !s.limiter.Allow("query:"+o.ID, 10, time.Minute, time.Now()) {
		s.fail(w, r, u, 429, "查单频繁，请稍后重试。")
		return
	}
	if err := s.config.Payments.Sync(r.Context(), o); err != nil && !errors.Is(err, payment.ErrOrderMissing) {
		s.view(w, r, "pay", Data{Title: "报名缴费", View: "mine", User: u, Order: o, Error: "暂时无法确认支付结果，请稍后查询。"}, 502)
		return
	}
	http.Redirect(w, r, "/student/pay/"+o.ID, 303)
}
func (s *Server) mockPay(w http.ResponseWriter, r *http.Request, u store.User) {
	o, ok := s.paymentOrder(w, r, u)
	if !ok {
		return
	}
	if r.PostForm.Get("result") == "failure" && o.Provider == "mock" && o.State == "pending" {
		s.view(w, r, "pay", Data{Title: "报名缴费", View: "mine", User: u, Order: o, Message: "模拟付款失败，报名仍为待缴费。"}, 0)
		return
	}
	if r.PostForm.Get("result") != "success" {
		s.fail(w, r, u, 400, "演示付款结果无效。")
		return
	}
	if err := s.config.Payments.MockConfirm(r.Context(), o, time.Now()); err != nil {
		s.fail(w, r, u, 409, "订单无法确认。")
		return
	}
	http.Redirect(w, r, "/student/pay/"+o.ID, 303)
}
func (s *Server) notify(w http.ResponseWriter, r *http.Request) {
	r.Body = http.MaxBytesReader(w, r.Body, 128<<10)
	receipt, err := s.config.Payments.WeChat.Verify(r.Context(), r)
	if err != nil {
		http.Error(w, "invalid notification", 400)
		return
	}
	if err = s.config.Store.Confirm(r.Context(), receipt); err != nil {
		if errors.Is(err, store.ErrPaymentMismatch) || errors.Is(err, sql.ErrNoRows) {
			s.config.Logger.Warn("回调订单不匹配", "order", receipt.OrderID)
			http.Error(w, "order mismatch", 400)
			return
		}
		s.config.Logger.Error("保存支付回调失败", "order", receipt.OrderID)
		http.Error(w, "retry", 500)
		return
	}
	w.WriteHeader(http.StatusNoContent)
}

func (s *Server) admissionTicket(w http.ResponseWriter, r *http.Request, u store.User) {
	ticket, err := s.config.Store.AdmissionTicket(r.Context(), u.ID, r.PathValue("id"))
	if errors.Is(err, sql.ErrNoRows) {
		s.fail(w, r, u, http.StatusNotFound, "暂时无法查看这份准考凭证。请从「我的报名」查看已确认的场次。")
		return
	}
	if err != nil {
		s.dbError(w, r, u, err)
		return
	}
	w.Header().Set("Referrer-Policy", "no-referrer")
	s.view(w, r, "ticket", Data{Title: "校内准考凭证", View: "mine", User: u, Ticket: &ticket}, 0)
}
