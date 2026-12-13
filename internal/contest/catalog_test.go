package contest

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"log/slog"
	"path/filepath"
	"sync/atomic"
	"testing"
	"time"

	"github.com/Xiean730829/System-Exam/internal/store"
)

func TestParseProgrammingSchedules(t *testing.T) {
	cf := []byte(`{"status":"OK","result":[{"id":123,"name":"Test","phase":"BEFORE","durationSeconds":5400,"startTimeSeconds":1797345300},{"id":123,"name":"Copy","phase":"BEFORE","durationSeconds":5400,"startTimeSeconds":1797345300},{"id":124,"name":"Old","phase":"FINISHED","durationSeconds":5400,"startTimeSeconds":1797345300}]}`)
	if rows := parse(sources[2], cf); len(rows) != 1 || rows[0].URL != "https://codeforces.com/contest/123" {
		t.Fatalf("unexpected rows %+v", rows)
	}
	at := []byte(`<div id="contest-table-upcoming"><tbody><tr><td><time class="fixtime">2026-12-13 21:00:00+0900</time></td><td><a href="/contests/agc080">Test &amp; sample</a></td><td class="text-center">03:00</td></tr></tbody></div>`)
	rows := parse(sources[3], at)
	if len(rows) != 1 || rows[0].Duration != 10800 || time.Unix(rows[0].Start, 0).In(china).Hour() != 20 || rows[0].Title != "Test & sample" {
		t.Fatalf("bad time or title: %+v", rows)
	}
}
func TestTrustedDestinationsAndTracks(t *testing.T) {
	for _, url := range []string{"http://maths.hfut.edu.cn/info/1047/7742.htm", "https://maths.hfut.edu.cn.evil.example/info/1047/7742.htm", lanqiao + "?redirect=x", "https://example.org/", "https://maths.hfut.edu.cn/redirect"} {
		if (Event{URL: url, Source: "hfut"}).Destination(false) != "" {
			t.Fatal("bad link accepted")
		}
	}
	ids := map[string]bool{}
	for _, row := range reviewed() {
		e, ok := normalize(row)
		if !ok || ids[e.ID] || e.Destination(true) == "" {
			t.Fatalf("bad track: %v", e)
		}
		ids[e.ID] = true
		e.Signup = "https://elsewhere.invalid/"
		if e.Destination(true) != "" {
			t.Fatal("arbitrary enrollment link")
		}
	}
	day := Event{Deadline: "2027-01-20"}
	if day.Ended(time.Date(2027, 1, 20, 23, 59, 59, 0, china)) || !day.Ended(time.Date(2027, 1, 21, 0, 0, 0, 0, china)) {
		t.Fatal("date-only cutoff")
	}
}
func TestSyncFailureThrottleAndSnapshot(t *testing.T) {
	ctx := context.Background()
	db, err := store.Open(ctx, filepath.Join(t.TempDir(), "contest.db"), "mock")
	if err != nil {
		t.Fatal(err)
	}
	defer db.DB.Close()
	now := time.Now()
	if err = db.SeedDemo(ctx, "a", "b", now); err != nil {
		t.Fatal(err)
	}
	user, err := db.UserByUsername(ctx, "student")
	if err != nil {
		t.Fatal(err)
	}
	logger := slog.New(slog.NewTextHandler(io.Discard, nil))
	var calls atomic.Int32
	var fail bool
	e, _ := normalize(Event{Source: "cf", Title: "First", URL: "https://codeforces.com/contest/1", Duration: 3600, Start: now.Add(time.Hour).Unix()})
	stub := func(ctx context.Context, src Source) ([]Event, error) {
		calls.Add(1)
		if fail || src.ID != "cf" {
			return nil, errors.New("offline")
		}
		return []Event{e}, nil
	}
	syncDue(ctx, db, logger, now, stub)
	syncDue(ctx, db, logger, now.Add(time.Minute), stub)
	if calls.Load() != 4 {
		t.Fatal("unthrottled")
	}
	body, _ := json.Marshal(e)
	if err = db.SaveContest(ctx, user.ID, e.ID, string(body)); err != nil {
		t.Fatal(err)
	}
	fail = true
	syncDue(ctx, db, logger, now.Add(7*time.Hour), stub)
	load := func() Catalog {
		c, err := Load(ctx, db, user.ID)
		if err != nil {
			t.Fatal(err)
		}
		return c
	}
	c := load()
	if !c.Items[e.ID].Saved || c.Items[e.ID].Archived || !c.Status[2].Failed {
		t.Fatal("cache lost on failure")
	}
	fail = false
	e.Start += 60
	syncDue(ctx, db, logger, now.Add(8*time.Hour), stub)
	if !load().Items[e.ID].Changed {
		t.Fatal("schedule change missed")
	}
	old := e.ID
	e.URL = "https://codeforces.com/contest/2"
	syncDue(ctx, db, logger, now.Add(15*time.Hour), stub)
	if !load().Items[old].Archived {
		t.Fatal("saved item dropped")
	}
}
