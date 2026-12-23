package api

import "time"

// InsightEventPropertySeries counts one literal property value per time bucket.
type InsightEventPropertySeries struct {
	Value  string              `json:"value"`
	Points []InsightEventPoint `json:"points"`
}

// InsightTrendSettings holds the chart settings for a saved Trends report.
type InsightTrendSettings struct {
	Metric                string   `json:"metric"`
	Property              string   `json:"property,omitempty"`
	Values                []string `json:"values,omitempty"`
	Cohort                string   `json:"cohort,omitempty"`
	ComparisonCohort      string   `json:"comparison_cohort,omitempty"`
	ComparisonEvent       string   `json:"comparison_event,omitempty"`
	ComparePreviousPeriod bool     `json:"compare_previous_period,omitempty"`
}

// InsightTrendCohort describes the materialized membership used by a series.
type InsightTrendCohort struct {
	Key         string    `json:"key"`
	Members     int       `json:"members"`
	Truncated   bool      `json:"truncated"`
	RefreshedAt time.Time `json:"refreshed_at"`
}

// InsightTrendComparisonRequest compares two live cohorts across one range.
type InsightTrendComparisonRequest struct {
	Event            string            `json:"event"`
	Cohort           string            `json:"cohort"`
	ComparisonCohort string            `json:"comparison_cohort"`
	Interval         string            `json:"interval,omitempty"`
	From             *time.Time        `json:"from,omitempty"`
	Until            *time.Time        `json:"until,omitempty"`
	Where            map[string]string `json:"where,omitempty"`
}

type InsightTrendComparison struct {
	Primary    InsightEventSeries `json:"primary"`
	Comparison InsightEventSeries `json:"comparison"`
}

// InsightTrendEventPairRequest compares two events over one calendar range.
type InsightTrendEventPairRequest struct {
	Event           string            `json:"event"`
	ComparisonEvent string            `json:"comparison_event"`
	Interval        string            `json:"interval,omitempty"`
	Cohort          string            `json:"cohort,omitempty"`
	From            *time.Time        `json:"from,omitempty"`
	Until           *time.Time        `json:"until,omitempty"`
	Where           map[string]string `json:"where,omitempty"`
}

// InsightTrendPeriodRequest compares equal windows of completed UTC buckets.
type InsightTrendPeriodRequest struct {
	Event           string            `json:"event"`
	ComparisonEvent string            `json:"comparison_event,omitempty"`
	Cohort          string            `json:"cohort,omitempty"`
	Interval        string            `json:"interval,omitempty"`
	RangeDays       int               `json:"range_days"`
	Where           map[string]string `json:"where,omitempty"`
}

type InsightTrendPeriodSeries struct {
	Events           InsightEventSeries  `json:"events"`
	ComparisonEvents *InsightEventSeries `json:"comparison_events,omitempty"`
}

type InsightTrendPeriodComparison struct {
	Current          InsightTrendPeriodSeries `json:"current"`
	Previous         InsightTrendPeriodSeries `json:"previous"`
	Buckets          int                      `json:"buckets"`
	RequestedBuckets int                      `json:"requested_buckets"`
}

// InsightTrendReleaseRequest compares the 24 hours on each side of a recorded activation.
type InsightTrendReleaseRequest struct {
	Activation       string            `json:"activation"`
	Event            string            `json:"event"`
	ComparisonEvent  string            `json:"comparison_event,omitempty"`
	Cohort           string            `json:"cohort,omitempty"`
	ComparisonCohort string            `json:"comparison_cohort,omitempty"`
	Where            map[string]string `json:"where,omitempty"`
}

type InsightTrendReleaseComparison struct {
	Activation ProjectReleaseActivation `json:"activation"`
	Before     InsightTrendPeriodSeries `json:"before"`
	After      InsightTrendPeriodSeries `json:"after"`
}
