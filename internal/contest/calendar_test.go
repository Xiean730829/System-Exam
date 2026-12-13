package contest

import (
	"strings"
	"testing"
	"time"
	"unicode/utf8"
)

func TestCalendar(t *testing.T) {
	now := time.Date(2026, 12, 1, 0, 0, 0, 0, time.UTC)
	e := Event{Source: "cf", URL: "https://codeforces.com/contest/42", Title: strings.Repeat("比赛", 30) + "\r\nBEGIN:VALARM;evil,\\", Summary: "a,b;c\\d", Start: now.Add(24 * time.Hour).Unix(), Duration: 7200}
	data, err := Calendar(e, now)
	if err != nil {
		t.Fatal(err)
	}
	s := string(data)
	if !utf8.Valid(data) || !strings.Contains(s, "DTSTART:20261202T000000Z\r\n") || !strings.Contains(s, "DTEND:20261202T020000Z\r\n") || !strings.Contains(s, "TRIGGER:-PT1H\r\n") || strings.Contains(s, "\r\nBEGIN:VALARM;evil") {
		t.Fatalf("invalid calendar: %s", s)
	}
	for _, line := range strings.Split(s, "\r\n") {
		if len(line) > 75 {
			t.Fatalf("long line %d", len(line))
		}
	}
	e = Event{Source: "hfut", URL: "https://maths.hfut.edu.cn/info/1047/7742.htm", Title: "报名", Deadline: "2026-12-18"}
	data, err = Calendar(e, now)
	if err != nil {
		t.Fatal(err)
	}
	s = string(data)
	if !strings.Contains(s, "DTSTART;VALUE=DATE:20261218\r\nDTEND;VALUE=DATE:20261219\r\n") || strings.Contains(s, "BEGIN:VALARM") {
		t.Fatalf("date semantics: %s", s)
	}
	e.Deadline = "2026-12-18 14:00"
	data, err = Calendar(e, now)
	if err != nil {
		t.Fatal(err)
	}
	s = string(data)
	if !strings.Contains(s, "DTSTART:20261218T060000Z") || !strings.Contains(s, "TRIGGER:-P1D") || strings.Contains(s, "DTEND") {
		t.Fatalf("deadline semantics: %s", s)
	}
	for _, bad := range []Event{{Source: "cf", URL: "https://evil.example/", Title: "bad", Start: now.Add(time.Hour).Unix(), Duration: 3600}, {Source: "cf", URL: "https://codeforces.com/contest/1", Title: "bad"}, {Source: "cf", URL: "https://codeforces.com/contest/1", Title: "bad", Start: now.Add(-time.Hour).Unix(), Duration: 60}} {
		if _, err := Calendar(bad, now); err == nil {
			t.Fatalf("accepted invalid event %+v", bad)
		}
	}
}
