package api

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/url"
	"time"
)

// SandboxPipelineUsagePolicy limits actual pipeline admissions in a UTC day.
// Omitted dimensions are uncapped. A policy must specify a positive limit.
type SandboxPipelineUsagePolicy struct {
	DailyComputeMBSeconds int64  `json:"daily_compute_mb_seconds,omitempty" yaml:"daily_compute_mb_seconds,omitempty" toml:"daily_compute_mb_seconds,omitempty"`
	DailyRuns             int64  `json:"daily_runs,omitempty" yaml:"daily_runs,omitempty" toml:"daily_runs,omitempty"`
	OnExceeded            string `json:"on_exceeded" yaml:"on_exceeded" toml:"on_exceeded"`
}

func (p *SandboxPipelineUsagePolicy) UnmarshalJSON(data []byte) error {
	type plain SandboxPipelineUsagePolicy
	d := json.NewDecoder(bytes.NewReader(data))
	d.DisallowUnknownFields()
	return d.Decode((*plain)(p))
}

func (p SandboxPipelineUsagePolicy) Validate() error {
	if p.OnExceeded != "reject" && p.OnExceeded != "warn" {
		return fmt.Errorf("usage_policy.on_exceeded must be reject or warn")
	}
	if p.DailyComputeMBSeconds < 0 || p.DailyRuns < 0 || (p.DailyComputeMBSeconds == 0 && p.DailyRuns == 0) {
		return fmt.Errorf("usage_policy requires a positive daily_compute_mb_seconds or daily_runs and no negative limits")
	}
	if p.DailyComputeMBSeconds > SandboxPipelineDailyComputeMaxMBSeconds {
		return fmt.Errorf("usage_policy.daily_compute_mb_seconds exceeds %d", SandboxPipelineDailyComputeMaxMBSeconds)
	}
	return nil
}

type SandboxPipelineDailyUsage struct {
	ResetAt  time.Time                    `json:"reset_at"`
	App      SandboxPipelineDailyBalance  `json:"app"`
	Workflow *SandboxPipelineDailyBalance `json:"workflow,omitempty"`
}

type SandboxPipelineDailyBalance struct {
	Policy                   *SandboxPipelineUsagePolicy `json:"policy,omitempty"`
	Runs                     int64                       `json:"runs"`
	UsedComputeMBMillis      int64                       `json:"used_compute_mb_ms"`
	ReservedComputeMBMillis  int64                       `json:"reserved_compute_mb_ms"`
	RemainingRuns            *int64                      `json:"remaining_runs,omitempty"`
	RemainingComputeMBMillis *int64                      `json:"remaining_compute_mb_ms,omitempty"`
}

// Usage is measured plus outstanding reservations. All values have the
// metric's units. Predictions use the same comparison as real admissions.
type SandboxPipelineUsageViolation struct {
	Scope     string    `json:"scope"`
	Action    string    `json:"action"`
	Metric    string    `json:"metric"`
	Limit     int64     `json:"limit"`
	Usage     int64     `json:"usage"`
	Requested int64     `json:"requested"`
	ResetAt   time.Time `json:"reset_at"`
}

func (d SandboxPipelineDailyUsage) Violations(newRun bool, computeMBMillis int64) []SandboxPipelineUsageViolation {
	var out []SandboxPipelineUsageViolation
	check := func(scope string, b *SandboxPipelineDailyBalance) {
		if b == nil || b.Policy == nil {
			return
		}
		add := func(metric string, limit, used, requested int64) {
			if limit > 0 && requested > 0 && requested > limit-used {
				out = append(out, SandboxPipelineUsageViolation{Scope: scope, Action: b.Policy.OnExceeded, Metric: metric,
					Limit: limit, Usage: used, Requested: requested, ResetAt: d.ResetAt})
			}
		}
		if newRun {
			add("runs", b.Policy.DailyRuns, b.Runs, 1)
		}
		add("compute_mb_ms", b.Policy.DailyComputeMBSeconds*1000, b.UsedComputeMBMillis+b.ReservedComputeMBMillis, computeMBMillis)
	}
	check("app", &d.App)
	check("workflow", d.Workflow)
	return out
}

func (c *Client) sandboxPipelineDaily(ctx context.Context, appID, method string, body any) (SandboxPipelineDailyUsage, error) {
	var out SandboxPipelineDailyUsage
	path := "/v1/sandbox-pipelines/apps/" + url.PathEscape(appID) + "/daily-usage"
	return out, c.do(ctx, method, path, body, &out)
}

func (c *Client) GetSandboxPipelineDailyUsage(ctx context.Context, appID string) (SandboxPipelineDailyUsage, error) {
	return c.sandboxPipelineDaily(ctx, appID, http.MethodGet, nil)
}

func (c *Client) PutSandboxPipelineAppPolicy(ctx context.Context, appID string, p SandboxPipelineUsagePolicy) (SandboxPipelineDailyUsage, error) {
	return c.sandboxPipelineDaily(ctx, appID, http.MethodPut, p)
}

func (c *Client) DeleteSandboxPipelineAppPolicy(ctx context.Context, appID string) (SandboxPipelineDailyUsage, error) {
	return c.sandboxPipelineDaily(ctx, appID, http.MethodDelete, nil)
}
