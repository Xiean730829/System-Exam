package web

import (
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/url"
	"sort"
	"strconv"
	"strings"
	"time"

	"github.com/Xiean730829/System-Exam/internal/contest"
	"github.com/Xiean730829/System-Exam/internal/store"
)

const contestsPath = "/student/contests"

type contestRow struct {
	contest.Item
	Date, Clock, Label, Hint, Note    string
	Past, Calendar, Upcoming, CanSign bool
	priority                          int
}
type contestPage struct {
	Interests                               string
	Rows                                    []contestRow
	Status                                  []contest.Status
	Scope, Category, Back                   string
	Saved, Changes, Upcoming, Failed, Ready int
	Enabled                                 bool
}

func presentContest(item contest.Item, now time.Time) contestRow {
	e := item.Event
	row := contestRow{Item: item, Note: e.Summary, priority: 2}
	row.Past = item.Archived || e.Ended(now)
	if e.Start > 0 {
		d := time.Unix(e.Start, 0).In(zone)
		row.Date, row.Clock, row.Label = d.Format("01/02"), d.Format("15:04"), "开赛"
		row.Note = fmt.Sprintf("线上竞赛 · 赛程 %d 分钟 · 参赛条件以比赛页为准", e.Duration/60)
		if d.Before(now) {
			row.Label = "已开赛"
		}
		if e.Ended(now) {
			row.Label = "已结束"
		}
	} else if e.Deadline != "" {
		d := e.Cutoff()
		row.Date, row.Label = d.Format("01/02"), "报名截止"
		if !e.DateOnly() {
			row.Clock = d.Format("15:04")
		} else {
			row.Clock = "按日期"
		}
		if row.Past {
			row.Label = "已截止"
		}
		if row.Note == "" {
			row.Note = "请核对参赛资格和官方报名安排。"
		}
	} else {
		d, _ := time.ParseInLocation(time.DateOnly, e.Published, zone)
		row.Date, row.Clock, row.Label = d.Format("01/02"), "公告", "查看通知"
		row.Note = "截止时间待核实，请先查看原文中的校内要求。"
		if now.After(d.AddDate(0, 0, 90)) {
			row.Past = true
			row.Label = "往期通知"
		}
	}
	if item.Archived {
		row.Label = "收藏快照"
		row.Note = "当前来源已不再列出该赛事，请核对最新通知。"
	}
	if when := e.KeyTime(); when > 0 {
		row.Hint = time.Unix(when, 0).In(zone).Format("2006年")
		row.Calendar = !row.Past && (e.Start == 0 || e.Start > now.Unix())
		row.Upcoming = row.Calendar && when < now.Add(7*24*time.Hour).Unix()
		if e.Deadline != "" && row.Upcoming {
			row.priority = 0
		} else if row.Upcoming {
			row.priority = 1
		} else {
			row.priority = 3
		}
	} else {
		row.Hint = e.Published[:4] + "年"
	}
	row.CanSign = !row.Past && e.Destination(true) != ""
	return row
}
func contestParams(q url.Values) url.Values {
	out := url.Values{}
	switch s := q.Get("scope"); s {
	case "saved", "soon", "past", "mine":
		out.Set("scope", s)
	}
	switch c := q.Get("category"); c {
	case "在线编程", "校内通知", "学会竞赛":
		out.Set("category", c)
	}
	if text := trim(q.Get("q"), 90); text != "" {
		out.Set("q", text)
	}
	if p := number(q.Get("page"), 1, 10000, 1); p > 1 {
		out.Set("page", strconv.Itoa(p))
	}
	return out
}
func contestParamsFromBack(raw string) string {
	q, _ := url.ParseQuery(raw)
	return contestParams(q).Encode()
}
func contestBack(raw string) string {
	if filters := contestParamsFromBack(raw); filters != "" {
		return contestsPath + "?" + filters
	}
	return contestsPath
}
func (s *Server) contests(w http.ResponseWriter, r *http.Request, u store.User) {
	c, err := contest.Load(r.Context(), s.config.Store, u.ID)
	if err != nil {
		s.dbError(w, r, u, err)
		return
	}
	now := time.Now().In(zone)
	q := contestParams(r.URL.Query())
	p := contestPage{Status: c.Status, Enabled: s.config.SyncContests, Scope: q.Get("scope"), Category: q.Get("category")}
	p.Interests, err = s.config.Store.ContestInterests(r.Context(), u.ID)
	if err != nil {
		s.dbError(w, r, u, err)
		return
	}
	for _, src := range c.Status {
		if src.Failed {
			p.Failed++
		}
		if src.Synced > 0 {
			p.Ready++
		}
	}
	needle := strings.ToLower(q.Get("q"))
	for _, item := range c.Items {
		row := presentContest(item, now)
		if row.Saved {
			p.Saved++
		}
		if row.Changed {
			p.Changes++
		}
		if row.Upcoming {
			p.Upcoming++
		}
		switch p.Scope {
		case "mine":
			if row.Past || !matchesInterest(row.Event, p.Interests) {
				continue
			}
		case "saved":
			if !row.Saved {
				continue
			}
		case "past":
			if !row.Past {
				continue
			}
		case "soon":
			if !row.Upcoming {
				continue
			}
		default:
			if row.Past {
				continue
			}
		}
		if p.Category != "" && row.Category != p.Category {
			continue
		}
		if !strings.Contains(strings.ToLower(row.Title+" "+row.SourceName()+" "+row.Category+" "+row.Summary), needle) {
			continue
		}
		p.Rows = append(p.Rows, row)
	}
	sort.Slice(p.Rows, func(i, j int) bool {
		a, b := p.Rows[i], p.Rows[j]
		if a.Changed != b.Changed {
			return a.Changed
		}
		if a.Past != b.Past {
			return !a.Past
		}
		if a.Past && a.Published != b.Published {
			return a.Published > b.Published
		}
		if a.priority != b.priority {
			return a.priority < b.priority
		}
		if a.KeyTime() != b.KeyTime() {
			return a.KeyTime() < b.KeyTime()
		}
		if a.Published != b.Published {
			return a.Published > b.Published
		}
		return a.ID < b.ID
	})
	const size = 5
	count := len(p.Rows)
	page := min(number(q.Get("page"), 1, 10000, 1), max(1, (count+size-1)/size))
	q.Set("page", strconv.Itoa(page))
	r.URL.RawQuery = q.Encode()
	p.Back = q.Encode()
	pages, prev, next := pageLinks(r, count, page, size)
	p.Rows = p.Rows[(page-1)*size : min(page*size, count)]
	s.view(w, r, "contests", Data{Title: "赛事发现", View: "contests", User: u, Search: q.Get("q"), Contests: p, Count: count, Page: page, Pages: pages, Previous: prev, Next: next, Now: now.Unix()}, 0)
}

func (s *Server) contestAction(w http.ResponseWriter, r *http.Request, u store.User) {
	c, err := contest.Load(r.Context(), s.config.Store, u.ID)
	if err != nil {
		s.dbError(w, r, u, err)
		return
	}
	item, ok := c.Items[r.PathValue("id")]
	if !ok {
		s.fail(w, r, u, 404, "赛事已更新，请返回赛事发现页重新查找。")
		return
	}
	row := presentContest(item, time.Now().In(zone))
	if r.Method == "POST" {
		var body string
		switch r.PostForm.Get("action") {
		case "save":
			b, _ := json.Marshal(row.Event)
			body = string(b)
		case "remove":
		default:
			s.fail(w, r, u, 400, "无效的收藏操作。")
			return
		}
		err = s.config.Store.SaveContest(r.Context(), u.ID, row.ID, body)
		if errors.Is(err, store.ErrContestLimit) {
			s.fail(w, r, u, 409, "最多关注 100 场比赛，请先整理关注列表。")
			return
		}
		if err != nil {
			s.dbError(w, r, u, err)
			return
		}
		http.Redirect(w, r, contestBack(r.PostForm.Get("back")), http.StatusSeeOther)
		return
	}
	action := r.PathValue("action")
	if action == "calendar" && row.Calendar {
		data, err := contest.Calendar(row.Event, time.Now())
		if err != nil {
			http.NotFound(w, r)
			return
		}
		w.Header().Set("Content-Type", "text/calendar; charset=utf-8")
		w.Header().Set("Content-Disposition", "attachment; filename=contest-"+row.ID+".ics")
		_, _ = w.Write(data)
		return
	}
	if action != "notice" && !(action == "signup" && row.CanSign) {
		http.NotFound(w, r)
		return
	}
	dest := row.Destination(action == "signup")
	if dest == "" {
		http.NotFound(w, r)
		return
	}
	target, _ := url.Parse(dest)
	label := "打开原始公告"
	if row.Start > 0 {
		label = "进入比赛页"
	}
	if action == "signup" {
		label = "进入报名官网"
	}
	w.Header().Set("Referrer-Policy", "no-referrer")
	s.view(w, r, "contest-detail", Data{Title: "赛事详情", View: "contests", User: u, Contest: row, Destination: dest, DestinationLabel: label, DestinationHost: target.Hostname(), ReturnTo: contestBack(r.URL.Query().Get("back")), Contests: contestPage{Back: contestParamsFromBack(r.URL.Query().Get("back"))}}, 0)
}

func matchesInterest(e contest.Event, terms string) bool {
	text := strings.ToLower(e.Title + " " + e.Category + " " + e.SourceName())
	if e.Category == "在线编程" {
		text += " 算法 程序设计"
	}
	if strings.Contains(text, "人工智能") {
		text += " ai"
	}
	for _, term := range strings.Split(terms, "，") {
		if term != "" && strings.Contains(text, strings.ToLower(term)) {
			return true
		}
	}
	return false
}

func (s *Server) interests(w http.ResponseWriter, r *http.Request, u store.User) {
	if len(r.PostForm["keywords"]) != 1 {
		s.fail(w, r, u, 400, "请一次提交一组关键词。")
		return
	}
	fields := strings.FieldsFunc(r.PostForm.Get("keywords"), func(r rune) bool { return strings.ContainsRune("，,、；;\n", r) })
	seen := map[string]bool{}
	var terms []string
	for _, field := range fields {
		term := strings.Join(strings.Fields(field), " ")
		key := strings.ToLower(term)
		if term == "" || seen[key] {
			continue
		}
		if len(terms) >= 6 || len([]rune(term)) > 20 {
			s.fail(w, r, u, 400, "最多设置 6 个方向，每个不超过 20 字。")
			return
		}
		terms = append(terms, term)
		seen[key] = true
	}
	if err := s.config.Store.SetContestInterests(r.Context(), u.ID, strings.Join(terms, "，")); err != nil {
		s.dbError(w, r, u, err)
		return
	}
	target := contestsPath
	if len(terms) > 0 {
		target += "?scope=mine"
	}
	http.Redirect(w, r, target, http.StatusSeeOther)
}

// The enrollment page reads local data only. It stays usable if discovery is unavailable.
func (s *Server) discoveryHint(r *http.Request, student int64, now time.Time) string {
	if r.URL.Query().Get("fragment") == "1" {
		return ""
	}
	terms, err := s.config.Store.ContestInterests(r.Context(), student)
	if err != nil || terms == "" {
		return ""
	}
	c, err := contest.Load(r.Context(), s.config.Store, student)
	if err != nil {
		return ""
	}
	count := 0
	for _, item := range c.Items {
		if matchesInterest(item.Event, terms) && !presentContest(item, now).Past {
			count++
		}
	}
	if count == 0 {
		return ""
	}
	return fmt.Sprintf("有 %d 项赛事匹配我的方向", count)
}
