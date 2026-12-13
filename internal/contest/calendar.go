package contest

import (
	"crypto/sha256"
	"fmt"
	"strings"
	"time"
	"unicode"
	"unicode/utf8"
)

// Calendar exports one event without inferring a time for date-only deadlines.
func Calendar(e Event, now time.Time) ([]byte, error) {
	if e.Destination(false) == "" || strings.TrimSpace(e.Title) == "" || !utf8.ValidString(e.Title) || !utf8.ValidString(e.Summary) {
		return nil, fmt.Errorf("赛事信息无效")
	}
	var start, end time.Time
	dateOnly := false
	alarm := ""
	title := e.Title
	if e.Start > 0 {
		if e.Duration <= 0 || e.Duration > 90*86400 || e.Start > 4102444800 {
			return nil, fmt.Errorf("赛事时间无效")
		}
		start = time.Unix(e.Start, 0).UTC()
		end = start.Add(time.Duration(e.Duration) * time.Second)
		alarm = "-PT1H"
	} else {
		start = e.Cutoff()
		if start.IsZero() {
			return nil, fmt.Errorf("缺少明确时间")
		}
		title = "报名截止：" + title
		dateOnly = e.DateOnly()
		if dateOnly {
			end = start.AddDate(0, 0, 1)
		} else {
			alarm = "-P1D"
		}
	}
	if !end.IsZero() {
		if !now.Before(end) {
			return nil, fmt.Errorf("赛事已结束")
		}
	} else if !now.Before(start) {
		return nil, fmt.Errorf("报名已截止")
	}
	uid := fmt.Sprintf("%x@system-exam", sha256.Sum256([]byte(e.URL+"\x00"+e.Track)))
	lines := []string{"BEGIN:VCALENDAR", "VERSION:2.0", "PRODID:-//System Exam//Contest Calendar//ZH-CN", "CALSCALE:GREGORIAN", "BEGIN:VEVENT", "UID:" + uid, "DTSTAMP:" + now.UTC().Format("20060102T150405Z")}
	if dateOnly {
		lines = append(lines, "DTSTART;VALUE=DATE:"+start.Format("20060102"), "DTEND;VALUE=DATE:"+end.Format("20060102"))
	} else {
		lines = append(lines, "DTSTART:"+start.UTC().Format("20060102T150405Z"))
		if !end.IsZero() {
			lines = append(lines, "DTEND:"+end.UTC().Format("20060102T150405Z"))
		}
	}
	lines = append(lines, "SUMMARY:"+calendarText(title), "DESCRIPTION:"+calendarText(e.Summary), "URL:"+e.Destination(false))
	if alarm != "" {
		lines = append(lines, "BEGIN:VALARM", "ACTION:DISPLAY", "DESCRIPTION:"+calendarText(title), "TRIGGER:"+alarm, "END:VALARM")
	}
	lines = append(lines, "END:VEVENT", "END:VCALENDAR")
	var b strings.Builder
	for _, line := range lines {
		foldCalendar(&b, line)
	}
	return []byte(b.String()), nil
}

func calendarText(s string) string {
	s = strings.ReplaceAll(s, "\r\n", "\n")
	var b strings.Builder
	for _, r := range s {
		switch r {
		case '\r': // Normalize lone CR to an escaped newline.
			b.WriteString(`\n`)
		case '\n':
			b.WriteString(`\n`)
		case '\\':
			b.WriteString(`\\`)
		case ';':
			b.WriteString(`\;`)
		case ',':
			b.WriteString(`\,`)
		default:
			if !unicode.IsControl(r) {
				b.WriteRune(r)
			}
		}
	}
	return b.String()
}

func foldCalendar(b *strings.Builder, line string) {
	n := 0
	for _, r := range line {
		size := utf8.RuneLen(r)
		if n+size > 75 {
			b.WriteString("\r\n ")
			n = 1
		}
		b.WriteRune(r)
		n += size
	}
	b.WriteString("\r\n")
}
