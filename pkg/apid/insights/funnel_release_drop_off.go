package insights

import (
	"context"
	"fmt"
	"slices"
	"time"

	"github.com/onebox-faas/faas/pkg/api"
)

type ReleaseFunnelDropOffRequest struct {
	Step         int  `json:"step"`
	SegmentIndex *int `json:"segment_index,omitempty"`
}

type ReleaseFunnelDropOffAccountsRequest struct {
	ReleaseFunnelDropOffRequest
	Period string  `json:"period"`
	Event  *string `json:"event"`
	After  string  `json:"after,omitempty"`
}

type ReleaseFunnelDropOffComparison struct {
	Before     FunnelDropOffResult `json:"before"`
	After      FunnelDropOffResult `json:"after"`
	AnalyzedAt time.Time           `json:"analyzed_at"`
}

type releaseFunnelDropOff struct {
	before, after FunnelQuery
	step          int
	matchSegment  func(string) bool
	exclude       map[string]struct{}
}

func CompareReleaseFunnelDropOff(ctx context.Context, store FunnelDropOffStore, environmentID string, review api.AnalyticsReleaseReview, req ReleaseFunnelDropOffRequest, retentionDays int, now time.Time) (ReleaseFunnelDropOffComparison, error) {
	analysis, err := prepareReleaseFunnelDropOff(environmentID, review, req, retentionDays, now)
	if err != nil {
		return ReleaseFunnelDropOffComparison{}, err
	}
	before, after, buckets, err := analysis.compare(ctx, store)
	if err != nil {
		return ReleaseFunnelDropOffComparison{}, err
	}
	return ReleaseFunnelDropOffComparison{
		Before:     before.result(FunnelDropOffRequest{}, buckets, "", false),
		After:      after.result(FunnelDropOffRequest{}, buckets, "", false),
		AnalyzedAt: now.UTC(),
	}, nil
}

func ReleaseFunnelDropOffAccounts(ctx context.Context, store FunnelDropOffStore, environmentID string, review api.AnalyticsReleaseReview, req ReleaseFunnelDropOffAccountsRequest, retentionDays int, now time.Time) (FunnelAccountsPage, error) {
	analysis, err := prepareReleaseFunnelDropOff(environmentID, review, req.ReleaseFunnelDropOffRequest, retentionDays, now)
	if err != nil {
		return FunnelAccountsPage{}, err
	}
	period := analysis.before
	switch req.Period {
	case "after":
		period = analysis.after
	case "before":
	default:
		return FunnelAccountsPage{}, invalid("period must be before or after")
	}
	if req.Event == nil {
		return FunnelAccountsPage{}, invalid("event must identify a drop-off path")
	}
	paging := FunnelDropOffRequest{Funnel: period.Request, Step: req.Step, AccountsFor: req.Event, After: req.After}
	cursor, err := validateFunnelDropOff(paging)
	if err != nil {
		return FunnelAccountsPage{}, err
	}
	sample, buckets, err := analysis.pathSample(ctx, store, period, *req.Event, req.Period == "after")
	if err != nil {
		return FunnelAccountsPage{}, err
	}
	result := sample.result(paging, buckets, cursor, false)
	return *result.AccountPage, nil
}

// CaptureReleaseRecoveryAccounts freezes the complete after-release path and
// returns the saved query that defines the missed step.
func CaptureReleaseRecoveryAccounts(ctx context.Context, store FunnelDropOffStore, environmentID string, review api.AnalyticsReleaseReview, req ReleaseFunnelDropOffRequest, event *string, maxMembers, retentionDays int, now time.Time) (ReleaseRecoverySource, []string, error) {
	var source ReleaseRecoverySource
	if event == nil || maxMembers <= 0 {
		return source, nil, invalid("choose a drop-off path on a plan that supports saved account cohorts")
	}
	analysis, err := prepareReleaseFunnelDropOff(environmentID, review, req, retentionDays, now)
	if err != nil {
		return source, nil, err
	}
	period := analysis.after
	path := FunnelDropOffRequest{Funnel: period.Request, Step: req.Step, AccountsFor: event}
	if _, err := validateFunnelDropOff(path); err != nil {
		return source, nil, err
	}
	sample, buckets, err := analysis.pathSample(ctx, store, period, *event, true)
	if err != nil {
		return source, nil, err
	}
	if sample.run.report.Truncated {
		return source, nil, invalid("recovery tracking requires a complete after-release drop-off path")
	}
	page := sample.result(path, buckets, "", true)
	if len(page.members) == 0 {
		return source, nil, invalid("no accounts match this drop-off path")
	}
	if len(page.members) > maxMembers {
		return source, nil, invalid("the plan allows at most %d accounts per saved cohort", maxMembers)
	}
	funnel := period.Request
	funnel.From, funnel.Until = &period.Range.From, &period.Range.Until
	return ReleaseRecoverySource{
		InsightDropOffCohortSource: api.InsightDropOffCohortSource{Funnel: funnel, FunnelName: review.ReportName, Step: req.Step, Event: event},
		ReleaseRecovery:            &ReleaseRecoveryLink{ReviewID: review.ID, SegmentIndex: req.SegmentIndex, OtherPath: explicitDropOffPaths(buckets)},
	}, page.members, nil
}

func explicitDropOffPaths(buckets map[string]string) []string {
	var explicit []string
	for event, group := range buckets {
		if group != api.InsightsOther {
			explicit = append(explicit, event)
		}
	}
	slices.Sort(explicit)
	return explicit
}

func (analysis releaseFunnelDropOff) pathSample(ctx context.Context, store FunnelDropOffStore, query FunnelQuery, event string, afterRelease bool) (funnelDropOffSample, map[string]string, error) {
	if event != api.InsightsOther {
		sample, err := analysis.sample(ctx, store, query)
		return sample, nil, err
	}
	// Both periods define the same Other bucket. A partial result on either
	// side also makes this bucket partial.
	before, after, buckets, err := analysis.compare(ctx, store)
	if err != nil {
		return funnelDropOffSample{}, nil, err
	}
	partial := before.run.report.Truncated || after.run.report.Truncated
	sample := before
	if afterRelease {
		sample = after
	}
	sample.run.report.Truncated = partial
	return sample, buckets, nil
}

func prepareReleaseFunnelDropOff(environmentID string, review api.AnalyticsReleaseReview, req ReleaseFunnelDropOffRequest, retentionDays int, now time.Time) (releaseFunnelDropOff, error) {
	var analysis releaseFunnelDropOff
	if review.ReleaseComparison == nil || review.Query == nil || review.Kind != api.AnalyticsReviewFunnelReleaseComparison {
		return analysis, invalid("choose a saved funnel release comparison")
	}
	query := *review.Query
	if _, err := validateFunnelDropOff(FunnelDropOffRequest{Funnel: query, Step: req.Step}); err != nil {
		return analysis, err
	}
	query.By = ""
	evidence := review.ReleaseComparison
	entryProperty, matcher, err := releaseDropOffSegment(evidence.Comparison.Segments, req.SegmentIndex)
	if err != nil {
		return analysis, err
	}
	analysis.matchSegment = matcher
	analysis.step = req.Step
	before, err := releaseDropOffPeriod(environmentID, query, evidence.Comparison.Previous,
		entryProperty, retentionDays, now, evidence.EvaluatedAt)
	if err != nil {
		return analysis, err
	}
	after, err := releaseDropOffPeriod(environmentID, query, evidence.Comparison.Current,
		entryProperty, retentionDays, now, evidence.EvaluatedAt)
	if err != nil {
		return analysis, err
	}
	analysis.before, analysis.after = before, after
	return analysis, nil
}

func releaseDropOffSegment(segments *api.InsightFunnelPeriodSegments, index *int) (string, func(string) bool, error) {
	if index == nil {
		return "", nil, nil
	}
	if segments == nil || *index < 0 || *index >= len(segments.Rows) {
		return "", nil, invalid("select a segment captured in the release review")
	}
	filter := segments.Rows[*index].Filter
	matcher, err := funnelSegmentMatcher(filter)
	return filter.Property, matcher, err
}

func releaseDropOffPeriod(environmentID string, funnel api.InsightFunnelRequest, period api.InsightFunnel, entryProperty string, retentionDays int, now, evaluatedAt time.Time) (FunnelQuery, error) {
	r := Range{From: period.From, Until: period.Until}
	if retentionDays <= 0 || r.From.Before(now.UTC().AddDate(0, 0, -retentionDays)) || r.From.Before(api.AnalyticsHotStart(now)) {
		return FunnelQuery{}, fmt.Errorf("%w: the complete release-review entry periods are no longer available in retained raw events", ErrArchived)
	}
	funnel.Window = period.Window
	window, err := funnelWindow(funnel.Window)
	if err != nil {
		return FunnelQuery{}, err
	}
	until := r.Until.Add(window)
	if !r.From.Before(r.Until) || until.After(now) || until.After(evaluatedAt) {
		return FunnelQuery{}, invalid("the saved release review must have complete conversion windows")
	}
	query := FunnelQuery{
		EnvironmentID: environmentID, Request: funnel, Range: r,
		fullConversionWindow: true, entryProperty: entryProperty,
	}
	if funnel.Cohort != "" {
		if period.Cohort == nil || period.Cohort.RefreshedAt.IsZero() {
			return FunnelQuery{}, ErrTrendCohortChanged
		}
		query.cohortRefreshedAt = &period.Cohort.RefreshedAt
	}
	return query, nil
}

func (analysis releaseFunnelDropOff) sample(ctx context.Context, store FunnelDropOffStore, query FunnelQuery) (funnelDropOffSample, error) {
	run, err := runFunnel(ctx, store, query, true)
	if err != nil {
		return funnelDropOffSample{}, err
	}
	if analysis.matchSegment != nil || len(analysis.exclude) > 0 {
		run.traced = slices.DeleteFunc(run.traced, func(unit *funnelUnit) bool {
			_, excluded := analysis.exclude[unit.ref.CustomerID]
			return excluded || analysis.matchSegment != nil && !analysis.matchSegment(unit.breakdown)
		})
	}
	run.report.Truncated = run.report.Truncated || (run.report.Cohort != nil && run.report.Cohort.Truncated)
	return readFunnelDropOff(ctx, store, query, run, analysis.step, query.Range.Until.Add(run.window))
}

func (analysis releaseFunnelDropOff) compare(ctx context.Context, store FunnelDropOffStore) (funnelDropOffSample, funnelDropOffSample, map[string]string, error) {
	before, err := analysis.sample(ctx, store, analysis.before)
	if err != nil {
		return funnelDropOffSample{}, funnelDropOffSample{}, nil, err
	}
	after, err := analysis.sample(ctx, store, analysis.after)
	if err != nil {
		return funnelDropOffSample{}, funnelDropOffSample{}, nil, err
	}
	weight := map[string]int64{}
	before.weighEvents(weight)
	after.weighEvents(weight)
	return before, after, topValues(weight), nil
}
