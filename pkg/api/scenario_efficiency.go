package api

import (
	"context"
	"net/url"
	"time"
)

// ScenarioEfficiencyEvidence is the metered aggregate of one closed window in
// an isolated rehearsal deployment.
type ScenarioEfficiencyEvidence struct {
	Status    string                         `json:"status"`
	Requests  int64                          `json:"requests"`
	Successes int64                          `json:"successes"`
	Metrics   *ReleaseEfficiencyMeasurements `json:"metrics,omitempty"`
}

func (c *Client) ScenarioEfficiency(ctx context.Context, run, workload, deployment string, from, until time.Time) (ScenarioEfficiencyEvidence, error) {
	query := url.Values{
		"workload": {workload}, "deployment": {deployment},
		"from": {from.UTC().Format(time.RFC3339)}, "until": {until.UTC().Format(time.RFC3339)},
	}
	var out ScenarioEfficiencyEvidence
	err := c.do(ctx, "GET", "/v1/dev/test-runs/"+url.PathEscape(run)+"/efficiency?"+query.Encode(), nil, &out)
	return out, err
}
