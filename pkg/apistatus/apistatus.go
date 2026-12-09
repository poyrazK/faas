// Package apistatus keeps an app's call status from its consumers' usage
// events (ADR-20261209184217): apid adds each newly applied event to an
// in-memory Aggregator, a Flusher writes the sums to api_status_hours every
// minute and trims hours past retention, and Summarize turns stored hours
// into availability, error rate and latency for the seller's view and the
// opt-in public block on an MCP listing.
package apistatus

import (
	"context"
	"log/slog"
	"sort"
	"sync"
	"time"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/state"
)

// Call is one consumer call as a usage event reports it.
type Call struct {
	AccountID string
	AppID     string
	At        time.Time
	// Outcome is one of the api.APICallOutcome* values.
	Outcome string
	// LatencyMS is set for calls the guest answered.
	LatencyMS int
}

type key struct {
	appID string
	hour  int64
}

// Aggregator sums calls per app and UTC hour until Take. It holds at most
// maxRows app-hours; a call for a new app-hour past that is dropped and
// counted (status is telemetry, not billing).
type Aggregator struct {
	mu      sync.Mutex
	rows    map[key]*state.APIStatusHour
	maxRows int
	dropped int64
}

// NewAggregator returns an Aggregator holding at most maxRows app-hours
// (api.APIStatusMaxPendingRows when maxRows <= 0).
func NewAggregator(maxRows int) *Aggregator {
	if maxRows <= 0 {
		maxRows = api.APIStatusMaxPendingRows
	}
	return &Aggregator{rows: map[key]*state.APIStatusHour{}, maxRows: maxRows}
}

// Add counts one call. It reports false when the call was dropped: an
// unknown outcome, a missing app, or no room for a new app-hour.
func (a *Aggregator) Add(c Call) bool {
	if a == nil || c.AppID == "" || c.AccountID == "" || !api.ValidAPICallOutcome(c.Outcome) || c.At.IsZero() {
		return false
	}
	hour := c.At.UTC().Truncate(time.Hour)
	k := key{appID: c.AppID, hour: hour.Unix()}
	a.mu.Lock()
	defer a.mu.Unlock()
	r, ok := a.rows[k]
	if !ok {
		if len(a.rows) >= a.maxRows {
			a.dropped++
			return false
		}
		r = &state.APIStatusHour{AppID: c.AppID, AccountID: c.AccountID, HourStart: hour,
			LatencyHist: make([]int64, api.RequestAnalyticsLatencyBuckets)}
		a.rows[k] = r
	}
	r.Calls++
	switch c.Outcome {
	case api.APICallOutcomeAppError:
		r.AppErrors++
	case api.APICallOutcomePlatformError:
		r.PlatformErrors++
	case api.APICallOutcomeRefused:
		r.Refusals++
	}
	if c.Outcome == api.APICallOutcomeOK || c.Outcome == api.APICallOutcomeAppError {
		if c.LatencyMS > 0 {
			ms := min(c.LatencyMS, 86_400_000)
			r.LatencyHist[latencyBucket(ms)]++
			r.LatencyMaxMS = max(r.LatencyMaxMS, int32(ms))
		}
	}
	return true
}

// latencyBucket is the request analytics histogram index for ms: the first
// bound at or above it, or the overflow bucket.
func latencyBucket(ms int) int {
	return sort.SearchInts(api.RequestAnalyticsLatencyBoundsMS[:], ms)
}

// Take returns and clears every pending row.
func (a *Aggregator) Take() []state.APIStatusHour {
	a.mu.Lock()
	defer a.mu.Unlock()
	out := make([]state.APIStatusHour, 0, len(a.rows))
	for _, r := range a.rows {
		out = append(out, *r)
	}
	clear(a.rows)
	return out
}

// Restore puts rows a failed flush took back, merging with calls added
// since, within the row cap. It reports how many rows it could not keep.
func (a *Aggregator) Restore(rows []state.APIStatusHour) int {
	a.mu.Lock()
	defer a.mu.Unlock()
	lost := 0
	for _, r := range rows {
		k := key{appID: r.AppID, hour: r.HourStart.Unix()}
		cur, ok := a.rows[k]
		if !ok {
			if len(a.rows) >= a.maxRows {
				lost++
				continue
			}
			row := r
			a.rows[k] = &row
			continue
		}
		cur.Calls += r.Calls
		cur.AppErrors += r.AppErrors
		cur.PlatformErrors += r.PlatformErrors
		cur.Refusals += r.Refusals
		for i, c := range r.LatencyHist {
			cur.LatencyHist[i] += c
		}
		cur.LatencyMaxMS = max(cur.LatencyMaxMS, r.LatencyMaxMS)
	}
	a.dropped += int64(lost)
	return lost
}

// Dropped is how many calls or rows were dropped for lack of room.
func (a *Aggregator) Dropped() int64 {
	a.mu.Lock()
	defer a.mu.Unlock()
	return a.dropped
}

// Flusher writes an Aggregator to the store and trims old hours.
type Flusher struct {
	Agg      *Aggregator
	Store    state.APIStatusStore
	Log      *slog.Logger
	Interval time.Duration
	Now      func() time.Time
	// lastTrim is when retention last ran.
	lastTrim time.Time
}

// Run flushes every Interval until ctx ends, then flushes once more.
func (f *Flusher) Run(ctx context.Context) {
	interval := f.Interval
	if interval <= 0 {
		interval = api.APIStatusFlushInterval
	}
	t := time.NewTicker(interval)
	defer t.Stop()
	for {
		select {
		case <-ctx.Done():
			flushCtx, cancel := context.WithTimeout(context.WithoutCancel(ctx), 10*time.Second)
			f.Flush(flushCtx)
			cancel()
			return
		case <-t.C:
			f.Flush(ctx)
		}
	}
}

// Flush writes pending rows; on failure it puts them back. Once an hour it
// deletes hours older than api.APIStatusRetentionDays.
func (f *Flusher) Flush(ctx context.Context) {
	log := f.Log
	if log == nil {
		log = slog.Default()
	}
	if rows := f.Agg.Take(); len(rows) > 0 {
		if err := f.Store.AddAPIStatusHours(ctx, rows); err != nil {
			lost := f.Agg.Restore(rows)
			log.Warn("api status: flush failed; will retry", "rows", len(rows), "lost", lost, "err", err)
		}
	}
	now := time.Now
	if f.Now != nil {
		now = f.Now
	}
	if t := now(); t.Sub(f.lastTrim) >= time.Hour {
		cutoff := t.UTC().Truncate(time.Hour).Add(-api.APIStatusRetentionDays * 24 * time.Hour)
		if _, err := f.Store.DeleteAPIStatusHoursBefore(ctx, cutoff); err != nil {
			log.Warn("api status: retention failed", "err", err)
			return
		}
		f.lastTrim = t
	}
}
