package insights

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"time"

	"github.com/google/uuid"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/flags"
	"github.com/onebox-faas/faas/pkg/state"
)

// Saved insights (ADR-20261122190000): a named events, funnel or retention
// query over the last RangeDays days, run on demand and by meterd for
// digests and threshold alerts.

// Default ranges of a saved insight, the same as the ad hoc queries'.
const (
	savedDefaultDays          = 7
	savedTrendDefaultDays     = 28
	savedRetentionDefaultDays = 28
)

var savedComparisons = []string{"gt", "gte", "lt", "lte"}

// NormalizeSaved fills a saved insight's defaults and validates it against
// the plan's analytics retention. It returns the stored query.
func NormalizeSaved(req *api.SavedInsightRequest, retentionDays int) (json.RawMessage, error) {
	if !flags.ValidKey(req.Key) {
		return nil, invalid("key %q is not a key (^[a-z][a-z0-9_-]{0,63}$)", req.Key)
	}
	if req.Name == "" {
		req.Name = req.Key
	}
	if len(req.Name) > api.SavedInsightNameMaxBytes {
		return nil, invalid("name is at most %d bytes", api.SavedInsightNameMaxBytes)
	}
	query, defaultDays, err := savedQuery(req)
	if err != nil {
		return nil, err
	}
	if req.RangeDays == 0 {
		req.RangeDays = min(defaultDays, retentionDays)
	}
	maxDays := min(api.AnalyticsQueryMaxDays, retentionDays)
	if req.Kind == api.SavedInsightKindEvents && req.Events.Trend != nil && retentionDays > 0 {
		// A trend keeps the selected lookback. Its live range is clipped to
		// the plan's retention on every run.
		maxDays = api.AnalyticsQueryMaxDays
	}
	if req.RangeDays < 1 || req.RangeDays > maxDays {
		return nil, invalid("range_days is 1 to %d on this plan", maxDays)
	}
	if req.Kind == api.SavedInsightKindEvents && req.Events.Trend != nil && req.Events.Trend.ComparePreviousPeriod && req.Events.Interval == "week" && req.RangeDays < 7 {
		return nil, invalid("the lookback must cover at least one complete UTC week")
	}
	if req.Kind == api.SavedInsightKindEvents && req.Events.Interval == "hour" && req.RangeDays > 7 {
		return nil, invalid("an hourly series covers at most 7 days")
	}
	switch req.Digest {
	case "", api.SavedInsightDigestDaily, api.SavedInsightDigestWeekly:
	default:
		return nil, invalid("digest is daily or weekly")
	}
	if err := validSavedAlert(req, retentionDays); err != nil {
		return nil, err
	}
	if len(req.ChannelIDs) > api.SavedInsightMaxChannels {
		return nil, invalid("a saved insight sends to at most %d channels", api.SavedInsightMaxChannels)
	}
	for _, id := range req.ChannelIDs {
		if _, err := uuid.Parse(id); err != nil {
			return nil, invalid("channel %q is not a channel id", id)
		}
	}
	notifies := req.Digest != "" || req.Alert != nil
	switch {
	case notifies && len(req.ChannelIDs) == 0:
		return nil, invalid("a digest or alert needs at least one channel_ids entry")
	case !notifies && len(req.ChannelIDs) > 0:
		return nil, invalid("channel_ids needs a digest or an alert")
	}
	return query, nil
}

func validSavedAlert(req *api.SavedInsightRequest, retentionDays int) error {
	alert := req.Alert
	if alert == nil {
		return nil
	}
	if alert.Comparison == api.SavedInsightAlertRetentionPeriodDrop {
		if req.Kind != api.SavedInsightKindRetention || req.Retention.ComparisonCohort != "" {
			return invalid("a retention drop alert needs a retention report with at most one saved cohort filter")
		}
		if !(alert.Threshold > 0 && alert.Threshold <= 1) {
			return invalid("a retention drop threshold must be greater than 0 and at most 1")
		}
		if alert.MinEntrants < 1 || alert.MinEntrants > api.AnalyticsQueryMaxUnits {
			return invalid("min_entrants is 1 to %d eligible units per retention cohort", api.AnalyticsQueryMaxUnits)
		}
		if alert.SegmentProperty != "" && !ValidPropertyKey(alert.SegmentProperty) {
			return invalid("segment_property must be a valid event property key")
		}
		_, checkpoint, days := retentionAlertCheckpoint(*req.Retention)
		if (checkpoint+2)*days > min(retentionDays, api.AnalyticsHotDays) {
			return invalid("retained history must cover both completed retention cohorts at the selected checkpoint")
		}
		return nil
	}
	if alert.Comparison != api.SavedInsightAlertPreviousPeriodDrop {
		if !slices.Contains(savedComparisons, alert.Comparison) {
			return invalid("alert comparison is gt, gte, lt, lte, previous_period_drop or retention_period_drop")
		}
		if alert.MinEntrants != 0 {
			return invalid("min_entrants applies to a previous-period drop alert")
		}
		if alert.SegmentProperty != "" {
			return invalid("segment_property applies to a previous-period drop alert")
		}
		return nil
	}
	if req.Kind != api.SavedInsightKindFunnel || req.Funnel.ComparisonCohort != "" {
		return invalid("a previous-period drop alert needs a funnel with at most one cohort")
	}
	if !(alert.Threshold > 0 && alert.Threshold <= 1) {
		return invalid("a previous-period drop threshold must be greater than 0 and at most 1")
	}
	if alert.MinEntrants < 1 || alert.MinEntrants > api.AnalyticsQueryMaxUnits {
		return invalid("min_entrants is 1 to %d per period", api.AnalyticsQueryMaxUnits)
	}
	if alert.SegmentProperty != "" && !ValidPropertyKey(alert.SegmentProperty) {
		return invalid("segment_property must be a valid event property key")
	}
	window, err := funnelWindow(req.Funnel.Window)
	if err != nil {
		return err
	}
	history := time.Duration(min(retentionDays, api.AnalyticsHotDays)) * 24 * time.Hour
	if time.Duration(2*req.RangeDays)*24*time.Hour+window > history {
		return invalid("retained history must cover both full entry periods and the full conversion window")
	}
	return nil
}

// savedQuery validates the query of req's kind and returns it encoded with
// its default range.
func savedQuery(req *api.SavedInsightRequest) (json.RawMessage, int, error) {
	set := 0
	for _, ok := range []bool{req.Events != nil, req.Funnel != nil, req.Retention != nil} {
		if ok {
			set++
		}
	}
	if set != 1 {
		return nil, 0, invalid("set exactly one of events, funnel and retention")
	}
	var (
		v           any
		defaultDays = savedDefaultDays
		err         error
	)
	switch req.Kind {
	case api.SavedInsightKindEvents:
		if req.Events == nil {
			return nil, 0, invalid("an events insight sets events")
		}
		v, err = req.Events, validEvents(req.Events)
		if req.Events.Trend != nil {
			defaultDays = savedTrendDefaultDays
		}
	case api.SavedInsightKindFunnel:
		if req.Funnel == nil {
			return nil, 0, invalid("a funnel insight sets funnel")
		}
		v, err = req.Funnel, validFunnel(req.Funnel)
	case api.SavedInsightKindRetention:
		if req.Retention == nil {
			return nil, 0, invalid("a retention insight sets retention")
		}
		v, err, defaultDays = req.Retention, validRetention(req.Retention), savedRetentionDefaultDays
	default:
		return nil, 0, invalid("kind is events, funnel or retention")
	}
	if err != nil {
		return nil, 0, err
	}
	raw, err := json.Marshal(v)
	if err != nil {
		return nil, 0, fmt.Errorf("saved insight query: %w", err)
	}
	return raw, defaultDays, nil
}

func validEvents(q *api.InsightEventsQuery) error {
	unit, err := Unit(q.Unit)
	if err != nil {
		return err
	}
	if err := validUnitStep(api.InsightStepRequest{Event: q.Event, Where: q.Where}, unit); err != nil {
		return err
	}
	if q.Trend != nil {
		if q.Interval != "" && q.Interval != "day" && q.Interval != "week" {
			return invalid("a trend interval is day or week")
		}
		if q.By != "" || q.Unit != "" && q.Unit != state.AnalyticsUnitCustomer || q.Measure != "" && q.Measure != "events" {
			return invalid("a trend uses account events and an optional property breakdown")
		}
		if q.Trend.ComparePreviousPeriod && (q.Trend.ComparisonCohort != "" || q.Trend.Property != "" || len(q.Trend.Values) > 0) {
			return invalid("a previous-period trend uses one overall population")
		}
		if q.Trend.ComparisonEvent != "" {
			if err := validTrendEventPair(q.Event, q.Trend.ComparisonEvent); err != nil {
				return err
			}
			if q.Trend.Metric != "events" && q.Trend.Metric != "units" && q.Trend.Metric != "event_ratio" {
				return invalid("a two-event trend uses event counts, unique accounts or event ratio")
			}
			if q.Trend.ComparisonCohort != "" || q.Trend.Property != "" || len(q.Trend.Values) > 0 {
				return invalid("a two-event trend uses one overall population")
			}
		} else if q.Trend.ComparisonCohort != "" {
			if err := validLiveCohortPair(q.Trend.Cohort, q.Trend.ComparisonCohort); err != nil {
				return err
			}
			if q.Trend.Metric != "units" && q.Trend.Metric != "cohort_percent" {
				return invalid("a cohort comparison uses unique accounts or percentage of cohort")
			}
			if q.Trend.Property != "" || len(q.Trend.Values) > 0 {
				return invalid("a cohort comparison uses the overall event series")
			}
		} else if q.Trend.Metric != "events" && q.Trend.Metric != "units" {
			return invalid("a trend metric is events or units")
		}
		if q.Trend.Cohort != "" && !flags.ValidKey(q.Trend.Cohort) {
			return invalid("choose a valid cohort key")
		}
		return validSeriesProperty(q.Trend.Property, q.Trend.Values, q.By)
	}
	if _, err := ParseUnitBreakdown(q.By, unit); err != nil {
		return err
	}
	switch q.Interval {
	case "", "day", "hour":
	default:
		return invalid("interval is day or hour")
	}
	switch q.Measure {
	case "", "events", "value":
	default:
		return invalid("measure is events or value")
	}
	return nil
}

func validFunnel(q *api.InsightFunnelRequest) error {
	if q.From != nil || q.Until != nil {
		return invalid("a saved insight sets range_days, not from or until")
	}
	if n := len(q.Steps); n < api.AnalyticsFunnelMinSteps || n > api.AnalyticsFunnelMaxSteps {
		return invalid("a funnel has %d to %d steps", api.AnalyticsFunnelMinSteps, api.AnalyticsFunnelMaxSteps)
	}
	unit, err := Unit(q.Unit)
	if err != nil {
		return err
	}
	for _, s := range q.Steps {
		if err := validUnitStep(s, unit); err != nil {
			return err
		}
	}
	if _, err := funnelWindow(q.Window); err != nil {
		return err
	}
	if _, err := ParseUnitBreakdown(q.By, unit); err != nil {
		return err
	}
	return validFunnelCohorts(*q)
}

func validRetention(q *api.InsightRetentionRequest) error {
	if q.From != nil || q.Until != nil {
		return invalid("a saved insight sets range_days, not from or until")
	}
	unit, err := Unit(q.Unit)
	if err != nil {
		return err
	}
	for _, s := range []api.InsightStepRequest{q.Start, q.Return} {
		if err := validUnitStep(s, unit); err != nil {
			return err
		}
	}
	if _, err := retentionCohortID(q.CohortID, unit); err != nil {
		return err
	}
	if err := validLiveRetentionCohorts(*q, unit); err != nil {
		return err
	}
	if _, err := ParseUnitBreakdown(q.By, unit); err != nil {
		return err
	}
	switch q.Period {
	case "", "day", "week":
	default:
		return invalid("period is day or week")
	}
	if q.Periods < 0 || q.Periods > api.AnalyticsRetentionMaxPeriods {
		return invalid("periods is 1 to %d", api.AnalyticsRetentionMaxPeriods)
	}
	return nil
}

// SavedRequest decodes a stored saved insight back into its request.
func SavedRequest(s state.SavedInsight) api.SavedInsightRequest {
	req := api.SavedInsightRequest{Key: s.Key, Name: s.Name, Kind: s.Kind, RangeDays: s.RangeDays, Digest: s.Digest,
		ChannelIDs: slices.Clone(s.ChannelIDs)}
	switch s.Kind {
	case api.SavedInsightKindEvents:
		req.Events = &api.InsightEventsQuery{}
		_ = json.Unmarshal(s.Query, req.Events)
	case api.SavedInsightKindFunnel:
		req.Funnel = &api.InsightFunnelRequest{}
		_ = json.Unmarshal(s.Query, req.Funnel)
	case api.SavedInsightKindRetention:
		req.Retention = &api.InsightRetentionRequest{}
		_ = json.Unmarshal(s.Query, req.Retention)
	}
	if s.AlertComparison != "" {
		req.Alert = &api.SavedInsightAlert{
			Comparison: s.AlertComparison, Threshold: s.AlertThreshold, MinEntrants: s.AlertMinEntrants,
		}
		if s.AlertComparison == api.SavedInsightAlertPreviousPeriodDrop || s.AlertComparison == api.SavedInsightAlertRetentionPeriodDrop {
			req.Alert.SegmentProperty = s.AlertSegmentProperty
		}
	}
	return req
}

// RunSaved runs a saved insight over its last RangeDays days, at most the
// plan's analytics retention.
func RunSaved(ctx context.Context, store Store, s state.SavedInsight, retentionDays int, now time.Time) (api.SavedInsightResult, error) {
	// Each query gets its own AnalyticsQueryTimeout; callers allow
	// api.SavedInsightRunTimeout for the run.
	queryCtx, cancel := context.WithTimeout(ctx, api.AnalyticsQueryTimeout)
	defer cancel()
	req := SavedRequest(s)
	rng, err := ResolveRange(nil, nil, now, retentionDays, req.RangeDays)
	if err != nil {
		return api.SavedInsightResult{}, err
	}
	out := api.SavedInsightResult{Key: s.Key, Kind: s.Kind, From: rng.From, Until: rng.Until}
	switch s.Kind {
	case api.SavedInsightKindEvents:
		q := req.Events
		query := SeriesQuery{EnvironmentID: s.EnvironmentID, Event: q.Event, Where: q.Where,
			Interval: q.Interval, Unit: q.Unit, By: q.By, Range: rng}
		if q.Trend != nil {
			query.Align = "calendar"
			query.Property = q.Trend.Property
			query.PropertyValues = q.Trend.Values
			query.Cohort = q.Trend.Cohort
		}
		var series api.InsightEventSeries
		switch {
		case q.Trend != nil && q.Trend.ComparePreviousPeriod:
			periods, err := CompareTrendPeriods(queryCtx, store, s.EnvironmentID, api.InsightTrendPeriodRequest{
				Event: q.Event, ComparisonEvent: q.Trend.ComparisonEvent, Where: q.Where, Interval: q.Interval, Cohort: q.Trend.Cohort, RangeDays: req.RangeDays,
			}, retentionDays, now)
			if err != nil {
				return api.SavedInsightResult{}, err
			}
			out.PeriodComparison = &periods
			series, out.ComparisonEvents = periods.Current.Events, periods.Current.ComparisonEvents
			out.From, out.Until = series.From, series.Until
		case q.Trend != nil && q.Trend.ComparisonEvent != "":
			paired, err := CompareTrendEvents(queryCtx, store, s.EnvironmentID, api.InsightTrendEventPairRequest{
				Event: q.Event, ComparisonEvent: q.Trend.ComparisonEvent, Where: q.Where, Interval: q.Interval, Cohort: q.Trend.Cohort,
			}, rng)
			if err != nil {
				return api.SavedInsightResult{}, err
			}
			series, out.ComparisonEvents = paired.Primary, &paired.Comparison
		case q.Trend != nil && q.Trend.ComparisonCohort != "":
			paired, err := CompareEventTrendCohorts(queryCtx, store, s.EnvironmentID, api.InsightTrendComparisonRequest{
				Event: q.Event, Where: q.Where, Interval: q.Interval, Cohort: q.Trend.Cohort, ComparisonCohort: q.Trend.ComparisonCohort,
			}, rng)
			if err != nil {
				return api.SavedInsightResult{}, err
			}
			series, out.ComparisonEvents = paired.Primary, &paired.Comparison
		default:
			series, err = Series(queryCtx, store, query)
			if err != nil {
				return api.SavedInsightResult{}, err
			}
		}
		// With no selected values the series shows the most frequent ones.
		if q.Trend != nil && len(q.Trend.Values) > 0 {
			series.PropertySeries = slices.DeleteFunc(series.PropertySeries, func(s api.InsightEventPropertySeries) bool {
				return !slices.Contains(q.Trend.Values, s.Value)
			})
		}
		out.Events = &series
		if q.Trend != nil && (q.Trend.Metric == "units" || q.Trend.Metric == "cohort_percent") {
			// Unique accounts across the whole range: per-bucket counts
			// cannot be added up.
			countCtx, cancelCount := context.WithTimeout(ctx, api.AnalyticsQueryTimeout)
			accounts, err := savedTrendAccounts(countCtx, store, s.EnvironmentID, q, series.Cohort, out.From, out.Until)
			cancelCount()
			if err != nil {
				return api.SavedInsightResult{}, err
			}
			v := float64(accounts)
			if q.Trend.Metric == "cohort_percent" {
				// series.Cohort is the membership the count was checked against.
				if series.Cohort == nil || series.Cohort.Members == 0 {
					break
				}
				v /= float64(series.Cohort.Members)
			}
			out.Value = &v
			break
		}
		total := 0.0
		for _, p := range series.Points {
			if q.Measure == "value" {
				total += float64(p.Value)
			} else {
				total += float64(p.Events)
			}
		}
		if q.Trend != nil && q.Trend.Metric == "event_ratio" && out.ComparisonEvents != nil {
			var denominator float64
			for _, p := range out.ComparisonEvents.Points {
				denominator += float64(p.Events)
			}
			if denominator > 0 {
				ratio := total / denominator
				out.Value = &ratio
			}
		} else {
			out.Value = &total
		}
	case api.SavedInsightKindFunnel:
		f, err := Funnel(queryCtx, store, FunnelQuery{EnvironmentID: s.EnvironmentID, Request: *req.Funnel, Range: rng})
		if err != nil {
			return api.SavedInsightResult{}, err
		}
		out.Funnel = &f
		// Without entrants there is no conversion rate.
		if n := len(f.Steps); n > 0 && f.Steps[0].Units > 0 {
			v := f.Steps[n-1].ConversionFromFirst
			out.Value = &v
		}
	case api.SavedInsightKindRetention:
		r, err := Retention(queryCtx, store, RetentionQuery{EnvironmentID: s.EnvironmentID, Request: *req.Retention, Range: rng, Now: now})
		if err != nil {
			return api.SavedInsightResult{}, err
		}
		out.Retention = &r
		// Rates[k-1] is period k's rate; with nobody eligible for period 1
		// (no period has ended) there is no rate yet.
		if o := r.Overall; len(o.Rates) > 0 && len(o.Eligible) > 0 && o.Eligible[0] > 0 {
			v := o.Rates[0]
			out.Value = &v
		}
	default:
		return api.SavedInsightResult{}, invalid("kind is events, funnel or retention")
	}
	return out, nil
}

// Schedule returns when a saved insight's next digest goes out and when
// meterd next looks at it; both are nil when it sends nothing.
func Schedule(digest string, alert bool, now time.Time) (nextDigest, nextCheck *time.Time) {
	now = now.UTC()
	if digest != "" {
		day := time.Date(now.Year(), now.Month(), now.Day(), api.SavedInsightDigestHourUTC, 0, 0, 0, time.UTC)
		for !day.After(now) || (digest == api.SavedInsightDigestWeekly && day.Weekday() != time.Monday) {
			day = day.AddDate(0, 0, 1)
		}
		nextDigest = &day
	}
	if alert {
		t := now.UTC().Add(api.SavedInsightAlertInterval)
		nextCheck = &t
	}
	if nextDigest != nil && (nextCheck == nil || nextDigest.Before(*nextCheck)) {
		t := *nextDigest
		nextCheck = &t
	}
	return nextDigest, nextCheck
}

// Compare reports whether value breaches the alert.
func Compare(value float64, comparison string, threshold float64) bool {
	switch comparison {
	case "gt":
		return value > threshold
	case "gte":
		return value >= threshold
	case "lt":
		return value < threshold
	case "lte":
		return value <= threshold
	}
	return false
}

// savedTrendAccounts counts the distinct accounts that sent a saved trend's
// event, in its cohort when it has one and with one of its selected property
// values when it has some, between from and until. seen is the
// cohort membership the trend's series used: the count uses the same refresh
// or fails with ErrTrendCohortChanged, so a share of the cohort never mixes two
// memberships.
func savedTrendAccounts(ctx context.Context, store Store, environmentID string, q *api.InsightEventsQuery, seen *api.InsightTrendCohort, from, until time.Time) (int64, error) {
	cohort, err := liveAnalyticsCohort(ctx, store, environmentID, q.Trend.Cohort)
	if err != nil {
		return 0, err
	}
	if cohort != nil && (seen == nil || cohort.RefreshedAt == nil || !cohort.RefreshedAt.Equal(seen.RefreshedAt)) {
		return 0, ErrTrendCohortChanged
	}
	match := state.AnalyticsMatch{EnvironmentID: environmentID, Name: q.Event, From: from, Until: until, Properties: q.Where}
	if cohort != nil {
		match.LiveCohortID = cohort.ID
	}
	accounts, ok := store.(state.AnalyticsEventAccountsStore)
	if !ok {
		return 0, errors.New("analytics event accounts unavailable")
	}
	// Selected values limit the count to the accounts the selected lines show.
	var key string
	if len(q.Trend.Values) > 0 {
		key = q.Trend.Property
	}
	n, err := accounts.AnalyticsEventAccountCount(ctx, match, key, q.Trend.Values)
	if err != nil {
		return 0, err
	}
	return n, checkLiveAnalyticsCohort(ctx, store, cohort)
}
