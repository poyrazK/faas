package api

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/url"
)

const SandboxPipelineLastSuccessful = "last_successful"

// Percentages are optional. Explicit zero rejects any positive growth.
type SandboxPipelineRegressionGate struct {
	Mode                     string `json:"mode" yaml:"mode" toml:"mode"`
	MaxDurationGrowthPercent *int   `json:"max_duration_growth_percent,omitempty" yaml:"max_duration_growth_percent,omitempty" toml:"max_duration_growth_percent,omitempty"`
	MaxMemoryGrowthPercent   *int   `json:"max_memory_growth_percent,omitempty" yaml:"max_memory_growth_percent,omitempty" toml:"max_memory_growth_percent,omitempty"`
	MaxArtifactGrowthPercent *int   `json:"max_artifact_growth_percent,omitempty" yaml:"max_artifact_growth_percent,omitempty" toml:"max_artifact_growth_percent,omitempty"`
}

func (g *SandboxPipelineRegressionGate) UnmarshalJSON(raw []byte) error {
	type plain SandboxPipelineRegressionGate
	d := json.NewDecoder(bytes.NewReader(raw))
	d.DisallowUnknownFields()
	return d.Decode((*plain)(g))
}

func (g SandboxPipelineRegressionGate) validate() error {
	if g.Mode != "warn" && g.Mode != "fail" {
		return fmt.Errorf("regression_gate.mode must be warn or fail")
	}
	found := false
	for _, v := range []*int{g.MaxDurationGrowthPercent, g.MaxMemoryGrowthPercent, g.MaxArtifactGrowthPercent} {
		if v == nil {
			continue
		}
		found = true
		if *v < 0 || *v > SandboxPipelineGrowthPercentMax {
			return fmt.Errorf("regression_gate growth limits must be between 0 and %d percent", SandboxPipelineGrowthPercentMax)
		}
	}
	if !found {
		return fmt.Errorf("regression_gate requires at least one growth limit")
	}
	return nil
}

type SandboxPipelineGateResult struct {
	Mode          string                     `json:"mode"`
	Outcome       string                     `json:"outcome"`
	BaselineRunID string                     `json:"baseline_run_id,omitempty"`
	Reason        string                     `json:"reason,omitempty"`
	Checks        []SandboxPipelineGateCheck `json:"checks,omitempty"`
}

type SandboxPipelineGateCheck struct {
	Metric           string `json:"metric"`
	MaxGrowthPercent int    `json:"max_growth_percent"`
	Baseline         *int64 `json:"baseline,omitempty"`
	Current          *int64 `json:"current,omitempty"`
	Outcome          string `json:"outcome"`
	Reason           string `json:"reason,omitempty"`
}

// The delta has the same units as the two readings, with signed values
// computed as current minus baseline. Missing peaks remain absent.
type SandboxPipelineReading struct {
	Usage                 SandboxPipelineUsage `json:"usage"`
	PeakMB                *int64               `json:"peak_mb,omitempty"`
	InfrastructureRetries int                  `json:"infrastructure_retries"`
}

type SandboxPipelineRunSummary struct {
	RunID  string `json:"run_id"`
	Status string `json:"status"`
	SandboxPipelineReading
	GateResult *SandboxPipelineGateResult `json:"gate_result,omitempty"`
}

type SandboxPipelineStageSummary struct {
	Status string               `json:"status"`
	Plan   SandboxPipelineStage `json:"plan"`
	SandboxPipelineReading
}

type SandboxPipelineStageComparison struct {
	Name                 string                       `json:"name"`
	Change               string                       `json:"change"`
	ConfigurationChanged bool                         `json:"configuration_changed"`
	SourceChanged        bool                         `json:"source_changed"`
	Baseline             *SandboxPipelineStageSummary `json:"baseline,omitempty"`
	Current              *SandboxPipelineStageSummary `json:"current,omitempty"`
	Delta                *SandboxPipelineReading      `json:"delta,omitempty"`
}

type SandboxPipelineComparison struct {
	WorkflowName         string                           `json:"workflow_name"`
	ConfigurationChanged bool                             `json:"configuration_changed"`
	Baseline             SandboxPipelineRunSummary        `json:"baseline"`
	Current              SandboxPipelineRunSummary        `json:"current"`
	Delta                SandboxPipelineReading           `json:"delta"`
	Stages               []SandboxPipelineStageComparison `json:"stages"`
}

func (c *Client) CompareSandboxPipelines(ctx context.Context, runID, baseline string) (SandboxPipelineComparison, error) {
	var out SandboxPipelineComparison
	if baseline == "" {
		baseline = SandboxPipelineLastSuccessful
	}
	path := "/v1/sandbox-pipelines/" + url.PathEscape(runID) + "/compare?baseline=" + url.QueryEscape(baseline)
	return out, c.do(ctx, http.MethodGet, path, nil, &out)
}
