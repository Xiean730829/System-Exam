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

	"github.com/Xiean730829/System-Exam/internal/store"
)

func (s *Server) gradeReviewSignature(teacher int64, exam string, revision int64) string {
	mac := hmac.New(sha256.New, []byte(s.publishKey))
	fmt.Fprintf(mac, "%d\n%s\n%d", teacher, exam, revision)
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
		d.ReviewToken = s.gradeReviewSignature(u.ID, id, check.Revision)
	}
	s.view(w, r, "grade-review", d, 0)
}

func (s *Server) publish(w http.ResponseWriter, r *http.Request, u store.User) {
	exam := r.PostForm.Get("exam")
	revision, err := strconv.ParseInt(r.PostForm.Get("revision"), 10, 64)
	token := r.PostForm.Get("review")
	if err != nil || revision < 0 || len(token) != sha256.Size*2 ||
		!hmac.Equal([]byte(token), []byte(s.gradeReviewSignature(u.ID, exam, revision))) {
		s.fail(w, r, u, http.StatusConflict, "请先打开该场次的发布核对页，再确认发布。")
		return
	}
	err = s.config.Store.Publish(r.Context(), u.ID, exam, revision, time.Now())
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
