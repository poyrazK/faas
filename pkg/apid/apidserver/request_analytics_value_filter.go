package apidserver

import (
	"context"
	"fmt"
	"net/http"

	"github.com/onebox-faas/faas/pkg/apid/analyticsrollup"
	"github.com/onebox-faas/faas/pkg/state"
)

// parseRequestAnalyticsValueFilter reads the ?country and ?consumer_id
// filters. The rollups count each dimension on its own, so a country or a
// consumer cannot be crossed with a route, a status or another grouping;
// those are refused instead of answered over the wrong requests.
func parseRequestAnalyticsValueFilter(r *http.Request) (analyticsrollup.ValueFilter, error) {
	q := r.URL.Query()
	filter, err := analyticsrollup.ParseValueFilter(q.Get("country"), q.Get("consumer_id"))
	if err != nil || !filter.Active() {
		return analyticsrollup.ValueFilter{}, err
	}
	for _, other := range []string{"status", "route", "method"} {
		if q.Get(other) != "" {
			return analyticsrollup.ValueFilter{}, fmt.Errorf("the %s filter cannot be combined with %s", filter.Kind, other)
		}
	}
	if groupBy := q.Get("group_by"); groupBy != "" && groupBy != filter.Kind {
		return analyticsrollup.ValueFilter{}, fmt.Errorf("the %s filter cannot be combined with group_by=%s; leave group_by out", filter.Kind, groupBy)
	}
	return filter, nil
}

// requestAnalyticsUnlisted counts the window's requests whose country or
// consumer the rollups did not keep: a filtered count can be short by up to
// that many. It is 0 without a country or consumer filter.
func (s *server) requestAnalyticsUnlisted(ctx context.Context, app state.App, acct state.Account, window requestAnalyticsWindow) (int64, error) {
	if !window.Value.Active() {
		return 0, nil
	}
	reader, covered := analyticsrollup.Covers(ctx, s.store, app.ID, window.From)
	if !covered {
		return 0, analyticsrollup.ErrValueFilterUncovered
	}
	return window.Value.Unlisted(ctx, reader, analyticsrollup.Query{
		AppID: app.ID, AccountID: acct.ID, From: window.From, Until: window.Until,
	})
}
