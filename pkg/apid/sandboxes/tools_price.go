package sandboxes

import (
	"fmt"
	"net/http"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/apid/httpkit"
	"github.com/onebox-faas/faas/pkg/state"
	agentstore "github.com/onebox-faas/faas/pkg/state/agents"
)

// toolPriceProblem refuses a per-call price outside 0 to
// SandboxToolPriceMaxMillicents (ADR-20261218142233 §9).
func toolPriceProblem(p int64) *api.Problem {
	if p < 0 || p > api.SandboxToolPriceMaxMillicents {
		return api.ErrValidation(fmt.Sprintf("price_millicents must be 0 to %d (US$%d per call, SandboxToolPriceMaxMillicents); %d is not",
			api.SandboxToolPriceMaxMillicents, api.SandboxToolPriceMaxMillicents/100_000, p))
	}
	return nil
}

// toolCallCharged reports whether the caller owes a call's price: a
// grantee's call that succeeded at a price above zero.
func toolCallCharged(c agentstore.SandboxToolCall) bool {
	return c.GrantID != "" && c.State == api.SandboxToolCallSucceeded && c.PriceMillicents > 0
}

// SetToolPrice handles PUT /v1/sandbox-tools/{name}/price: a version's
// per-call price for calls made from now on (version 0: the newest ready
// one). Calls already made keep theirs; a grant's own price still wins.
func (h *Handler) SetToolPrice(w http.ResponseWriter, r *http.Request, acct state.Account) {
	store, ok := h.tools(w, acct)
	if !ok {
		return
	}
	var body api.SetSandboxToolPriceRequest
	if !httpkit.DecodeJSONLimit(w, r, &body, 1<<10) {
		return
	}
	if prob := toolPriceProblem(body.PriceMillicents); prob != nil {
		api.WriteProblem(w, prob)
		return
	}
	if body.Version < 0 {
		api.WriteProblem(w, api.ErrValidation("version must be a number from 1, or 0 for the newest ready one"))
		return
	}
	name := r.PathValue("name")
	tool, _, err := h.toolVersions(r.Context(), store, acct.ID, name, 0)
	if err != nil {
		api.WriteProblem(w, h.toolProblem(acct, "sandbox.tool.price", name, err))
		return
	}
	n := body.Version
	if n == 0 {
		if tool.LatestN == 0 {
			api.WriteProblem(w, toolNotReady(name, "it has no ready version to price yet"))
			return
		}
		n = tool.LatestN
	}
	if err := store.SetSandboxToolVersionPrice(r.Context(), acct.ID, tool.ID, n, body.PriceMillicents); err != nil {
		api.WriteProblem(w, h.toolProblem(acct, "sandbox.tool.price", name, err))
		return
	}
	_, versions, err := h.toolVersions(r.Context(), store, acct.ID, name, n)
	if err != nil {
		api.WriteProblem(w, h.toolProblem(acct, "sandbox.tool.price", name, err))
		return
	}
	if h.Audit != nil {
		h.Audit(r.Context(), "sandbox.tool.priced", acct.ID, map[string]any{"tool": name, "version": n,
			"price_millicents": body.PriceMillicents})
	}
	httpkit.WriteJSON(w, http.StatusOK, toolVersionView(versions[0]))
}
