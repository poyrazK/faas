package api

import "time"

// InsightEventCatalog lists event names observed in the current discovery window.
type InsightEventCatalog struct {
	From   time.Time          `json:"from"`
	Until  time.Time          `json:"until"`
	Events []InsightEventName `json:"events"`
}

type InsightEventName struct {
	Name     string    `json:"name"`
	LastSeen time.Time `json:"last_seen"`
}

// RegisterInsightEventNamesRequest is POST .../insights/event-names: the
// event names and property keys events may use before any event that names a
// customer carried them (ADR-20261231200000).
type RegisterInsightEventNamesRequest struct {
	Events     []string `json:"events,omitempty"`
	Properties []string `json:"properties,omitempty"`
}

// InsightEventNamesRegistered echoes the registered names and keys, new and
// already known, sorted.
type InsightEventNamesRegistered struct {
	Events     []string `json:"events"`
	Properties []string `json:"properties"`
}

// Product analytics (ADR 20261117084505): event series, flag breakdowns,
// funnels and retention over track() events, under
// /v1/projects/{slug}/environments/{environment}/insights.

// InsightsNone is the breakdown value of a unit or event without the
// property or flag; InsightsOther collects values past the breakdown bound.
const (
	InsightsNone  = "(none)"
	InsightsOther = "(other)"
)

// InsightEventPoint is one time bucket and breakdown value of an event
// series. Units counts distinct customers or subjects; for (other) it sums
// the merged values' units, which may count a unit more than once.
type InsightEventPoint struct {
	Start     time.Time `json:"start"`
	Breakdown string    `json:"breakdown,omitempty"`
	Events    int64     `json:"events"`
	Units     int64     `json:"units"`
	Value     int64     `json:"value"`
}

// InsightEventSeries is GET .../insights/events.
type InsightEventSeries struct {
	Event          string                       `json:"event"`
	Unit           string                       `json:"unit"`
	Interval       string                       `json:"interval"`
	By             string                       `json:"by,omitempty"`
	From           time.Time                    `json:"from"`
	Until          time.Time                    `json:"until"`
	Points         []InsightEventPoint          `json:"points"`
	PropertyKeys   []string                     `json:"property_keys,omitempty"`
	PropertySeries []InsightEventPropertySeries `json:"property_series,omitempty"`
	Cohort         *InsightTrendCohort          `json:"cohort,omitempty"`
}

// InsightStepRequest is one funnel step: an event name and property values
// its events must carry.
type InsightStepRequest struct {
	Event string            `json:"event"`
	Where map[string]string `json:"where,omitempty"`
}

// InsightFunnelRequest is POST .../insights/funnel. Window is the time from a
// unit's first step to its last (Go duration, 1h to 720h; default 168h).
// Unit is customer (default) or subject; By is flag:KEY or property:KEY.
type InsightFunnelRequest struct {
	Steps            []InsightStepRequest `json:"steps"`
	From             *time.Time           `json:"from,omitempty"`
	Until            *time.Time           `json:"until,omitempty"`
	Window           string               `json:"window,omitempty"`
	Unit             string               `json:"unit,omitempty"`
	By               string               `json:"by,omitempty"`
	Cohort           string               `json:"cohort,omitempty"`
	ComparisonCohort string               `json:"comparison_cohort,omitempty"`
}

// InsightFunnelStep is one step's units and conversion.
type InsightFunnelStep struct {
	Event               string                   `json:"event"`
	Units               int64                    `json:"units"`
	ConversionFromFirst float64                  `json:"conversion_from_first"`
	ConversionFromPrev  float64                  `json:"conversion_from_previous"`
	Timing              *InsightFunnelStepTiming `json:"timing,omitempty"`
}

// InsightFunnelStepTiming measures the matched transition from the preceding
// step among the units that completed both steps.
type InsightFunnelStepTiming struct {
	Samples int64   `json:"samples"`
	P50MS   float64 `json:"p50_ms"`
	P90MS   float64 `json:"p90_ms"`
}

// InsightFunnelBreakdown is a funnel for one breakdown value.
type InsightFunnelBreakdown struct {
	Value string              `json:"value"`
	Steps []InsightFunnelStep `json:"steps"`
}

// InsightFunnelCohortComparison holds the second cohort's steps under the same funnel settings.
type InsightFunnelCohortComparison struct {
	Cohort    InsightTrendCohort  `json:"cohort"`
	Steps     []InsightFunnelStep `json:"steps"`
	Truncated bool                `json:"truncated"`
}

// InsightFunnel is a funnel's result. Truncated says the query read
// AnalyticsQueryMaxUnits units and left the rest out.
type InsightFunnel struct {
	Unit       string                         `json:"unit"`
	Window     string                         `json:"window"`
	By         string                         `json:"by,omitempty"`
	From       time.Time                      `json:"from"`
	Until      time.Time                      `json:"until"`
	Steps      []InsightFunnelStep            `json:"steps"`
	Breakdowns []InsightFunnelBreakdown       `json:"breakdowns,omitempty"`
	Truncated  bool                           `json:"truncated"`
	Cohort     *InsightTrendCohort            `json:"cohort,omitempty"`
	Comparison *InsightFunnelCohortComparison `json:"comparison,omitempty"`
}

// InsightFunnelPeriodRequest compares consecutive entry windows with full conversion time.
type InsightFunnelPeriodRequest struct {
	Funnel          InsightFunnelRequest `json:"funnel"`
	RangeDays       int                  `json:"range_days"`
	SegmentProperty string               `json:"segment_property,omitempty"`
}

type InsightFunnelPeriodComparison struct {
	Current            InsightFunnel                `json:"current"`
	Previous           InsightFunnel                `json:"previous"`
	RangeDays          int                          `json:"range_days"`
	RequestedRangeDays int                          `json:"requested_range_days"`
	Segments           *InsightFunnelPeriodSegments `json:"segments,omitempty"`
}

// InsightFunnelReleaseComparison compares fully observed entry periods around a saved activation.
type InsightFunnelReleaseComparison struct {
	Activation         ProjectReleaseActivation      `json:"activation"`
	Comparison         InsightFunnelPeriodComparison `json:"comparison"`
	ObservationUntil   time.Time                     `json:"observation_until"`
	OverlappingRelease *ProjectReleaseActivation     `json:"overlapping_release,omitempty"`
}

// InsightFunnelSegmentFilter selects a bucket by the property of the matched entry event.
type InsightFunnelSegmentFilter struct {
	Property      string   `json:"property"`
	Kind          string   `json:"kind"`
	Value         *string  `json:"value,omitempty"`
	ExcludeValues []string `json:"exclude_values,omitempty"`
}

type InsightFunnelPeriodSegmentCounts struct {
	Entrants  int64 `json:"entrants"`
	Converted int64 `json:"converted"`
}

// InsightFunnelSegmentImpact expresses the change in overall conversion as fractions.
type InsightFunnelSegmentImpact struct {
	Contribution   float64 `json:"contribution"`
	ConversionRate float64 `json:"conversion_rate_effect"`
	EntrantMix     float64 `json:"entrant_mix_effect"`
}

type InsightFunnelPeriodSegment struct {
	Filter   InsightFunnelSegmentFilter       `json:"filter"`
	Current  InsightFunnelPeriodSegmentCounts `json:"current"`
	Previous InsightFunnelPeriodSegmentCounts `json:"previous"`
	Impact   *InsightFunnelSegmentImpact      `json:"impact,omitempty"`
}

type InsightFunnelPeriodSegments struct {
	Property string                       `json:"property"`
	Rows     []InsightFunnelPeriodSegment `json:"rows"`
	Impact   *InsightFunnelSegmentImpact  `json:"impact,omitempty"`
}

// InsightRetentionRequest is POST .../insights/retention: units whose first
// start event falls in a period's cohort, and whether they sent the return
// event in each following period. Period is day (default) or week.
type InsightRetentionRequest struct {
	Start            InsightStepRequest `json:"start"`
	Return           InsightStepRequest `json:"return"`
	From             *time.Time         `json:"from,omitempty"`
	Until            *time.Time         `json:"until,omitempty"`
	Period           string             `json:"period,omitempty"`
	Periods          int                `json:"periods,omitempty"`
	Unit             string             `json:"unit,omitempty"`
	By               string             `json:"by,omitempty"`
	CohortID         string             `json:"cohort_id,omitempty"`
	Cohort           string             `json:"cohort,omitempty"`
	ComparisonCohort string             `json:"comparison_cohort,omitempty"`
}

// InsightRetentionRow is a cohort or a breakdown value. Returned[k-1] and
// Rates[k-1] are period k; Eligible[k-1] counts the units whose period k has
// ended, the denominator of Rates. A period that has not ended for any unit
// is left out.
type InsightRetentionRow struct {
	Start    *time.Time `json:"start,omitempty"`
	Value    string     `json:"value,omitempty"`
	Units    int64      `json:"units"`
	Eligible []int64    `json:"eligible"`
	Returned []int64    `json:"returned"`
	Rates    []float64  `json:"rates"`
}

// InsightRetention is a retention query's result.
type InsightRetention struct {
	Unit       string                      `json:"unit"`
	Period     string                      `json:"period"`
	Periods    int                         `json:"periods"`
	By         string                      `json:"by,omitempty"`
	From       time.Time                   `json:"from"`
	Until      time.Time                   `json:"until"`
	Overall    InsightRetentionRow         `json:"overall"`
	Cohorts    []InsightRetentionRow       `json:"cohorts"`
	Breakdowns []InsightRetentionRow       `json:"breakdowns,omitempty"`
	Truncated  bool                        `json:"truncated"`
	AsOf       *time.Time                  `json:"as_of,omitempty"`
	Cohort     *InsightTrendCohort         `json:"cohort,omitempty"`
	Comparison *InsightRetentionComparison `json:"comparison,omitempty"`
}

// InsightCohortRequest creates a cohort (ADR 20261119102741 §3). Kind is
// did (Event sent at least MinCount times, default 1), did_not (customers
// active in the last 30 days that did not send Event) or funnel (Steps
// completed within Window); all look back WithinDays.
type InsightCohortRequest struct {
	Key        string               `json:"key"`
	Kind       string               `json:"kind"`
	Event      string               `json:"event,omitempty"`
	Where      map[string]string    `json:"where,omitempty"`
	WithinDays int                  `json:"within_days"`
	MinCount   int                  `json:"min_count,omitempty"`
	Steps      []InsightStepRequest `json:"steps,omitempty"`
	Window     string               `json:"window,omitempty"`
	// Events publishes gregale.analytics cohort.entered / cohort.left when
	// a refresh changes the members (ADR-20261218100941).
	Events bool `json:"events,omitempty"`
}

// InsightCohortUpdate is PATCH …/cohorts/{key}.
type InsightCohortUpdate struct {
	// Events turns membership events on or off.
	Events *bool `json:"events"`
}

// InsightCohort is a cohort and its last refresh. Rules target it with the
// gregale.cohort attribute.
type InsightCohort struct {
	InsightCohortRequest
	Members            int        `json:"members"`
	Truncated          bool       `json:"truncated"`
	MaxMembers         int        `json:"max_members"`
	RefreshedAt        *time.Time `json:"refreshed_at,omitempty"`
	RefreshRequestedAt time.Time  `json:"refresh_requested_at"`
	RefreshError       string     `json:"refresh_error,omitempty"`
	CreatedBy          string     `json:"created_by"`
	CreatedAt          time.Time  `json:"created_at"`
}

// InsightCohortList is an environment's cohorts.
type InsightCohortList struct {
	Cohorts []InsightCohort `json:"cohorts"`
}

// InsightRequestVariant is request telemetry for one value of a flag.
type InsightRequestVariant struct {
	Value           string  `json:"value"`
	Requests        int64   `json:"requests"`
	ServerErrors    int64   `json:"server_errors"`
	ServerErrorRate float64 `json:"server_error_rate"`
	P95MS           int64   `json:"p95_ms"`
}

// InsightRequests is GET .../insights/requests: requests by flag value, from
// request telemetry and its retention.
type InsightRequests struct {
	Flag     string                  `json:"flag"`
	From     time.Time               `json:"from"`
	Until    time.Time               `json:"until"`
	Variants []InsightRequestVariant `json:"variants"`
}

// Saved insights (ADR-20261122190000), under
// /v1/projects/{slug}/environments/{environment}/insights/saved.

// Saved insight kinds.
const (
	SavedInsightKindEvents    = "events"
	SavedInsightKindFunnel    = "funnel"
	SavedInsightKindRetention = "retention"
)

// Saved insight digest schedules.
const (
	SavedInsightDigestDaily  = "daily"
	SavedInsightDigestWeekly = "weekly"
)

// InsightEventsQuery is a saved events insight: the query parameters of
// GET .../insights/events and the measure its value totals (events, the
// default, or value).
type InsightEventsQuery struct {
	Event    string                `json:"event"`
	Where    map[string]string     `json:"where,omitempty"`
	Interval string                `json:"interval,omitempty"`
	Unit     string                `json:"unit,omitempty"`
	By       string                `json:"by,omitempty"`
	Measure  string                `json:"measure,omitempty"`
	Trend    *InsightTrendSettings `json:"trend,omitempty"`
}

// SavedInsightAlertPreviousPeriodDrop compares overall funnel conversion across
// adjacent entry periods. Its threshold is a drop expressed as a fraction.
const SavedInsightAlertPreviousPeriodDrop = "previous_period_drop"

// SavedInsightAlert compares an insight's value or its previous-period drop
// to Threshold. MinEntrants applies to both funnel periods in drop mode.
type SavedInsightAlert struct {
	Comparison      string  `json:"comparison"`
	Threshold       float64 `json:"threshold"`
	MinEntrants     int     `json:"min_entrants,omitempty"`
	SegmentProperty string  `json:"segment_property,omitempty"`
}

// SavedInsightChannel is a delivery option in the saved insight's account namespace.
type SavedInsightChannel struct {
	ID   string `json:"id"`
	Name string `json:"name"`
	Kind string `json:"kind"`
}

// SavedInsightRequest creates or replaces a saved insight. Exactly the
// query of its kind is set, without from or until: a saved insight covers
// the last RangeDays days whenever it runs.
type SavedInsightRequest struct {
	Key        string                   `json:"key"`
	Name       string                   `json:"name,omitempty"`
	Kind       string                   `json:"kind"`
	Events     *InsightEventsQuery      `json:"events,omitempty"`
	Funnel     *InsightFunnelRequest    `json:"funnel,omitempty"`
	Retention  *InsightRetentionRequest `json:"retention,omitempty"`
	RangeDays  int                      `json:"range_days,omitempty"`
	Digest     string                   `json:"digest,omitempty"`
	Alert      *SavedInsightAlert       `json:"alert,omitempty"`
	ChannelIDs []string                 `json:"channel_ids,omitempty"`
}

// SavedInsight is a saved insight and its last scheduled run. Value is the
// number the alert compares: an events insight's total or ratio, a funnel's
// overall conversion or its drop from the previous period, or first-period retention.
type SavedInsight struct {
	SavedInsightRequest
	AlertState   string     `json:"alert_state"`
	LastValue    *float64   `json:"last_value,omitempty"`
	LastRunAt    *time.Time `json:"last_run_at,omitempty"`
	LastError    string     `json:"last_error,omitempty"`
	NextDigestAt *time.Time `json:"next_digest_at,omitempty"`
	CreatedBy    string     `json:"created_by"`
	CreatedAt    time.Time  `json:"created_at"`
	UpdatedAt    time.Time  `json:"updated_at"`
}

// SavedInsightList is GET .../insights/saved.
type SavedInsightList struct {
	Insights []SavedInsight `json:"insights"`
}

// SavedInsightResult is one run of a saved insight: its value and the
// result of its kind. Value is absent when there is no data to compute it
// from, such as a zero denominator, no funnel entrants, or no ended retention period.
type SavedInsightResult struct {
	Key              string                        `json:"key"`
	Kind             string                        `json:"kind"`
	Value            *float64                      `json:"value,omitempty"`
	From             time.Time                     `json:"from"`
	Until            time.Time                     `json:"until"`
	Events           *InsightEventSeries           `json:"events,omitempty"`
	ComparisonEvents *InsightEventSeries           `json:"comparison_events,omitempty"`
	PeriodComparison *InsightTrendPeriodComparison `json:"period_comparison,omitempty"`
	Funnel           *InsightFunnel                `json:"funnel,omitempty"`
	Retention        *InsightRetention             `json:"retention,omitempty"`
}
