package api

import (
	"context"
	"fmt"
	"net/http"
	"net/url"
)

type SandboxPipelineGateSimulationRequest struct {
	MaxDurationGrowthPercent *int `json:"max_duration_growth_percent,omitempty" jsonschema:"Maximum growth in command time in percent (0 to 10000)"`
	MaxMemoryGrowthPercent   *int `json:"max_memory_growth_percent,omitempty" jsonschema:"Maximum growth in peak private memory in percent (0 to 10000)"`
	MaxArtifactGrowthPercent *int `json:"max_artifact_growth_percent,omitempty" jsonschema:"Maximum growth in compressed artifact bytes in percent (0 to 10000)"`
	Window                   *int `json:"window,omitempty" jsonschema:"Number of terminal runs to examine (1 to 20, default 20)"`
}

// Policy uses fail mode to count the runs a proposed gate would block.
func (r SandboxPipelineGateSimulationRequest) Policy() (SandboxPipelineRegressionGate, int, *Problem) {
	g := SandboxPipelineRegressionGate{
		Mode: "fail", MaxDurationGrowthPercent: r.MaxDurationGrowthPercent,
		MaxMemoryGrowthPercent: r.MaxMemoryGrowthPercent, MaxArtifactGrowthPercent: r.MaxArtifactGrowthPercent,
	}
	if err := g.validate(); err != nil {
		return g, 0, ErrValidation(err.Error())
	}
	window := SandboxJobHistoryWindow
	if r.Window != nil {
		window = *r.Window
	}
	if window < 1 || window > SandboxJobHistoryWindow {
		return g, 0, ErrValidation(fmt.Sprintf("window must be between 1 and %d", SandboxJobHistoryWindow))
	}
	return g, window, nil
}

type SandboxPipelineGateSimulation struct {
	RunID        string                             `json:"run_id"`
	Window       int                                `json:"window"`
	Evaluated    int                                `json:"evaluated"`
	Passed       int                                `json:"passed"`
	WouldFail    int                                `json:"would_fail"`
	NotEvaluated int                                `json:"not_evaluated"`
	Violations   SandboxPipelineGateViolations      `json:"violations"`
	Runs         []SandboxPipelineGateSimulationRun `json:"runs"`
}

type SandboxPipelineGateViolations struct {
	Duration     int `json:"duration"`
	Memory       int `json:"memory"`
	ArtifactSize int `json:"artifact_size"`
}

type SandboxPipelineGateSimulationRun struct {
	RunID  string `json:"run_id"`
	Status string `json:"status"`
	SandboxPipelineGateResult
}

func (c *Client) SimulateSandboxPipelineGate(ctx context.Context, runID string, req SandboxPipelineGateSimulationRequest) (SandboxPipelineGateSimulation, error) {
	var out SandboxPipelineGateSimulation
	if _, _, prob := req.Policy(); prob != nil {
		return out, prob
	}
	path := "/v1/sandbox-pipelines/" + url.PathEscape(runID) + "/simulate-gate"
	err := c.doWithoutIdempotencyKey(ctx, http.MethodPost, path, req, &out)
	return out, err
}
