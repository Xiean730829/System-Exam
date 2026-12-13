package contest

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"log/slog"
	"net/http"
	"sync"
	"time"

	"github.com/Xiean730829/System-Exam/internal/store"
)

const maxResponse = 2 << 20

// The four endpoints are fixed at build time. Never follow links extracted from a page.
var client = &http.Client{Timeout: 15 * time.Second, CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}

func fetch(ctx context.Context, src Source) ([]Event, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, src.Endpoint, nil)
	if err != nil {
		return nil, err
	}
	req.Header.Set("User-Agent", "System-Exam/1.0 (+https://github.com/Xiean730829/System-Exam)")
	resp, err := client.Do(req)
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()
	if resp.StatusCode != 200 {
		return nil, errors.New("unexpected HTTP status: " + resp.Status)
	}
	data, err := io.ReadAll(io.LimitReader(resp.Body, maxResponse+1))
	if err != nil || len(data) > maxResponse {
		return nil, errors.New("invalid listing size")
	}
	list := parse(src, data)
	if len(list) == 0 {
		return nil, errors.New("no valid listings")
	}
	return list, nil
}

func Run(ctx context.Context, db *store.Store, logger *slog.Logger) {
	tick := time.NewTicker(5 * time.Minute)
	defer tick.Stop()
	for {
		syncDue(ctx, db, logger, time.Now(), fetch)
		select {
		case <-ctx.Done():
			return
		case <-tick.C:
		}
	}
}
func syncDue(ctx context.Context, db *store.Store, logger *slog.Logger, now time.Time, read func(context.Context, Source) ([]Event, error)) {
	caches, err := db.ContestCaches(ctx)
	if err != nil {
		logger.Warn("赛事缓存暂不可用")
		return
	}
	next := map[string]int64{}
	for _, c := range caches {
		delay := 6 * time.Hour
		if c.Failed {
			delay = 30 * time.Minute
		}
		next[c.Source] = c.AttemptedAt + int64(delay.Seconds())
	}
	var wg sync.WaitGroup
	for _, src := range sources {
		if ctx.Err() != nil || now.Unix() < next[src.ID] {
			continue
		}
		wg.Go(func() {
			list, err := read(ctx, src)
			if ctx.Err() != nil {
				return
			}
			c := store.ContestCache{Source: src.ID, AttemptedAt: now.Unix(), Failed: err != nil || len(list) == 0}
			if !c.Failed {
				body, _ := json.Marshal(list)
				c.Body = string(body)
				c.SyncedAt = time.Now().Unix()
			}
			if err := db.SaveContestCache(ctx, c); err != nil {
				logger.Warn("赛事缓存未写入", "source", src.ID)
				return
			}
			if c.Failed {
				logger.Warn("赛事来源暂未更新，保留缓存", "source", src.ID)
				return
			}
			logger.Info("赛事同步完成", "source", src.ID, "count", len(list))
		})
	}
	wg.Wait()
}

type Item struct {
	Event
	Saved, Changed, Archived, Reviewed bool
}
type Status struct {
	Name   string
	Synced int64
	Failed bool
}
type Catalog struct {
	Items  map[string]Item
	Status []Status
}

func Load(ctx context.Context, db *store.Store, student int64) (Catalog, error) {
	result := Catalog{Items: make(map[string]Item)}
	caches, err := db.ContestCaches(ctx)
	if err != nil {
		return result, err
	}
	saved, err := db.SavedContests(ctx, student)
	if err != nil {
		return result, err
	}
	for _, raw := range reviewed() {
		if e, ok := normalize(raw); ok {
			result.Items[e.ID] = Item{Event: e, Reviewed: true}
		}
	}
	for _, src := range sources {
		status := Status{Name: src.Name}
		for _, c := range caches {
			if c.Source != src.ID {
				continue
			}
			status.Failed, status.Synced = c.Failed, c.SyncedAt
			var events []Event
			if json.Unmarshal([]byte(c.Body), &events) != nil {
				continue
			}
			for _, raw := range events {
				e, ok := normalize(raw)
				if !ok || e.Source != src.ID || e.URL == lanqiao || e.URL == ecommerce {
					continue
				}
				result.Items[e.ID] = Item{Event: e}
			}
		}
		result.Status = append(result.Status, status)
	}
	for id, body := range saved {
		var raw Event
		if json.Unmarshal([]byte(body), &raw) != nil {
			continue
		}
		old, ok := normalize(raw)
		if !ok || old.ID != id {
			continue
		}
		row, live := result.Items[id]
		if !live {
			row = Item{Event: old, Archived: true}
		} else {
			row.Changed = old.Title != row.Title || old.Deadline != row.Deadline || old.Start != row.Start || old.Duration != row.Duration
		}
		row.Saved = true
		result.Items[id] = row
	}
	return result, nil
}
