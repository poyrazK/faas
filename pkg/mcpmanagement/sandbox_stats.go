package mcpmanagement

// gregale_sandbox_stats (ADR-20261214155209 §3): a session's measured use
// and estimated cost, and, while it runs, its live CPU, memory, network
// and disk. Reading them never resumes, thaws or keeps the session awake.

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"

	"github.com/onebox-faas/faas/pkg/api"
)

const sandboxStatsTool = "gregale_sandbox_stats"

// sandboxStatsHistoryMax bounds the samples the tool returns, newest last:
// two minutes at the 5 s interval; the full hour is in the data-plane API.
const sandboxStatsHistoryMax = 24

type sandboxStatsArgs struct {
	SandboxID string `json:"sandbox_id" jsonschema:"Sandbox session ID"`
	History   bool   `json:"history,omitempty" jsonschema:"Also return the last two minutes of 5-second samples; default only the newest"`
}

func (m *management) sandboxStats(ctx context.Context, a sandboxStatsArgs) (any, error) {
	if err := validateSegment(a.SandboxID, "sandbox_id"); err != nil {
		return nil, err
	}
	usage, err := m.client.SandboxUsage(ctx, a.SandboxID)
	if err != nil {
		return nil, err
	}
	out := map[string]any{"sandbox_id": a.SandboxID, "usage": usage,
		"note": "usage.charge is the session's cost: included plan GB-hours first, then the overage rate; its billed field says whether it is billed. usage.estimate prices all of it at the overage rate and is never billed"}
	sb, err := m.client.GetSandbox(ctx, a.SandboxID)
	if err != nil {
		return nil, err
	}
	m.cacheSandboxToken(sb)
	out["state"] = sb.State
	if sb.State != "ready" && sb.State != "frozen" {
		return out, nil
	}
	raw, err := m.sandboxData(ctx, a.SandboxID, http.MethodGet, "/stats", nil, nil)
	if err != nil {
		var apiErr *api.APIError
		if errors.As(err, &apiErr) && (apiErr.Problem.Code == api.CodeSandboxNotReady || apiErr.Problem.Code == api.CodeSandboxUnsupported) {
			// Paused or moved since the read, or a node without live stats:
			// the usage still answers.
			out["live"] = apiErr.Problem.Detail
			return out, nil
		}
		return nil, err
	}
	var stats api.SandboxStats
	if err := json.Unmarshal(raw, &stats); err != nil {
		return nil, invalid("invalid_response", "the session answered unreadable stats")
	}
	if !a.History {
		stats.History = []api.SandboxStatsSample{}
	} else if n := len(stats.History); n > sandboxStatsHistoryMax {
		stats.History = stats.History[n-sandboxStatsHistoryMax:]
	}
	out["live"] = stats
	return out, nil
}
