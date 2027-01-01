package api

// adr: 20270101112000

import (
	"context"
	"net/http"
	"net/url"
	"strconv"
	"time"
)

// Limits of run summaries.
const (
	// RunSummaryHostsMax is how many host names a summary keeps.
	RunSummaryHostsMax = 100
	// RunSummarySettle is how long after its end a run is summarised: its
	// last usage arrives late. A trace's spans come in several exports.
	RunSummarySettle      = 2 * time.Minute
	RunSummaryTraceSettle = 15 * time.Minute
	// RunSummaryWindow is how long after its end a run still gets a summary.
	// It is under the shortest retention, a day, so that a pruned summary is
	// not written again.
	RunSummaryWindow = 20 * time.Hour
	// RunSummaryBatch is how many runs of one kind are summarised at once,
	// and RunSummaryPruneBatch how many summaries are deleted at once.
	RunSummaryBatch      = 200
	RunSummaryPruneBatch = 1000
	// RunSummaryInterval is how often agentd looks for ended runs.
	RunSummaryInterval = time.Minute
)

// RunSummaryKeepDays is how long an account of the plan keeps summaries.
func RunSummaryKeepDays(plan Plan) int {
	i := plan.PlanIndex()
	if i < 0 || i >= len(AgentOutputRetentionDays) {
		return 1
	}
	return max(1, AgentOutputRetentionDays[i])
}

// The kinds of run that have a summary.
const (
	RunSummaryAgentRun   = "agent_run"
	RunSummarySandbox    = "sandbox"
	RunSummarySandboxJob = "sandbox_job"
	RunSummaryAgentTrace = "agent_trace"
)

// How a run ended. A sandbox that was closed is unknown: only its owner knows
// whether it did its work.
const (
	RunResultSucceeded = "succeeded"
	RunResultFailed    = "failed"
	RunResultStopped   = "stopped"
	RunResultUnknown   = "unknown"
)

// Why a run failed.
const (
	RunFailureTimeout           = "timeout"
	RunFailureOutOfMemory       = "out_of_memory"
	RunFailureMissingDependency = "missing_dependency"
	RunFailureCommand           = "command"
	RunFailureSetup             = "setup"
	RunFailureCheck             = "check"
	RunFailureLimit             = "limit"
	RunFailurePlatform          = "platform"
	RunFailureOther             = "other"
)

// RunSummaryKinds, RunResults and RunFailureReasons list the values above.
var (
	RunSummaryKinds   = []string{RunSummaryAgentRun, RunSummarySandbox, RunSummarySandboxJob, RunSummaryAgentTrace}
	RunResults        = []string{RunResultSucceeded, RunResultFailed, RunResultStopped, RunResultUnknown}
	RunFailureReasons = []string{RunFailureTimeout, RunFailureOutOfMemory, RunFailureMissingDependency, RunFailureCommand, RunFailureSetup,
		RunFailureCheck, RunFailureLimit, RunFailurePlatform, RunFailureOther}
)

// RunSummary is what one ended run used and how it ended. A number that was
// not measured is absent. Name is the agent, the sandbox's preset or the
// saved job.
type RunSummary struct {
	Kind          string    `json:"kind"`
	ID            string    `json:"id"`
	TenantID      string    `json:"tenant_id,omitempty"`
	ParentRunID   string    `json:"parent_run_id,omitempty"`
	Name          string    `json:"name,omitempty"`
	AgentVersion  *int      `json:"agent_version,omitempty"`
	Harness       string    `json:"harness,omitempty"`
	StartedAt     time.Time `json:"started_at"`
	EndedAt       time.Time `json:"ended_at"`
	Result        string    `json:"result"`
	FailureReason string    `json:"failure_reason,omitempty"`
	EndCode       string    `json:"end_code,omitempty"`
	ExitCode      *int      `json:"exit_code,omitempty"`
	RAMMB         *int      `json:"ram_mb,omitempty"`
	PeakMemoryMB  *int64    `json:"peak_memory_mb,omitempty"`
	MeasuredMS    *int64    `json:"measured_ms,omitempty"`
	PausedMS      *int64    `json:"paused_ms,omitempty"`
	BootMS        *int      `json:"boot_ms,omitempty"`
	ModelCalls    *int64    `json:"model_calls,omitempty"`
	ToolCalls     *int      `json:"tool_calls,omitempty"`
	// AISpendMillicents is what the run's model calls through Gregale cost.
	AISpendMillicents *int64 `json:"ai_spend_millicents,omitempty"`
	InputTokens       *int64 `json:"input_tokens,omitempty"`
	OutputTokens      *int64 `json:"output_tokens,omitempty"`
	// Hosts are the first RunSummaryHostsMax names the run reached;
	// HostsReached counts all of them and HostsRefused those refused.
	Hosts        []string `json:"hosts,omitempty"`
	HostsReached *int     `json:"hosts_reached,omitempty"`
	HostsRefused *int     `json:"hosts_refused,omitempty"`
}

// RunSummaryList is a page of summaries, latest first.
type RunSummaryList struct {
	Items      []RunSummary `json:"items"`
	NextBefore string       `json:"next_before,omitempty"`
}

// RunSummaryQuery picks a page of summaries. Before is a page's NextBefore.
type RunSummaryQuery struct {
	Kind, Name, Result, FailureReason, Before string
	Limit                                     int
}

func (q RunSummaryQuery) encode() string {
	v := url.Values{}
	for key, value := range map[string]string{"kind": q.Kind, "name": q.Name, "result": q.Result, "failure_reason": q.FailureReason, "before": q.Before} {
		if value != "" {
			v.Set(key, value)
		}
	}
	if q.Limit > 0 {
		v.Set("limit", strconv.Itoa(q.Limit))
	}
	if len(v) == 0 {
		return ""
	}
	return "?" + v.Encode()
}

// ListRunSummaries lists ended runs, latest first.
func (c *Client) ListRunSummaries(ctx context.Context, q RunSummaryQuery) (RunSummaryList, error) {
	var out RunSummaryList
	return out, c.do(ctx, http.MethodGet, "/v1/run-summaries"+q.encode(), nil, &out)
}
