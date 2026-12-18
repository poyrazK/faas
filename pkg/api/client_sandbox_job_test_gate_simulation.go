package api

import (
	"context"
	"fmt"
	"net/http"
	"time"
)

// The embedded gate is the complete proposal, including its quarantine.
type SandboxJobTestGateSimulationRequest struct {
	SandboxJobTestGate
	Revision int  `json:"revision,omitempty" jsonschema:"Saved definition revision to examine. Omit for the latest."`
	Window   *int `json:"window,omitempty" jsonschema:"Completed jobs to examine (1 to 20, default 20)"`
}

func (r SandboxJobTestGateSimulationRequest) Validate(name string) (int, *Problem) {
	if prob := ValidateSandboxJobDefinitionRef(name, r.Revision); prob != nil {
		return 0, prob
	}
	if prob := r.SandboxJobTestGate.validate(); prob != nil {
		return 0, prob
	}
	window := SandboxJobHistoryWindow
	if r.Window != nil {
		window = *r.Window
	}
	if window < 1 || window > SandboxJobHistoryWindow {
		return 0, ErrValidation(fmt.Sprintf("window must be between 1 and %d", SandboxJobHistoryWindow))
	}
	return window, nil
}

type SandboxJobTestGateSimulation struct {
	Definition          SandboxJobDefinitionRef           `json:"definition"`
	Mode                string                            `json:"mode"`
	EvaluatedAt         time.Time                         `json:"evaluated_at"`
	Window              int                               `json:"window"`
	Evaluated           int                               `json:"evaluated"`
	Passed              int                               `json:"passed"`
	WouldWarn           int                               `json:"would_warn"`
	WouldBlock          int                               `json:"would_block"`
	Inconclusive        int                               `json:"inconclusive"`
	QuarantineDependent int                               `json:"quarantine_dependent"`
	Jobs                []SandboxJobTestGateSimulationJob `json:"jobs"`
}

type SandboxJobTestGateSimulationJob struct {
	JobID               string     `json:"job_id"`
	JobPath             string     `json:"job_path"`
	State               string     `json:"state"`
	Outcome             string     `json:"outcome"`
	ReportStatus        string     `json:"report_status,omitempty"`
	Reason              string     `json:"reason,omitempty"`
	Violations          []string   `json:"violations,omitempty"`
	QuarantineDependent bool       `json:"quarantine_dependent"`
	ImpactAt            *time.Time `json:"impact_at,omitempty"`
	ExpiryViolations    []string   `json:"expiry_violations,omitempty"`
}

func (c *Client) SimulateSandboxJobTestGate(ctx context.Context, name string, req SandboxJobTestGateSimulationRequest) (SandboxJobTestGateSimulation, error) {
	var out SandboxJobTestGateSimulation
	if _, prob := req.Validate(name); prob != nil {
		return out, prob
	}
	err := c.doWithoutIdempotencyKey(ctx, http.MethodPost, jobDefinitionPath(name)+"/simulate-test-gate", req, &out)
	return out, err
}
