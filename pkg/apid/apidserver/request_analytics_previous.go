package apidserver

import (
	"context"
	"time"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/apid/analyticsrollup"
	"github.com/onebox-faas/faas/pkg/state"
)

// attachRequestAnalyticsPrevious reads the window of the same length just
// before the analytics window from the rollups (?compare=previous), sets
// each group's Previous and returns the window's totals. It returns nil
// when that window starts past the plan's retention, the rollups do not
// cover it or the read fails: the comparison is optional, so the caller
// names it in omitted instead of failing. err is set only when the request
// itself was cancelled.
func (s *server) attachRequestAnalyticsPrevious(ctx context.Context, app state.App, acct state.Account, window requestAnalyticsWindow, groupBy string, groups []api.RequestAnalyticsGroup) (*api.RequestAnalyticsPreviousPeriod, error) {
	from, until, ok := analyticsrollup.PreviousWindow(window.From, window.Until, window.AsOf, window.Retention)
	if !ok {
		return nil, nil
	}
	reader, ok := analyticsrollup.Covers(ctx, s.store, app.ID, from)
	if !ok {
		return nil, nil
	}
	q := window.Value.Apply(analyticsrollup.Query{
		AppID: app.ID, AccountID: acct.ID, From: from, Until: until, GroupBy: groupBy, Limit: requestAnalyticsGroupLimit,
		StatusMin: window.Status.Min, StatusMax: window.Status.Max,
	})
	type read struct {
		groups, totals []analyticsrollup.Group
		unlisted       int64
	}
	got, ok, err := requestAnalyticsSampledRead(ctx, s, true, "previous period", func(ctx context.Context) (read, error) {
		groups, err := analyticsrollup.Read(ctx, reader, q)
		if err != nil || groupBy == "route" {
			return read{groups: groups, totals: groups}, err
		}
		if window.Value.Active() {
			unlisted, err := window.Value.Unlisted(ctx, reader, q)
			return read{groups: groups, totals: groups, unlisted: unlisted}, err
		}
		// As for the current window: each request is in one route row.
		totalsQuery := q
		totalsQuery.GroupBy, totalsQuery.Limit = "route", 0
		totals, err := analyticsrollup.Read(ctx, reader, totalsQuery)
		return read{groups: groups, totals: totals}, err
	})
	if err != nil || !ok {
		return nil, err
	}
	index := analyticsrollup.IndexPreviousGroups(got.groups)
	if got.unlisted > 0 {
		index.MarkFolded()
	}
	for i := range groups {
		if groups[i].Value == analyticsrollup.OtherDimension {
			continue
		}
		g, known := index.Lookup(analyticsrollup.GroupKey{Dimension: groups[i].Value, Method: groups[i].Method})
		if !known {
			continue
		}
		groups[i].Previous = &api.RequestAnalyticsGroupPrevious{
			Requests: g.Requests, ErrorRequests: g.ErrorRequests,
			ErrorRatePct: requestErrorRatePct(g.Requests, g.ErrorRequests), P95MS: int(g.P(0.95)),
		}
	}
	total := analyticsrollup.Summary(got.totals)
	return &api.RequestAnalyticsPreviousPeriod{
		From: from.Format(time.RFC3339Nano), Until: until.Format(time.RFC3339Nano),
		Requests: total.Requests, ErrorRequests: total.ErrorRequests,
		ErrorRatePct: requestErrorRatePct(total.Requests, total.ErrorRequests), ColdBoots: total.ColdBoots,
		P50MS: int(total.P50Ms), P95MS: int(total.P95Ms), P99MS: int(total.P99Ms),
		UnlistedRequests: got.unlisted,
	}, nil
}
