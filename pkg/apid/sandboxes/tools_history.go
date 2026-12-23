package sandboxes

// adr: 20261218142233 amendment 3 — a tool's owner lists its calls, by
// caller and state, with their totals. A grantee reads its own calls one by
// one, never the history.

import (
	"fmt"
	"net/http"
	"net/url"
	"slices"
	"strconv"
	"strings"

	"github.com/google/uuid"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/apid/httpkit"
	"github.com/onebox-faas/faas/pkg/state"
	agentstore "github.com/onebox-faas/faas/pkg/state/agents"
)

var toolCallStates = []string{api.SandboxToolCallQueued, api.SandboxToolCallRunning, api.SandboxToolCallSucceeded, api.SandboxToolCallFailed}

// ListToolCalls handles GET /v1/sandbox-tools/{name}/calls: the owner's
// history of the tool's calls, newest first, with totals on the first page.
func (h *Handler) ListToolCalls(w http.ResponseWriter, r *http.Request, acct state.Account) {
	store, ok := h.tools(w, acct)
	if !ok {
		return
	}
	q, prob := toolCallQuery(r.URL.Query())
	if prob != nil {
		api.WriteProblem(w, prob)
		return
	}
	name := r.PathValue("name")
	if owner, _ := api.SplitSandboxToolName(name); owner != "" {
		api.WriteProblem(w, api.ErrValidation("only a tool's owner lists its calls; read one of yours with GET /v1/sandbox-tools/{name}/calls/{id}"))
		return
	}
	tool, _, err := h.toolVersions(r.Context(), store, acct.ID, name, 0)
	if err != nil {
		api.WriteProblem(w, h.toolProblem(acct, "sandbox.tool.call.list", name, err))
		return
	}
	limit := q.Limit
	q.AccountID, q.ToolID, q.Limit = acct.ID, tool.ID, limit+1
	calls, err := store.SandboxToolCalls(r.Context(), q)
	if err != nil {
		api.WriteProblem(w, h.toolProblem(acct, "sandbox.tool.call.list", name, err))
		return
	}
	out := api.ListSandboxToolCallsResponse{Calls: make([]api.SandboxToolCallSummary, 0, len(calls))}
	if len(calls) > limit {
		calls = calls[:limit]
		out.NextCursor = calls[limit-1].ID
	}
	for _, c := range calls {
		out.Calls = append(out.Calls, toolCallSummary(c))
	}
	if q.Before == "" {
		totals, err := store.SandboxToolCallTotals(r.Context(), q)
		if err != nil {
			api.WriteProblem(w, h.toolProblem(acct, "sandbox.tool.call.list", name, err))
			return
		}
		out.Totals = &api.SandboxToolCallTotals{Calls: totals.Calls, Succeeded: totals.Succeeded, Failed: totals.Failed, Active: totals.Active,
			AverageDurationMS: totals.AverageMS, ChargedMillicents: totals.ChargedMillicents, RetentionDays: api.SandboxToolCallRetentionDays}
	}
	httpkit.WriteJSON(w, http.StatusOK, out)
}

// toolCallQuery reads the history's filters and page.
func toolCallQuery(v url.Values) (agentstore.SandboxToolCallQuery, *api.Problem) {
	q := agentstore.SandboxToolCallQuery{State: v.Get("state"), Before: v.Get("cursor"), Limit: api.SandboxToolCallsPageDefault}
	if q.State != "" && !slices.Contains(toolCallStates, q.State) {
		return q, api.ErrValidation("state must be " + strings.Join(toolCallStates, ", "))
	}
	// Grants keep an email in lower case, and org slugs are lower case.
	switch caller := strings.ToLower(strings.TrimSpace(v.Get("caller"))); {
	case caller == api.SandboxToolCallerSelf:
		q.Own = true
	case len(caller) > 320 || strings.ContainsAny(caller, " \t\r\n\x00"):
		return q, api.ErrValidation("caller must be a grantee's email or org slug, or me for your own calls")
	default:
		q.Caller = strings.ToValidUTF8(caller, "")
	}
	if q.Before != "" && uuid.Validate(q.Before) != nil {
		return q, api.ErrValidation("cursor must be the next_cursor of the page before")
	}
	if raw := v.Get("limit"); raw != "" {
		n, err := strconv.Atoi(raw)
		if err != nil || n < 1 || n > api.SandboxToolCallsPageMax {
			return q, api.ErrValidation(fmt.Sprintf("limit must be 1 to %d", api.SandboxToolCallsPageMax))
		}
		q.Limit = n
	}
	return q, nil
}

func toolCallSummary(c agentstore.SandboxToolCallRecord) api.SandboxToolCallSummary {
	view := toolCallView(c.SandboxToolCall)
	out := api.SandboxToolCallSummary{ID: view.ID, Version: view.Version, State: view.State, ExitCode: view.ExitCode, Error: view.Error,
		CreatedAt: view.CreatedAt, StartedAt: view.StartedAt, FinishedAt: view.FinishedAt, DurationMS: view.DurationMS,
		PriceMillicents: view.PriceMillicents, Charged: view.Charged,
		Caller: api.SandboxToolGrantee{Kind: c.GranteeKind, Label: c.GranteeLabel}}
	if c.GranteeKind == "" {
		out.Caller = api.SandboxToolGrantee{Kind: api.SandboxToolCallerOwner, Label: api.SandboxToolCallerSelf}
	}
	return out
}
