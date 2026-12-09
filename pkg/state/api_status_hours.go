package state

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"sort"
	"time"

	"github.com/onebox-faas/faas/pkg/api"
)

// APIStatusHour is an app's call status for one UTC hour
// (ADR-20261209184217 §2). Calls counts every consumer call; AppErrors,
// PlatformErrors and Refusals are the calls that ended that way, and the
// rest were answered or served. LatencyHist (request analytics buckets)
// and LatencyMaxMS cover the calls the guest answered.
type APIStatusHour struct {
	AppID          string
	AccountID      string
	HourStart      time.Time
	Calls          int64
	AppErrors      int64
	PlatformErrors int64
	Refusals       int64
	LatencyHist    []int64
	LatencyMaxMS   int32
}

// APIStatusStore keeps apps' hourly call status. Optional, like the other
// analytics stores.
type APIStatusStore interface {
	// AddAPIStatusHours adds each row's counts to the stored hour (creating
	// it), so rows from several apid replicas and flushes sum.
	AddAPIStatusHours(ctx context.Context, rows []APIStatusHour) error
	// ListAPIStatusHours lists an app's hours in [since, until), oldest
	// first.
	ListAPIStatusHours(ctx context.Context, appID string, since, until time.Time) ([]APIStatusHour, error)
	// DeleteAPIStatusHoursBefore deletes every hour before cutoff and
	// reports how many.
	DeleteAPIStatusHoursBefore(ctx context.Context, cutoff time.Time) (int64, error)
}

var (
	_ APIStatusStore = (*MemStore)(nil)
	_ APIStatusStore = (*PgStore)(nil)
)

// validateAPIStatusHour checks a row before it is added.
func validateAPIStatusHour(r APIStatusHour) error {
	switch {
	case r.AppID == "" || r.AccountID == "":
		return fmt.Errorf("%w: api status hour needs an app and an account", ErrInvalidArgument)
	case !r.HourStart.Equal(r.HourStart.UTC().Truncate(time.Hour)):
		return fmt.Errorf("%w: api status hour must start on a UTC hour", ErrInvalidArgument)
	case r.Calls < 0 || r.AppErrors < 0 || r.PlatformErrors < 0 || r.Refusals < 0 ||
		r.AppErrors+r.PlatformErrors+r.Refusals > r.Calls:
		return fmt.Errorf("%w: api status hour counts are inconsistent", ErrInvalidArgument)
	case len(r.LatencyHist) != api.RequestAnalyticsLatencyBuckets:
		return fmt.Errorf("%w: api status hour latency histogram must have %d buckets", ErrInvalidArgument, api.RequestAnalyticsLatencyBuckets)
	case r.LatencyMaxMS < 0:
		return fmt.Errorf("%w: api status hour latency max is negative", ErrInvalidArgument)
	}
	for _, c := range r.LatencyHist {
		if c < 0 {
			return fmt.Errorf("%w: api status hour latency histogram has a negative bucket", ErrInvalidArgument)
		}
	}
	return nil
}

// apiStatusKey is a MemStore row's key.
type apiStatusKey struct {
	appID string
	hour  int64
}

func (m *MemStore) AddAPIStatusHours(_ context.Context, rows []APIStatusHour) error {
	for _, r := range rows {
		if err := validateAPIStatusHour(r); err != nil {
			return err
		}
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.apiStatusHours == nil {
		m.apiStatusHours = map[apiStatusKey]APIStatusHour{}
	}
	for _, r := range rows {
		k := apiStatusKey{appID: r.AppID, hour: r.HourStart.Unix()}
		cur, ok := m.apiStatusHours[k]
		if !ok {
			cur = APIStatusHour{AppID: r.AppID, AccountID: r.AccountID, HourStart: r.HourStart.UTC(),
				LatencyHist: make([]int64, api.RequestAnalyticsLatencyBuckets)}
		}
		cur.Calls += r.Calls
		cur.AppErrors += r.AppErrors
		cur.PlatformErrors += r.PlatformErrors
		cur.Refusals += r.Refusals
		for i, c := range r.LatencyHist {
			cur.LatencyHist[i] += c
		}
		cur.LatencyMaxMS = max(cur.LatencyMaxMS, r.LatencyMaxMS)
		m.apiStatusHours[k] = cur
	}
	return nil
}

func (m *MemStore) ListAPIStatusHours(_ context.Context, appID string, since, until time.Time) ([]APIStatusHour, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	var out []APIStatusHour
	for k, r := range m.apiStatusHours {
		if k.appID == appID && !r.HourStart.Before(since) && r.HourStart.Before(until) {
			r.LatencyHist = slices.Clone(r.LatencyHist)
			out = append(out, r)
		}
	}
	sort.Slice(out, func(i, j int) bool { return out[i].HourStart.Before(out[j].HourStart) })
	return out, nil
}

func (m *MemStore) DeleteAPIStatusHoursBefore(_ context.Context, cutoff time.Time) (int64, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	var n int64
	for k, r := range m.apiStatusHours {
		if r.HourStart.Before(cutoff) {
			delete(m.apiStatusHours, k)
			n++
		}
	}
	return n, nil
}

// AddAPIStatusHours upserts every row in one statement; counts and
// histogram buckets add, the maximum latency takes the larger. A row for an
// app deleted meanwhile is dropped (the join on apps).
func (s *PgStore) AddAPIStatusHours(ctx context.Context, rows []APIStatusHour) error {
	for _, r := range rows {
		if err := validateAPIStatusHour(r); err != nil {
			return err
		}
	}
	rows = mergeAPIStatusHours(rows)
	if len(rows) == 0 {
		return nil
	}
	apps := make([]string, len(rows))
	accounts := make([]string, len(rows))
	hours := make([]time.Time, len(rows))
	calls := make([]int64, len(rows))
	appErrors := make([]int64, len(rows))
	platformErrors := make([]int64, len(rows))
	refusals := make([]int64, len(rows))
	maxes := make([]int32, len(rows))
	// Histograms travel flattened: row i's buckets are
	// hists[i*buckets : (i+1)*buckets].
	hists := make([]int64, 0, len(rows)*api.RequestAnalyticsLatencyBuckets)
	for i, r := range rows {
		apps[i], accounts[i], hours[i] = r.AppID, r.AccountID, r.HourStart.UTC()
		calls[i], appErrors[i], platformErrors[i], refusals[i] = r.Calls, r.AppErrors, r.PlatformErrors, r.Refusals
		maxes[i] = r.LatencyMaxMS
		hists = append(hists, r.LatencyHist...)
	}
	_, err := s.pool.Exec(ctx, `
		insert into api_status_hours as h (app_id, account_id, hour_start, calls, app_errors, platform_errors, refusals, latency_hist, latency_max_ms)
		select r.app_id, r.account_id, r.hour_start, r.calls, r.app_errors, r.platform_errors, r.refusals,
		       (select array_agg(v order by o) from unnest($8::bigint[]) with ordinality as x(v, o)
		         where o > (r.n - 1) * $10 and o <= r.n * $10),
		       r.latency_max_ms
		  from unnest($1::uuid[], $2::uuid[], $3::timestamptz[], $4::bigint[], $5::bigint[], $6::bigint[], $7::bigint[], $9::int[])
		       with ordinality as r(app_id, account_id, hour_start, calls, app_errors, platform_errors, refusals, latency_max_ms, n)
		  join apps a on a.id = r.app_id
		on conflict (app_id, hour_start) do update set
		    calls = h.calls + excluded.calls,
		    app_errors = h.app_errors + excluded.app_errors,
		    platform_errors = h.platform_errors + excluded.platform_errors,
		    refusals = h.refusals + excluded.refusals,
		    latency_hist = (select array_agg(a + b order by o)
		                      from unnest(h.latency_hist, excluded.latency_hist) with ordinality as t(a, b, o)),
		    latency_max_ms = greatest(h.latency_max_ms, excluded.latency_max_ms),
		    updated_at = now()`,
		apps, accounts, hours, calls, appErrors, platformErrors, refusals, hists, maxes, api.RequestAnalyticsLatencyBuckets)
	if err != nil {
		return fmt.Errorf("state: add api status hours: %w", err)
	}
	return nil
}

// mergeAPIStatusHours sums rows that share an app and hour, so one upsert
// never touches a row twice. The input is not modified.
func mergeAPIStatusHours(rows []APIStatusHour) []APIStatusHour {
	index := make(map[apiStatusKey]int, len(rows))
	out := make([]APIStatusHour, 0, len(rows))
	for _, r := range rows {
		k := apiStatusKey{appID: r.AppID, hour: r.HourStart.Unix()}
		i, ok := index[k]
		if !ok {
			r.LatencyHist = slices.Clone(r.LatencyHist)
			index[k] = len(out)
			out = append(out, r)
			continue
		}
		cur := &out[i]
		cur.Calls += r.Calls
		cur.AppErrors += r.AppErrors
		cur.PlatformErrors += r.PlatformErrors
		cur.Refusals += r.Refusals
		for j, c := range r.LatencyHist {
			cur.LatencyHist[j] += c
		}
		cur.LatencyMaxMS = max(cur.LatencyMaxMS, r.LatencyMaxMS)
	}
	return out
}

func (s *PgStore) ListAPIStatusHours(ctx context.Context, appID string, since, until time.Time) ([]APIStatusHour, error) {
	rows, err := s.pool.Query(ctx, `
		select app_id::text, account_id::text, hour_start, calls, app_errors, platform_errors, refusals, latency_hist, latency_max_ms
		  from api_status_hours
		 where app_id = $1::uuid and hour_start >= $2 and hour_start < $3
		 order by hour_start`, appID, since.UTC(), until.UTC())
	if err != nil {
		return nil, fmt.Errorf("state: list api status hours: %w", err)
	}
	defer rows.Close()
	var out []APIStatusHour
	for rows.Next() {
		var r APIStatusHour
		if err := rows.Scan(&r.AppID, &r.AccountID, &r.HourStart, &r.Calls, &r.AppErrors, &r.PlatformErrors, &r.Refusals,
			&r.LatencyHist, &r.LatencyMaxMS); err != nil {
			return nil, fmt.Errorf("state: scan api status hour: %w", err)
		}
		r.HourStart = r.HourStart.UTC()
		out = append(out, r)
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("state: list api status hours: %w", err)
	}
	return out, nil
}

func (s *PgStore) DeleteAPIStatusHoursBefore(ctx context.Context, cutoff time.Time) (int64, error) {
	if cutoff.IsZero() {
		return 0, errors.New("state: delete api status hours needs a cutoff")
	}
	tag, err := s.pool.Exec(ctx, `delete from api_status_hours where hour_start < $1`, cutoff.UTC())
	if err != nil {
		return 0, fmt.Errorf("state: delete api status hours: %w", err)
	}
	return tag.RowsAffected(), nil
}
