package contest

import (
	"fmt"
	"html"
	"net/url"
	"regexp"
	"strconv"
	"strings"
	"time"
)

var (
	campusList       = regexp.MustCompile(`(?is)<li\b[^>]*>(.*?)</li\s*>`)
	ccspList         = regexp.MustCompile(`(?is)<div\s+class=["']item["'][^>]*>(.*?)(?:<div\s+class=["']time["'][^>]*>\s*([0-9]{4}-[0-9]{2}-[0-9]{2})\s*</div\s*>)`)
	anchor           = regexp.MustCompile(`(?is)<a\b([^>]*)>(.*?)</a\s*>`)
	attr             = regexp.MustCompile(`(?is)\b(href|title|class)\s*=\s*(?:"([^"]*)"|'([^']*)')`)
	campusDate       = regexp.MustCompile(`(?is)<div\s+class=["']time3["'][^>]*>\s*([0-9]{4}-[0-9]{2}-[0-9]{2})\s*</div\s*>`)
	tags             = regexp.MustCompile(`(?s)<[^>]*>`)
	periodDeadline   = regexp.MustCompile(`报名时间(?:为|是|：|:)?\s*([0-9]{4})年[0-9]{1,2}月[0-9]{1,2}日\s*[-—至~～]\s*(?:([0-9]{4})年)?([0-9]{1,2})月([0-9]{1,2})日`)
	explicitDeadline = regexp.MustCompile(`报名截止(?:时间|日期)?(?:为|是|：|:)?\s*([0-9]{4})年([0-9]{1,2})月([0-9]{1,2})日`)
)

func attributes(s string) map[string]string {
	out := map[string]string{}
	for _, a := range attr.FindAllStringSubmatch(s, -1) {
		v := a[2]
		if v == "" {
			v = a[3]
		}
		out[strings.ToLower(a[1])] = html.UnescapeString(v)
	}
	return out
}

func normalizedDate(y, m, d string) string {
	year, e1 := strconv.Atoi(y)
	month, e2 := strconv.Atoi(m)
	day, e3 := strconv.Atoi(d)
	if e1 != nil || e2 != nil || e3 != nil || year < 2000 || year > 2100 {
		return ""
	}
	date := time.Date(year, time.Month(month), day, 0, 0, 0, 0, time.UTC)
	if date.Year() != year || int(date.Month()) != month || date.Day() != day {
		return ""
	}
	return fmt.Sprintf("%04d-%02d-%02d", year, month, day)
}

func isNotice(title string) bool {
	for _, word := range []string{"获奖", "结果", "名单", "公示", "表彰", "总结", "培训", "讲座", "成绩", "回顾", "决赛入围", "规则调整"} {
		if strings.Contains(title, word) {
			return false
		}
	}
	competition := false
	for _, word := range []string{"竞赛", "大赛", "比赛", "选拔赛", "校赛", "初赛", "分赛"} {
		if strings.Contains(title, word) {
			competition = true
			break
		}
	}
	if !competition {
		return false
	}
	for _, word := range []string{"报名", "选拔", "举办", "组织参加", "征集"} {
		if strings.Contains(title, word) {
			return true
		}
	}
	return false
}

func resolve(base, ref string) string {
	b, _ := url.Parse(base)
	u, err := url.Parse(strings.TrimSpace(ref))
	if err != nil || u == nil {
		return ""
	}
	u = b.ResolveReference(u)
	if (u.Scheme != "https" && u.Scheme != "http") || u.Hostname() == "" || u.User != nil || u.Fragment != "" {
		return ""
	}
	return u.String()
}

// ParseCampus extracts published competition notices from the campus listing.
func ParseCampus(body []byte) []Event {
	var events []Event
	seen := map[string]bool{}
	for _, row := range campusList.FindAllSubmatch(body, -1) {
		dm := campusDate.FindSubmatch(row[1])
		if dm == nil {
			continue
		}
		date := string(dm[1])
		if _, err := time.Parse("2006-01-02", date); err != nil {
			continue
		}
		for _, a := range anchor.FindAllStringSubmatch(string(row[1]), -1) {
			attrs := attributes(a[1])
			title := strings.TrimSpace(attrs["title"])
			if !isNotice(title) {
				continue
			}
			link := resolve("https://cxcyc.hfut.edu.cn/jshd/ssfb.htm", attrs["href"])
			if link == "" || seen[link] {
				continue
			}
			seen[link] = true
			events = append(events, Event{Source: "hfut", Title: title, URL: link, Published: date})
			break
		}
	}
	return events
}

func ccspDeadline(s string) string {
	s = html.UnescapeString(tags.ReplaceAllString(s, " "))
	if m := explicitDeadline.FindStringSubmatch(s); m != nil {
		return normalizedDate(m[1], m[2], m[3])
	}
	if m := periodDeadline.FindStringSubmatch(s); m != nil {
		year := m[2]
		if year == "" {
			year = m[1]
		}
		return normalizedDate(year, m[3], m[4])
	}
	return ""
}

// ParseCCSP extracts CCSP registration notices from its announcement listing.
func ParseCCSP(body []byte) []Event {
	var events []Event
	seen := map[string]bool{}
	for _, row := range ccspList.FindAllSubmatch(body, -1) {
		date := string(row[2])
		if _, err := time.Parse("2006-01-02", date); err != nil {
			continue
		}
		for _, a := range anchor.FindAllStringSubmatch(string(row[1]), -1) {
			attrs := attributes(a[1])
			if !strings.Contains(" "+attrs["class"]+" ", " name ") {
				continue
			}
			title := strings.TrimSpace(attrs["title"])
			if !isNotice(title) || !strings.Contains(strings.ToUpper(title), "CCSP") {
				continue
			}
			link := resolve("https://www.ccf.org.cn/ccsp/tzgg/", attrs["href"])
			if link == "" || seen[link] {
				continue
			}
			seen[link] = true
			events = append(events, Event{Source: "ccsp", Title: title, URL: link, Published: date, Deadline: ccspDeadline(string(row[1]))})
			break
		}
	}
	return events
}
