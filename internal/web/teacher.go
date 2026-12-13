package web

import (
	"database/sql"
	"errors"
	"fmt"
	"net/http"
	"net/url"
	"reflect"
	"regexp"
	"strconv"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/Xiean730829/System-Exam/internal/store"
)

func (s *Server) teacherExams(w http.ResponseWriter, r *http.Request, u store.User) {
	const size = 5
	page := number(r.URL.Query().Get("page"), 1, 10000, 1)
	exams, count, err := s.config.Store.Exams(r.Context(), store.ExamFilter{Teacher: u.ID, Limit: size, Offset: (page - 1) * size})
	if err != nil {
		s.dbError(w, r, u, err)
		return
	}
	classes, err := s.config.Store.Classes(r.Context(), u.ID)
	if err != nil {
		s.dbError(w, r, u, err)
		return
	}
	campus, err := s.config.Store.CampusExamAuthority(r.Context(), u.ID)
	if err != nil {
		s.dbError(w, r, u, err)
		return
	}
	pages, prev, next := pageLinks(r, count, page, size)
	s.view(w, r, "teacher", Data{Classes: classes, CanCreateCampusExam: campus, Title: "场次管理", View: "teacher-exams", User: u, Exams: exams, Page: page, Pages: pages, Previous: prev, Next: next, Count: count, Size: size}, 0)
}

var currency = regexp.MustCompile("^[0-9]{1,4}(\\.[0-9]{1,2})?$")

func cents(value string) int {
	if !currency.MatchString(value) {
		return 0
	}
	integer, fraction, _ := strings.Cut(value, ".")
	a, _ := strconv.Atoi(integer)
	if fraction == "" {
		return 100 * a
	}
	if len(fraction) == 1 {
		fraction += "0"
	}
	b, _ := strconv.Atoi(fraction)
	return 100*a + b
}
func (s *Server) createExam(w http.ResponseWriter, r *http.Request, u store.User) {
	parse := func(key string) int64 {
		date, err := time.ParseInLocation("2006-01-02T15:04", r.PostForm.Get(key), zone)
		if err != nil {
			return 0
		}
		return date.Unix()
	}
	e := store.Exam{ID: store.ID("EX"), Title: trim(r.PostForm.Get("title"), 108), Region: trim(r.PostForm.Get("region"), 60),
		Venue: trim(r.PostForm.Get("venue"), 90), Room: trim(r.PostForm.Get("room"), 90),
		Opens: parse("opens"), Closes: parse("closes"), Starts: parse("starts"), Ends: parse("ends"),
		Capacity: number(r.PostForm.Get("capacity"), 1, 500, 0), Fee: cents(r.PostForm.Get("fee"))}
	if raw := r.PostForm.Get("class"); raw != "" {
		classID, err := strconv.ParseInt(raw, 10, 64)
		if err != nil || classID <= 0 {
			s.fail(w, r, u, http.StatusBadRequest, "请选择有效的报名班级。")
			return
		}
		e.ClassID = classID
	}
	if e.Title == "" || e.Region == "" || e.Venue == "" || e.Room == "" || e.Opens <= 0 || e.Opens >= e.Closes || e.Closes > e.Starts ||
		e.Starts >= e.Ends || e.Ends <= time.Now().Unix() || e.Capacity == 0 || e.Fee < 1 || e.Fee > s.config.Payments.MaxCents {
		s.fail(w, r, u, 400, fmt.Sprintf("请核对报名、考试时间、考点、人数和费用。单笔费用上限为 ¥%.2f。", float64(s.config.Payments.MaxCents)/100))
		return
	}
	if err := s.config.Store.CreateExam(r.Context(), u.ID, e); errors.Is(err, store.ErrExamScope) {
		s.fail(w, r, u, http.StatusForbidden, "发布班级专场需要教务确认的班级，发布公开场次需要单独的考务授权。")
		return
	} else if err != nil {
		s.dbError(w, r, u, err)
		return
	}
	http.Redirect(w, r, "/teacher/exams", 303)
}
func (s *Server) teacherScope(w http.ResponseWriter, r *http.Request, u store.User, view, title string) (Data, bool) {
	q := r.URL.Query()
	d := Data{User: u, Title: title, View: view, ExamID: q.Get("exam"), ClassID: q.Get("class"), Now: time.Now().Unix()}
	list, _, err := s.config.Store.Exams(r.Context(), store.ExamFilter{Teacher: u.ID, Limit: 500})
	if err != nil {
		s.dbError(w, r, u, err)
		return d, false
	}
	d.Exams = list
	if view == "teacher-classes" && d.ExamID == "roster" {
		d.ExamID = ""
	} else if d.ExamID == "" && len(list) > 0 {
		d.ExamID = list[0].ID
	}
	if d.ExamID != "" {
		d.Exam, err = s.config.Store.OwnExam(r.Context(), u.ID, d.ExamID)
		if err == nil && q.Get("export") != "csv" {
			d.Access, err = s.config.Store.AccessSummary(r.Context(), u.ID, d.ExamID)
		}
		if err != nil {
			s.dbError(w, r, u, err)
			return d, false
		}
	}
	return d, true
}
func (s *Server) teacherEntries(w http.ResponseWriter, r *http.Request, u store.User) {
	q, parseErr := url.ParseQuery(r.URL.RawQuery)
	if parseErr != nil || len(q["exam"]) > 1 || len(q["state"]) > 1 || len(q["export"]) > 1 || len(q["filter"]) > 1 || q.Has("q") {
		s.fail(w, r, u, 400, "请在考生搜索框中重新提交筛选条件。")
		return
	}
	grades := r.URL.Path == "/teacher/grades"
	view, title := "teacher-registrations", "报名核验"
	if grades {
		view, title = "teacher-grades", "成绩管理"
	}
	d, ok := s.teacherScope(w, r, u, view, title)
	if !ok {
		return
	}
	if d.ExamID == "" {
		s.view(w, r, "teacher", d, 0)
		return
	}
	if grades {
		switch q.Get("grade") {
		case "saved":
			d.Message = "成绩草稿已保存。"
		case "changed":
			d.Error = "该考生的成绩已在其他页面更新。请核对当前成绩后再修改。"
		}
	}
	const size = 5
	d.Page = number(q.Get("page"), 1, 10000, 1)
	d.Size = size
	if q.Has("filter") {
		d.Search, ok = s.openSearch(r, d.ExamID, q.Get("filter"))
		if !ok {
			s.fail(w, r, u, 400, "搜索条件已失效。请返回名单页重新搜索。")
			return
		}
	}
	d.State = q.Get("state")
	if d.State != "pending" && d.State != "confirmed" && d.State != "expired" {
		d.State = ""
	}
	if grades {
		d.State = "confirmed"
	}
	summary, err := s.config.Store.Report(r.Context(), u.ID, d.ExamID)
	if err != nil {
		s.dbError(w, r, u, err)
		return
	}
	d.Summary = summary
	filter := store.EntryFilter{Search: d.Search, State: d.State, Limit: size, Offset: (d.Page - 1) * size}
	if q.Get("export") == "csv" {
		filter.Limit = 10000
		filter.Offset = 0
	}
	rows, count, err := s.config.Store.Entries(r.Context(), u.ID, d.ExamID, filter)
	if err != nil {
		s.dbError(w, r, u, err)
		return
	}
	if q.Get("export") == "csv" {
		action := "export_roster"
		if grades {
			action = "export_grades"
		}
		if !s.checkExamExport(w, r, u, d.ExamID, action) {
			return
		}
		if count > len(rows) {
			s.fail(w, r, u, 400, "导出范围超过 10000 条，请先缩小筛选范围。")
			return
		}
		out := make([][]string, 0, len(rows))
		headers := []string{"场次", "报名编号", "学号", "姓名", "状态"}
		if grades {
			headers = []string{"场次", "报名编号", "学号", "姓名", "成绩", "发布状态"}
		}
		for _, row := range rows {
			if grades {
				score := ""
				if row.Score.Valid {
					score = strconv.FormatInt(row.Score.Int64, 10)
				}
				status := "草稿"
				if d.Exam.Published > 0 {
					status = "已发布"
				}
				out = append(out, []string{d.ExamID, row.ID, row.StudentNo, row.Name, score, status})
			} else {
				out = append(out, []string{d.ExamID, row.ID, row.StudentNo, row.Name, registrationStatus(row.State)})
			}
		}
		if !s.checkExamExport(w, r, u, d.ExamID, action) {
			return
		}
		csvFile(w, "exam-"+d.ExamID+".csv", headers, out)
		return
	}
	d.Entries, d.Count = rows, count
	d.Pages, d.Previous, d.Next = pageLinks(r, count, d.Page, size)
	selection := r.URL.Query()
	selection.Set("exam", d.ExamID)
	selection.Set("export", "csv")
	action := "export_roster"
	if grades {
		action = "export_grades"
	}
	allowed, err := s.config.Store.ExamExportAllowed(r.Context(), u.ID, d.ExamID, action)
	if err != nil {
		s.dbError(w, r, u, err)
		return
	}
	if allowed {
		d.Export = r.URL.Path + "?" + selection.Encode()
	}
	// The publish action repeats these checks in the database to avoid a race.
	if grades && d.Exam.Published == 0 && d.Exam.Ends <= d.Now && d.Summary.Confirmed > 0 {
		release, err := s.config.Store.GradeRelease(r.Context(), u.ID, d.ExamID)
		if err != nil {
			s.dbError(w, r, u, err)
			return
		}
		d.Outstanding = release.Confirmed - release.Graded
		d.CanPublish = d.Outstanding == 0 && d.Summary.Registered == d.Summary.Confirmed
	}
	s.view(w, r, "teacher", d, 0)
}
func (s *Server) saveGrade(w http.ResponseWriter, r *http.Request, u store.User) {
	exam := r.PostForm.Get("exam")
	score := number(r.PostForm.Get("score"), 0, 100, -1)
	revision, revErr := strconv.ParseInt(r.PostForm.Get("grade_revision"), 10, 64)
	if score < 0 || revErr != nil || revision < 0 {
		s.fail(w, r, u, 400, "请刷新成绩名单再录入，成绩必须在 0–100 分之间。")
		return
	}
	err := s.config.Store.SaveGrade(r.Context(), u.ID, exam, r.PostForm.Get("registration"), score, revision, time.Now())
	if errors.Is(err, sql.ErrNoRows) {
		s.fail(w, r, u, 409, "成绩尚未开放录入、已发布或记录不在当前账号范围。")
		return
	}
	outcome := "saved"
	if errors.Is(err, store.ErrGradeChanged) {
		outcome = "changed"
	} else if err != nil {
		s.dbError(w, r, u, err)
		return
	}
	query := url.Values{"exam": {exam}, "grade": {outcome}}
	if search := trim(r.PostForm.Get("q"), 100); search != "" {
		query.Set("filter", s.sealSearch(r, "/teacher/grades", exam, search))
	}
	if page := number(r.PostForm.Get("page"), 2, 10000, 0); page != 0 {
		query.Set("page", strconv.Itoa(page))
	}
	http.Redirect(w, r, "/teacher/grades?"+query.Encode(), http.StatusSeeOther)
}
func (s *Server) classScope(w http.ResponseWriter, r *http.Request, u store.User, view, title string) (Data, bool) {
	d, ok := s.teacherScope(w, r, u, view, title)
	if !ok {
		return d, false
	}
	classes, err := s.config.Store.Classes(r.Context(), u.ID)
	if err != nil {
		s.dbError(w, r, u, err)
		return d, false
	}
	if d.Exam.ClassID > 0 {
		var scoped []store.Class
		for _, class := range classes {
			if class.ID == d.Exam.ClassID {
				scoped = []store.Class{class}
				break
			}
		}
		classes = scoped
	}
	d.Classes = classes
	if view == "teacher-classes" && d.ClassID == "" && len(classes) > 0 {
		d.ClassID = strconv.FormatInt(classes[0].ID, 10)
	}
	if d.ClassID != "" {
		for _, c := range classes {
			if strconv.FormatInt(c.ID, 10) == d.ClassID {
				d.ClassName = c.Name
				return d, true
			}
		}
		s.fail(w, r, u, 404, "班级不存在或不在当前账号范围。")
		return d, false
	}
	return d, true
}
func (s *Server) classes(w http.ResponseWriter, r *http.Request, u store.User) {
	d, ok := s.classScope(w, r, u, "teacher-classes", "班级管理")
	if !ok {
		return
	}
	q := r.URL.Query()
	if added, existing := number(q.Get("added"), 0, 200, 0), number(q.Get("existing"), 0, 200, 0); added+existing > 0 && added+existing <= 200 {
		d.Message = fmt.Sprintf("名单已处理：新增 %d 人，已有相同记录 %d 条。", added, existing)
	}
	if d.ClassID != "" {
		id, _ := strconv.ParseInt(d.ClassID, 10, 64)
		d.State = r.URL.Query().Get("state")
		if d.ExamID == "" || (d.State != "missing" && d.State != "pending" && d.State != "confirmed") {
			d.State = ""
		}
		rows, err := s.config.Store.ClassEntries(r.Context(), u.ID, id, d.ExamID, d.State)
		if err != nil {
			s.dbError(w, r, u, err)
			return
		}
		d.Roster = rows
		if q.Get("export") != "csv" {
			// Keep the denominator independent of the selected registration state.
			if d.ExamID != "" {
				reports, reportErr := s.config.Store.ClassReports(r.Context(), u.ID, id, d.ExamID)
				if reportErr != nil {
					s.dbError(w, r, u, reportErr)
					return
				}
				if len(reports) != 1 {
					s.dbError(w, r, u, sql.ErrNoRows)
					return
				}
				d.ClassSummary = reports[0]
			}
			d.Count, d.Size = len(rows), 5
			d.Page = min(number(q.Get("page"), 1, 10000, 1), max(1, (d.Count+d.Size-1)/d.Size))
			d.Pages, d.Previous, d.Next = pageLinks(r, d.Count, d.Page, d.Size)
			start := (d.Page - 1) * d.Size
			d.Roster = rows[start:min(start+d.Size, d.Count)]
		}
		if d.ExamID == "" {
			s.view(w, r, "teacher", d, 0)
			return
		}
		if r.URL.Query().Get("export") == "csv" {
			if !s.checkExamExport(w, r, u, d.ExamID, "export_roster") {
				return
			}
			out := make([][]string, 0, len(rows))
			for _, row := range rows {
				out = append(out, []string{d.ClassName, d.ExamID, row.Number, row.Name, registrationStatus(row.State), row.Registration})
			}
			if !s.checkExamExport(w, r, u, d.ExamID, "export_roster") {
				return
			}
			currentClasses, err := s.config.Store.Classes(r.Context(), u.ID)
			if err != nil {
				s.dbError(w, r, u, err)
				return
			}
			valid := false
			for _, c := range currentClasses {
				if c.ID == id && c.Name == d.ClassName {
					valid = true
				}
			}
			current, err := s.config.Store.ClassEntries(r.Context(), u.ID, id, d.ExamID, d.State)
			if err != nil {
				s.dbError(w, r, u, err)
				return
			}
			if !valid || !reflect.DeepEqual(rows, current) {
				s.fail(w, r, u, http.StatusConflict, "班级权限或名单已变化，请刷新后重试。")
				return
			}
			if !s.checkExamExport(w, r, u, d.ExamID, "export_roster") {
				return
			}
			csvFile(w, "class-"+d.ClassID+".csv", []string{"班级", "考试场次", "学号", "姓名", "报名状态", "报名编号"}, out)
			return
		}
		query := r.URL.Query()
		query.Set("class", d.ClassID)
		query.Set("exam", d.ExamID)
		query.Set("export", "csv")
		allowed, err := s.config.Store.ExamExportAllowed(r.Context(), u.ID, d.ExamID, "export_roster")
		if err != nil {
			s.dbError(w, r, u, err)
			return
		}
		if allowed {
			d.Export = r.URL.Path + "?" + query.Encode()
		}
	}
	s.view(w, r, "teacher", d, 0)
}
func (s *Server) saveClass(w http.ResponseWriter, r *http.Request, u store.User) {
	if !s.demoMode() {
		s.fail(w, r, u, http.StatusForbidden, "正式班级和学生名单由考务管理员按教务记录维护。")
		return
	}
	name := trim(r.PostForm.Get("name"), 90)
	if name == "" {
		s.fail(w, r, u, 400, "请填写班级名称。")
		return
	}
	var id int64
	if raw := r.PostForm.Get("class"); raw != "" {
		var err error
		id, err = strconv.ParseInt(raw, 10, 64)
		if err != nil || id <= 0 {
			s.fail(w, r, u, http.StatusBadRequest, "请选择有效的班级。")
			return
		}
	}
	if err := s.config.Store.SaveClass(r.Context(), u.ID, id, name); err != nil {
		if strings.Contains(err.Error(), "UNIQUE constraint") {
			s.fail(w, r, u, 409, "班级名称已存在。")
			return
		}
		s.dbError(w, r, u, err)
		return
	}
	http.Redirect(w, r, "/teacher/classes", 303)
}
func (s *Server) saveMembers(w http.ResponseWriter, r *http.Request, u store.User) {
	if !s.demoMode() {
		s.fail(w, r, u, http.StatusForbidden, "正式班级和学生名单由考务管理员按教务记录维护。")
		return
	}
	class := int64(number(r.PostForm.Get("class"), 1, 1_000_000_000, 0))
	var members []store.Member
	separators := strings.NewReplacer("，", ",", "\t", ",")
	text := strings.TrimPrefix(r.PostForm.Get("roster"), "\ufeff")
	for index, line := range strings.Split(text, "\n") {
		if line = strings.TrimSpace(line); line == "" {
			continue
		}
		number, name, found := strings.Cut(separators.Replace(line), ",")
		number, name = strings.TrimSpace(number), strings.TrimSpace(name)
		if !found || strings.Contains(name, ",") || !studentNumber.MatchString(number) || name == "" || utf8.RuneCountInString(name) > 30 {
			s.fail(w, r, u, 400, fmt.Sprintf("第 %d 行格式有误，请填写「学号,姓名」。", index+1))
			return
		}
		members = append(members, store.Member{Number: number, Name: name})
	}
	if class == 0 || len(members) == 0 || len(members) > 200 {
		s.fail(w, r, u, 400, "请选择班级，每次录入 1–200 人。")
		return
	}
	result, err := s.config.Store.AddMembers(r.Context(), u.ID, class, members)
	var conflict *store.RosterConflict
	if errors.As(err, &conflict) {
		s.fail(w, r, u, http.StatusConflict, conflict.Error()+"。请核对姓名和班级，本次名单未保存。")
		return
	}
	if err != nil {
		s.dbError(w, r, u, err)
		return
	}
	query := url.Values{"class": {strconv.FormatInt(class, 10)}, "added": {strconv.Itoa(result.Added)}, "existing": {strconv.Itoa(result.Existing)}}
	http.Redirect(w, r, "/teacher/classes?"+query.Encode(), http.StatusSeeOther)
}
func (s *Server) statistics(w http.ResponseWriter, r *http.Request, u store.User) {
	d, ok := s.classScope(w, r, u, "teacher-statistics", "统计导出")
	if !ok {
		return
	}
	if d.ExamID != "" {
		id, _ := strconv.ParseInt(d.ClassID, 10, 64)
		rows, err := s.config.Store.ClassReports(r.Context(), u.ID, id, d.ExamID)
		if err != nil {
			s.dbError(w, r, u, err)
			return
		}
		d.Reports = rows
		if r.URL.Query().Get("export") == "csv" {
			beforeRoster, err := s.reportRosters(r, u, d.ExamID, rows)
			if err != nil {
				s.dbError(w, r, u, err)
				return
			}
			if !s.checkExamExport(w, r, u, d.ExamID, "export_roster") {
				return
			}
			out := make([][]string, 0, len(rows))
			for _, row := range rows {
				out = append(out, []string{d.ExamID, row.Name, strconv.Itoa(row.Size), strconv.Itoa(row.Registered), strconv.Itoa(row.Size - row.Registered), strconv.Itoa(row.Pending), strconv.Itoa(row.Confirmed)})
			}
			if !s.checkExamExport(w, r, u, d.ExamID, "export_roster") {
				return
			}
			current, err := s.config.Store.ClassReports(r.Context(), u.ID, id, d.ExamID)
			if err != nil {
				s.dbError(w, r, u, err)
				return
			}
			afterRoster, err := s.reportRosters(r, u, d.ExamID, current)
			if err != nil {
				s.dbError(w, r, u, err)
				return
			}
			if !reflect.DeepEqual(rows, current) || !reflect.DeepEqual(beforeRoster, afterRoster) {
				s.fail(w, r, u, http.StatusConflict, "班级权限或名单已变化，请刷新后重试。")
				return
			}
			if id != 0 {
				found := false
				for _, row := range current {
					if row.ID == id {
						found = true
					}
				}
				if !found {
					s.fail(w, r, u, http.StatusConflict, "班级权限已变化，请刷新后重试。")
					return
				}
			}
			if !s.checkExamExport(w, r, u, d.ExamID, "export_roster") {
				return
			}
			csvFile(w, "statistics-"+d.ExamID+".csv", []string{"考试场次", "班级", "名单人数", "已报名", "未报名", "待缴费", "已缴费"}, out)
			return
		}
		query := r.URL.Query()
		query.Set("exam", d.ExamID)
		query.Set("export", "csv")
		allowed, err := s.config.Store.ExamExportAllowed(r.Context(), u.ID, d.ExamID, "export_roster")
		if err != nil {
			s.dbError(w, r, u, err)
			return
		}
		if allowed {
			d.Export = r.URL.Path + "?" + query.Encode()
		}
	}
	s.view(w, r, "teacher", d, 0)
}

func (s *Server) checkExamExport(w http.ResponseWriter, r *http.Request, u store.User, exam, action string) bool {
	allowed, err := s.config.Store.ExamExportAllowed(r.Context(), u.ID, exam, action)
	if err != nil {
		s.dbError(w, r, u, err)
		return false
	}
	if !allowed {
		s.fail(w, r, u, http.StatusForbidden, "当前任期没有该场次的导出权限，请联系教务授权。")
		return false
	}
	return true
}

func (s *Server) reportRosters(r *http.Request, u store.User, exam string, reports []store.ClassReport) (map[int64][]store.ClassEntry, error) {
	result := make(map[int64][]store.ClassEntry, len(reports))
	for _, report := range reports {
		rows, err := s.config.Store.ClassEntries(r.Context(), u.ID, report.ID, exam, "")
		if err != nil {
			return nil, err
		}
		result[report.ID] = rows
	}
	return result, nil
}
