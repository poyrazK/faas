package mcpmanagement

import (
	"context"
	"strings"
	"time"

	"github.com/onebox-faas/faas/pkg/api"
)

type requestAnalyticsArgs struct {
	App   string `json:"app" jsonschema:"Existing app slug with app-wide diagnostic consent"`
	Since string `json:"since,omitempty" jsonschema:"Positive duration or whole days, or RFC3339 start timestamp; at most 64 bytes. Native default 24h; native retention cap applies."`
	Until string `json:"until,omitempty" jsonschema:"Optional RFC3339 exclusive window end at or before now; at most 64 bytes"`
	// Status and ComparePrevious are native filters, not projections.
	Status          string `json:"status,omitempty" jsonschema:"Count only requests answered with this HTTP status code (404) or class (4xx, 5xx). Totals and routes then cover only those requests and optional measurements are left out."`
	ComparePrevious bool   `json:"compare_previous,omitempty" jsonschema:"Also read the window of the same length just before this one, for the summary and each route."`
	// Country and ConsumerID keep one value's requests; its totals have no routes.
	Country    string `json:"country,omitempty" jsonschema:"Totals of only this two-letter country code (US), or __unknown__ for requests without one. Returns no routes; cannot be combined with consumer_id or status."`
	ConsumerID string `json:"consumer_id,omitempty" jsonschema:"Totals of only this API consumer UUID, or __anonymous__ for requests without one. Returns no routes; cannot be combined with country or status."`
	Limit      int    `json:"limit,omitempty" jsonschema:"Maximum projected route rows from 1 to 50; default 20. Output bound only, not native pagination or a query limit."`
}

// analyticsStatusFilter accepts one HTTP status code or class and returns it
// as the native response echoes it (4XX becomes 4xx).
func analyticsStatusFilter(raw string) (string, error) {
	if raw == "" {
		return "", nil
	}
	status := strings.ToLower(raw)
	digit := func(b byte) bool { return b >= '0' && b <= '9' }
	if len(status) != 3 || status[0] < '1' || status[0] > '5' || status[1:] != "xx" && (!digit(status[1]) || !digit(status[2])) {
		return "", invalid("invalid_argument", "status must be an HTTP status code (100-599) or a class (1xx, 2xx, 3xx, 4xx, 5xx)")
	}
	return status, nil
}

func analyticsSelection(args requestAnalyticsArgs) (api.AppRequestAnalyticsOptions, int, error) {
	opts := api.AppRequestAnalyticsOptions{Since: args.Since, Until: args.Until, GroupBy: "route"}
	if err := validateSegment(args.App, "app"); err != nil {
		return opts, 0, err
	}
	status, err := analyticsStatusFilter(args.Status)
	if err != nil {
		return opts, 0, err
	}
	opts.Status = status
	if opts.Country, opts.ConsumerID, err = analyticsValueFilter(requestTimeseriesArgs{Status: args.Status, Country: args.Country, ConsumerID: args.ConsumerID}); err != nil {
		return opts, 0, err
	}
	if opts.Country != "" || opts.ConsumerID != "" {
		// The server groups a filtered answer by the filter itself.
		opts.GroupBy = ""
	}
	if args.ComparePrevious {
		opts.Compare = "previous"
	}
	if !requestFilterText(args.Since, api.MCPAnalyticsTimeMaxBytes) || !requestFilterText(args.Until, api.MCPAnalyticsTimeMaxBytes) {
		return opts, 0, invalid("invalid_argument", "analytics timestamps/lookbacks must be at most 64 bytes without control characters")
	}
	end := time.Now()
	if args.Until != "" {
		until, err := time.Parse(time.RFC3339Nano, args.Until)
		if err != nil || until.After(end) {
			return opts, 0, invalid("invalid_argument", "until must be an RFC3339 timestamp at or before now")
		}
		end, opts.Until = until, until.UTC().Format(time.RFC3339Nano)
	}
	if args.Since != "" {
		if start, err := time.Parse(time.RFC3339Nano, args.Since); err == nil {
			if !start.Before(end) {
				return opts, 0, invalid("invalid_argument", "since must be earlier than the analytics window end")
			}
			opts.Since = start.UTC().Format(time.RFC3339Nano)
		} else if _, err := requestSince(args.Since); err != nil {
			return opts, 0, invalid("invalid_argument", "since must be a positive duration/day lookback or RFC3339 start timestamp")
		}
	}
	limit := args.Limit
	if limit == 0 {
		limit = api.MCPAnalyticsRoutesDefault
	}
	if limit < 1 || limit > api.MCPAnalyticsRoutesMax {
		return opts, 0, invalid("invalid_argument", "limit must be between 1 and 50")
	}
	return opts, limit, nil
}

func (m *management) getRequestAnalytics(ctx context.Context, args requestAnalyticsArgs) (any, error) {
	opts, limit, err := analyticsSelection(args)
	if err != nil {
		return nil, err
	}
	app, err := m.requestApp(ctx, args.App)
	if err != nil {
		return nil, err
	}
	native, err := m.client.GetAppRequestAnalyticsOpts(ctx, args.App, opts)
	if err != nil {
		return nil, err
	}
	if err := validateAnalyticsWindow(args.App, opts, native); err != nil {
		return nil, err
	}
	view, err := m.projectRequestAnalytics(args.App, app.ID, native, limit)
	if err != nil {
		return nil, err
	}
	return m.performanceResult(performanceArgs{App: args.App}, app.ID, view), nil
}

type analyticsWindowMetadata struct {
	Slug, Since, From, Until, AsOf string
	WindowClamped                  bool
}

func validateAnalyticsWindow(slug string, opts api.AppRequestAnalyticsOptions, n api.RequestAnalyticsResponse) error {
	grouping := "route"
	switch {
	case opts.Country != "":
		grouping = "country"
	case opts.ConsumerID != "":
		grouping = "consumer_id"
	}
	if n.GroupBy != grouping {
		return invalid("invalid_response", "native analytics has unexpected grouping")
	}
	if n.Country != opts.Country || n.ConsumerID != opts.ConsumerID {
		return invalid("invalid_response", "native analytics changed the country or consumer filter")
	}
	if n.Status != opts.Status {
		return invalid("invalid_response", "native analytics changed the status filter")
	}
	return validateAnalyticsTimeRange(slug, opts, analyticsWindowMetadata{n.Slug, n.Since, n.From, n.Until, n.AsOf, n.WindowClamped})
}

func validateAnalyticsTimeRange(slug string, opts api.AppRequestAnalyticsOptions, n analyticsWindowMetadata) error {
	errInvalid := invalid("invalid_response", "native analytics has inconsistent app, grouping or window metadata")
	if n.Slug != slug || !requestFilterText(n.Since, api.MCPAnalyticsTimeMaxBytes) || !requestFilterText(n.From, api.MCPAnalyticsTimeMaxBytes) || !requestFilterText(n.Until, api.MCPAnalyticsTimeMaxBytes) || !requestFilterText(n.AsOf, api.MCPAnalyticsTimeMaxBytes) {
		return errInvalid
	}
	from, fe := time.Parse(time.RFC3339Nano, n.From)
	until, ue := time.Parse(time.RFC3339Nano, n.Until)
	asOf, ae := time.Parse(time.RFC3339Nano, n.AsOf)
	effective, se := requestSince(n.Since)
	if fe != nil || ue != nil || ae != nil || se != nil || !from.Before(until) || until.After(asOf) || until.Sub(from) != effective {
		return errInvalid
	}
	// Minute counts are kept about two days: the server widens an end past
	// that horizon to its whole UTC hour, and drops the first partial hour
	// when it starts before the plan's retention.
	horizon := asOf.Add(-api.RequestAnalyticsMinuteReadHorizon)
	requestedUntil := until
	if opts.Until != "" {
		var err error
		if requestedUntil, err = time.Parse(time.RFC3339Nano, opts.Until); err != nil {
			return errInvalid
		}
		if !until.Equal(requestedUntil) {
			// Rounded up to its hour, or one hour long when the whole
			// window lies in the first retained hour.
			hour := requestedUntil.UTC().Truncate(time.Hour).Add(time.Hour)
			if !requestedUntil.Before(horizon) || !until.Equal(hour) && !until.Equal(from.Add(time.Hour)) {
				return errInvalid
			}
		}
	}
	requestedFrom, err := time.Parse(time.RFC3339Nano, opts.Since)
	if err != nil {
		lookback := 24 * time.Hour
		if opts.Since != "" {
			lookback, err = requestSince(opts.Since)
			if err != nil {
				return errInvalid
			}
		}
		requestedFrom = requestedUntil.Add(-lookback)
	}
	if !requestedFrom.Before(requestedUntil) {
		return errInvalid
	}
	switch {
	case n.WindowClamped:
		if !from.After(requestedFrom) {
			return errInvalid
		}
	case !from.Equal(requestedFrom):
		hour := requestedFrom.UTC().Truncate(time.Hour)
		if !requestedFrom.Before(horizon) || !from.Equal(hour) && !from.Equal(hour.Add(time.Hour)) {
			return errInvalid
		}
	}
	return nil
}

const requestAnalyticsGuidance = "Use gregale_get_request_analytics for a bounded route/method overview before choosing request investigations. Report its effective from/until, since, as_of, native window_clamped, status_filter, source_completeness (complete, incomplete with telemetry_gaps, or unknown) and native/projection/text route limits; incomplete means requests are missing from the totals. It accepts duration/day or RFC3339 since and optional historical until; do not pass absolute timestamps to duration-only performance tools. Analytics error_requests includes HTTP status >=400 (4xx and 5xx), unlike 5xx-only debugger regression signals. Counts/latency percentiles are weighted retained request aggregates, not full traffic capture or independent samples. With status, totals and routes count only matching requests, so error rates are not the app's error rate. With country or consumer_id, the summary (and previous) counts only that country or API consumer, scope names the filter and no routes are returned; unlisted_requests is how many requests in the window had no country or consumer listed, so the filtered counts may be up to that many short. With compare_previous, previous holds the window of the same length just before this one and each route's previous its counts there; previous_status unavailable means retention or coverage does not reach it, and a route without previous is unknown, not new. A change between windows is an observation, not a cause. A window reaching past about two days is widened to whole UTC hours. Empty results or absent measurements do not prove health. Optional measurement fields preserve observed zero separately from absence; measurement_coverage not_reported means route-level measurement counts/coverage are unknown. Guest execution is runner wall time; child CPU includes one-shot runtime startup and may exceed wall time; peak RSS is a rounded/bucketed child-process high-water mark, not app/VM memory or allocated capacity. Cold request p95 includes handling and wake boot p95 measures the scheduler boot interval; do not subtract or sum percentiles from different populations. Native retained values may be rounded/bucketed. A route_filter_usable label can be used with supported gregale_list_requests filters only as an independent read with its own returned window. Discovery supports neither a method filter nor historical until, so do not claim to reproduce this analytics route/method cohort or historical range. Never rewrite a modified label or remove method prefixes to manufacture a filter; obtain the original safe selector from the user. Do not infer a deployment, billing amount, healthy baseline or causal explanation, or collect, replay, probe or apply changes. Analytics retrieval grants no additional environment/log/write permissions and fetches no request examples."
