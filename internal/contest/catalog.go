// Package contest collects public listings. A listing never grants admission or
// triggers enrollment, payment, or a server-side fetch of its outbound link.
package contest

import (
	"crypto/sha256"
	"encoding/json"
	"fmt"
	"html"
	"net/url"
	"regexp"
	"sort"
	"strconv"
	"strings"
	"time"
	"unicode"
	"unicode/utf8"
)

type Event struct {
	ID, Source, Title, URL, Published, Deadline, Summary, Category string
	Start, Duration                                                int64
	Track, Signup                                                  string
}

type Source struct {
	ID, Name, Endpoint string
	parse              func([]byte) []Event
}

var sources = []Source{
	{"hfut", "合工大赛事发布", "https://cxcyc.hfut.edu.cn/jshd/ssfb.htm", ParseCampus},
	{"ccsp", "CCF · CCSP", "https://www.ccf.org.cn/ccsp/tzgg/", ParseCCSP},
	{"cf", "Codeforces", "https://codeforces.com/api/contest.list", parseCF},
	{"at", "AtCoder", "https://atcoder.jp/contests/", parseAt},
}

func Name(id string) string {
	for _, s := range sources {
		if s.ID == id {
			return s.Name
		}
	}
	return ""
}

var china = time.FixedZone("CST", 8*3600)

const lanqiao = "https://maths.hfut.edu.cn/info/1047/7742.htm"
const ecommerce = "https://som.hfut.edu.cn/info/1004/8703.htm"

// Only these individually reviewed notices have a separately verified enrollment link.
// Each deadline belongs to its own track. Date-only deadlines have no implied hour.
func reviewed() []Event {
	var rows []Event
	for _, t := range []struct{ key, name, limit string }{
		{"software", "软件、电子、人工智能、鸿蒙应用开发", "2026-12-18 14:00"},
		{"design", "视觉艺术设计、数字科技创新", "2027-04-26 14:00"},
		{"brand", "主视觉与赛事 IP 文创设计", "2026-11-30 14:00"},
	} {
		rows = append(rows, Event{Source: "hfut", URL: lanqiao, Track: t.key, Title: "蓝桥杯安徽省赛 · " + t.name, Published: "2026-11-23", Deadline: t.limit, Category: "校内通知", Summary: "全日制本科生、研究生可按赛项要求报名。设计类须同步提交作品，请核对收费与组别。", Signup: "https://dasai.lanqiao.cn/"})
	}
	return append(rows, Event{Source: "hfut", Title: "三创赛 · 第十七届全国大学生电子商务挑战赛校级选拔", URL: ecommerce, Published: "2026-11-20", Category: "校内通知", Deadline: "2027-01-20", Summary: "团队报名。留意学校后续的材料提交时间，学校审核截止日与报名截止日不同。", Signup: "https://www.3chuang.net/"})
}

var destinations = map[string]*regexp.Regexp{
	"hfut": regexp.MustCompile(`^https://[a-z0-9-]+[.]hfut[.]edu[.]cn/(info/[0-9]+/[0-9]+[.]htm|[0-9]{4}/[0-9]{4}/c[0-9]+a[0-9]+/page[.]htm|portal/app/activitydetail/[0-9]+/[0-9]+)$`),
	"ccsp": regexp.MustCompile(`^https://www[.]ccf[.]org[.]cn/ccsp/tzgg/[0-9]{4}-[0-9]{2}-[0-9]{2}/[0-9]+[.]shtml$`),
	"at":   regexp.MustCompile(`^https://atcoder[.]jp/contests/[a-zA-Z0-9_-]+$`),
	"cf":   regexp.MustCompile(`^https://codeforces[.]com/contest/[1-9][0-9]*$`),
}

func (e Event) Destination(signup bool) string {
	if re := destinations[e.Source]; re == nil || !re.MatchString(e.URL) {
		return ""
	}
	if !signup {
		return e.URL
	}
	if e.Source == "hfut" && ((e.URL == lanqiao && e.Signup == "https://dasai.lanqiao.cn/") || (e.URL == ecommerce && e.Signup == "https://www.3chuang.net/")) {
		return e.Signup
	}
	return ""
}
func (e Event) Host() string       { u, _ := url.Parse(e.Destination(false)); return u.Hostname() }
func (e Event) SourceName() string { return Name(e.Source) }
func (e Event) Cutoff() time.Time {
	layout := "2006-01-02"
	if len(e.Deadline) > 10 {
		layout += " 15:04"
	}
	d, _ := time.ParseInLocation(layout, e.Deadline, china)
	return d
}
func (e Event) DateOnly() bool { return len(e.Deadline) == 10 }
func (e Event) Ended(now time.Time) bool {
	if e.Start > 0 {
		return now.Unix() >= e.Start+e.Duration
	}
	if d := e.Cutoff(); !d.IsZero() {
		if e.DateOnly() {
			d = d.AddDate(0, 0, 1)
		}
		return !now.Before(d)
	}
	return false
}
func (e Event) KeyTime() int64 {
	if e.Start > 0 {
		return e.Start
	}
	if d := e.Cutoff(); !d.IsZero() {
		return d.Unix()
	}
	return 0
}
func normalize(e Event) (Event, bool) {
	e.Title = strings.Join(strings.Fields(e.Title), " ")
	if e.Title == "" || len(e.Title) > 600 || !utf8.ValidString(e.Title) || strings.IndexFunc(e.Title, unicode.IsControl) >= 0 || e.Destination(false) == "" {
		return Event{}, false
	}
	if e.Deadline != "" && e.Cutoff().IsZero() {
		return Event{}, false
	}
	if e.Start == 0 && e.Published == "" {
		return Event{}, false
	}
	if e.Published != "" {
		if _, err := time.Parse(time.DateOnly, e.Published); err != nil {
			return Event{}, false
		}
	}
	if e.Source == "at" || e.Source == "cf" {
		if e.Start < 1500000000 || e.Start > 4102444800 || e.Duration < 60 || e.Duration > 90*86400 {
			return Event{}, false
		}
		e.Category = "在线编程"
	} else if e.Source == "ccsp" {
		e.Category = "学会竞赛"
	} else {
		e.Category = "校内通知"
	}
	e.ID = fmt.Sprintf("%x", sha256.Sum256([]byte(e.URL+"#"+e.Track)))[:24]
	e.Signup = e.Destination(true)
	return e, true
}

func parseCF(body []byte) []Event {
	var data struct {
		Status string
		Result []struct {
			ID                                int
			Name, Phase                       string
			StartTimeSeconds, DurationSeconds int64
		}
	}
	if json.Unmarshal(body, &data) != nil || data.Status != "OK" {
		return nil
	}
	var out []Event
	for _, r := range data.Result {
		if r.Phase != "BEFORE" && r.Phase != "CODING" {
			continue
		}
		out = append(out, Event{Source: "cf", Title: r.Name, URL: fmt.Sprintf("https://codeforces.com/contest/%d", r.ID), Start: r.StartTimeSeconds, Duration: r.DurationSeconds})
	}
	return out
}

var atRow = regexp.MustCompile(`(?s)<time[^>]*>([^<]+)</time>.*?href=["']/contests/([a-zA-Z0-9_-]+)["'][^>]*>([^<]+)</a>.*?</td>\s*<td[^>]*>\s*([0-9]+):([0-9]{2})\s*</td>`)

func parseAt(body []byte) []Event {
	_, up, ok := strings.Cut(string(body), `id="contest-table-upcoming"`)
	if !ok {
		return nil
	}
	up, _, _ = strings.Cut(up, "</tbody>")
	var out []Event
	for _, row := range strings.Split(up, "</tr>") {
		m := atRow.FindStringSubmatch(row)
		if len(m) == 0 {
			continue
		}
		d, err := time.Parse("2006-01-02 15:04:05-0700", m[1])
		if err != nil {
			continue
		}
		h, err := strconv.Atoi(m[4])
		mins, _ := strconv.Atoi(m[5])
		if err != nil || h > 2160 || mins >= 60 {
			continue
		}
		out = append(out, Event{Source: "at", Title: html.UnescapeString(m[3]), URL: "https://atcoder.jp/contests/" + m[2], Start: d.Unix(), Duration: int64(h*3600 + mins*60)})
	}
	return out
}

func parse(src Source, body []byte) []Event {
	var out []Event
	seen := map[string]bool{}
	for _, raw := range src.parse(body) {
		e, ok := normalize(raw)
		if !ok || e.Source != src.ID || seen[e.ID] {
			continue
		}
		seen[e.ID] = true
		out = append(out, e)
	}
	if src.ID == "cf" || src.ID == "at" {
		sort.Slice(out, func(i, j int) bool { return out[i].Start < out[j].Start })
	}
	return out[:min(40, len(out))]
}
