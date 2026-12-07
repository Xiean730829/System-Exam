package web

import (
	"crypto/hmac"
	"crypto/sha256"
	"database/sql"
	"encoding/hex"
	"errors"
	"fmt"
	"net/http"
	"net/url"
	"strconv"
	"time"

	"github.com/Xiean730829/System-Exam/internal/auth"
	"github.com/Xiean730829/System-Exam/internal/store"
)

const gradeReviewLifetime = 10 * time.Minute

func (s *Server) gradeReviewSignature(r *http.Request, teacher int64, exam string, revision, deadline int64) string {
	mac := hmac.New(sha256.New, []byte(s.publishKey))
	fmt.Fprintf(mac, "%d\n%s\n%d\n%d\n%s", teacher, exam, revision, deadline, s.cookies.Read(r, "session"))
	return hex.EncodeToString(mac.Sum(nil))
}

func (s *Server) reviewGrades(w http.ResponseWriter, r *http.Request, u store.User) {
	ctx := r.Context()
	id := r.URL.Query().Get("exam")
	exam, err := s.config.Store.OwnExam(ctx, u.ID, id)
	if err != nil {
		s.dbError(w, r, u, err)
		return
	}
	check, err := s.config.Store.GradeRelease(ctx, u.ID, id)
	if err != nil {
		s.dbError(w, r, u, err)
		return
	}
	events, err := s.config.Store.GradeEvents(ctx, u.ID, id)
	if err != nil {
		s.dbError(w, r, u, err)
		return
	}
	now := time.Now().Unix()
	d := Data{Title: "成绩发布核对", View: "teacher-grades", User: u, Exam: exam, ExamID: id, Now: now,
		GradeRelease: check, GradeAudit: events, Outstanding: check.Confirmed - check.Graded}
	if r.URL.Query().Get("refresh") == "1" && exam.Published == 0 {
		d.Message = "发布条件或成绩版本已变化，请重新核对。"
	}
	if exam.Published == 0 && exam.Ends <= now && check.Confirmed > 0 && check.Pending == 0 && d.Outstanding == 0 {
		d.CanPublish = true
		d.ReviewDeadline = now + int64(gradeReviewLifetime.Seconds())
		d.ReviewToken = s.gradeReviewSignature(r, u.ID, id, check.Revision, d.ReviewDeadline)
	}
	s.view(w, r, "grade-review", d, 0)
}

func (s *Server) publish(w http.ResponseWriter, r *http.Request, u store.User) {
	exam := r.PostForm.Get("exam")
	revision, err := strconv.ParseInt(r.PostForm.Get("revision"), 10, 64)
	deadline, deadlineErr := strconv.ParseInt(r.PostForm.Get("deadline"), 10, 64)
	token := r.PostForm.Get("review")
	now := time.Now()
	if err != nil || revision < 0 || deadlineErr != nil || deadline <= now.Unix() || len(token) != sha256.Size*2 ||
		!hmac.Equal([]byte(token), []byte(s.gradeReviewSignature(r, u.ID, exam, revision, deadline))) {
		s.fail(w, r, u, http.StatusConflict, "请重新打开该场次的发布核对页。核对有效期为 10 分钟。")
		return
	}
	if !s.limiter.Allow("publish-ip:"+s.clientIP(r), 20, 10*time.Minute, now) ||
		!s.limiter.Allow("publish-user:"+u.Username, 8, 10*time.Minute, now) {
		w.Header().Set("Retry-After", "600")
		s.fail(w, r, u, http.StatusTooManyRequests, "密码尝试次数过多，请稍后重新核对。")
		return
	}
	if !s.takeSlot(w, r, u, s.authWork, "账号服务繁忙，请稍后重试。") {
		return
	}
	defer func() { <-s.authWork }()
	if !s.verifyAccountPassword(u.Username, r.PostForm.Get("current"), u.Password) {
		s.fail(w, r, u, http.StatusForbidden, "当前密码不正确。请返回成绩核对页重试。")
		return
	}
	err = s.config.Store.Publish(r.Context(), u.ID, auth.TokenHash(s.cookies.Read(r, "session")), exam, revision, time.Now())
	if errors.Is(err, store.ErrSessionExpired) {
		s.requireLogin(w, r, "teacher")
		return
	}
	if errors.Is(err, sql.ErrNoRows) {
		// A concurrent grade edit or another publish makes the reviewed version obsolete.
		http.Redirect(w, r, "/teacher/grade-review?exam="+url.QueryEscape(exam)+"&refresh=1", http.StatusSeeOther)
		return
	}
	if err != nil {
		s.dbError(w, r, u, err)
		return
	}
	http.Redirect(w, r, "/teacher/grade-review?exam="+url.QueryEscape(exam), http.StatusSeeOther)
}
