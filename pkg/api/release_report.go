package api

import (
	"context"
	"net/http"
	"net/url"
	"strconv"
	"time"
)

// ReleaseReport says how often production releases go out, how many had to be
// taken back and how long that took (ADR-20261225200000).
type ReleaseReport struct {
	// App is set when the report covers one app.
	App   string    `json:"app,omitempty"`
	Days  int       `json:"days"`
	From  time.Time `json:"from"`
	Until time.Time `json:"until"`
	// Current covers From to Until, and Previous the same number of days
	// before From.
	Current  ReleaseReportPeriod `json:"current"`
	Previous ReleaseReportPeriod `json:"previous"`
	// Apps lists the apps that released in either period, busiest first.
	Apps []ReleaseReportApp `json:"apps"`
	// Truncated means the account released more than the report reads; the
	// oldest releases are missing.
	Truncated bool `json:"truncated,omitempty"`
}

// ReleaseReportPeriod counts the releases that first took production traffic
// in a period.
type ReleaseReportPeriod struct {
	Releases int `json:"releases"`
	// Failed releases were rolled back, or aborted after they took traffic.
	Failed          int     `json:"failed"`
	ReleasesPerWeek float64 `json:"releases_per_week"`
	// FailurePercent is absent without releases.
	FailurePercent *float64 `json:"failure_percent,omitempty"`
	// RecoverySeconds is the median time from a failed release's first
	// traffic until it was taken back; absent without failed releases.
	RecoverySeconds *int64 `json:"recovery_seconds,omitempty"`
}

// ReleaseReportApp is one app's share of a report.
type ReleaseReportApp struct {
	App      string              `json:"app"`
	Current  ReleaseReportPeriod `json:"current"`
	Previous ReleaseReportPeriod `json:"previous"`
}

// GetReleaseReport reads the report for every app, or for app when set. Zero
// days means ReleaseReportDaysDefault.
func (c *Client) GetReleaseReport(ctx context.Context, app string, days int) (ReleaseReport, error) {
	values := url.Values{}
	if app != "" {
		values.Set("app", app)
	}
	if days != 0 {
		values.Set("days", strconv.Itoa(days))
	}
	path := "/v1/release-report"
	if len(values) != 0 {
		path += "?" + values.Encode()
	}
	var out ReleaseReport
	return out, c.do(ctx, http.MethodGet, path, nil, &out)
}
