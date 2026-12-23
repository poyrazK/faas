package sandboxes

// Owner protections on granted tools (ADR-20261218142233 amendment 4): a
// monthly cap on what grantees' calls of a tool cost its owner, and
// refusing a grantee whose statement invoice is overdue.

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"time"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/apid/httpkit"
	"github.com/onebox-faas/faas/pkg/state"
	agentstore "github.com/onebox-faas/faas/pkg/state/agents"
)

// ToolSpendStore is the agents store's spend and overdue half.
type ToolSpendStore interface {
	SetSandboxToolSpendCap(ctx context.Context, accountID, toolID string, capMillicents int64) error
	SandboxToolSpend(ctx context.Context, toolID string) (agentstore.SandboxToolSpend, error)
	SettleSandboxToolCalls(ctx context.Context) error
	SandboxToolBillingPolicy(ctx context.Context, accountID string) (int, error)
	PutSandboxToolBillingPolicy(ctx context.Context, accountID string, days int) error
	DeleteSandboxToolBillingPolicy(ctx context.Context, accountID string) error
	OverdueSandboxToolGrantees(ctx context.Context, accountID, granteeKind, granteeID string) ([]agentstore.SandboxToolOverdue, error)
}

func (h *Handler) toolSpend(w http.ResponseWriter, acct state.Account) (ToolStore, ToolSpendStore, bool) {
	store, ok := h.tools(w, acct)
	if !ok {
		return nil, nil, false
	}
	ss, ok := store.(ToolSpendStore)
	if !ok {
		api.WriteProblem(w, api.ErrSandboxUnsupported("tool", "sandbox tool spend caps are not available on this platform yet"))
		return nil, nil, false
	}
	return store, ss, true
}

// PutToolSpendCap handles PUT /v1/sandbox-tools/{name}/spend-cap.
func (h *Handler) PutToolSpendCap(w http.ResponseWriter, r *http.Request, acct state.Account) {
	var body api.SetSandboxToolSpendCapRequest
	if !httpkit.DecodeJSONLimit(w, r, &body, 1<<10) {
		return
	}
	if body.MonthlyMillicents <= 0 || body.MonthlyMillicents > api.SandboxToolSpendCapMaxMillicents {
		api.WriteProblem(w, api.ErrValidation(fmt.Sprintf("monthly_millicents must be 1 to %d (US$%d a month, SandboxToolSpendCapMaxMillicents); %d is not",
			api.SandboxToolSpendCapMaxMillicents, api.SandboxToolSpendCapMaxMillicents/100_000, body.MonthlyMillicents)))
		return
	}
	if prob := approvedTermsProblem(r, body.Terms()); prob != nil {
		api.WriteProblem(w, prob)
		return
	}
	h.setToolSpendCap(w, r, acct, body.MonthlyMillicents)
}

// DeleteToolSpendCap handles DELETE /v1/sandbox-tools/{name}/spend-cap.
func (h *Handler) DeleteToolSpendCap(w http.ResponseWriter, r *http.Request, acct state.Account) {
	h.setToolSpendCap(w, r, acct, 0)
}

func (h *Handler) setToolSpendCap(w http.ResponseWriter, r *http.Request, acct state.Account, capMillicents int64) {
	store, ss, ok := h.toolSpend(w, acct)
	if !ok {
		return
	}
	name := r.PathValue("name")
	tool, _, err := h.toolVersions(r.Context(), store, acct.ID, name, 0)
	if err == nil {
		err = ss.SetSandboxToolSpendCap(r.Context(), acct.ID, tool.ID, capMillicents)
	}
	if err != nil {
		api.WriteProblem(w, h.toolProblem(acct, "sandbox.tool.spend_cap", name, err))
		return
	}
	if h.Audit != nil {
		h.Audit(r.Context(), "sandbox.tool.spend_cap_set", acct.ID, map[string]any{"tool": name, "monthly_millicents": capMillicents})
	}
	if capMillicents == 0 {
		w.WriteHeader(http.StatusNoContent)
		return
	}
	tool.SpendCapMillicents = capMillicents
	httpkit.WriteJSON(w, http.StatusOK, h.toolSpendView(r.Context(), store, tool, toolView(tool, nil)))
}

// toolSpendView adds the month's spend to a single tool's read. A failed
// read leaves it out; the tool itself stands.
func (h *Handler) toolSpendView(ctx context.Context, store ToolStore, t agentstore.SandboxTool, out api.SandboxTool) api.SandboxTool {
	ss, ok := store.(ToolSpendStore)
	if !ok {
		return out
	}
	if spend, err := ss.SandboxToolSpend(ctx, t.ID); err == nil {
		out.GranteeSpend = &api.SandboxToolSpend{Period: h.now().UTC().Format(toolPeriodLayout),
			SpentMillicents: spend.SpentMillicents, HeldMillicents: spend.HeldMillicents}
	}
	return out
}

// toolSpendCapProblem tells a grantee the tool is out of budget. The amount
// is the owner's business, so the grantee is not told it.
func (h *Handler) toolSpendCapProblem(name string) *api.Problem {
	reset := agentstore.SandboxToolPeriod(h.now()).AddDate(0, 1, 0)
	return api.NewProblem(http.StatusForbidden, api.CodeSandboxToolSpendCap, "Sandbox tool reached its monthly cap",
		fmt.Sprintf("the calls other accounts made of %q reached the monthly cap its owner set, counting calls still running; it resets on %s, or its owner raises it",
			name, reset.Format(time.DateOnly)))
}

// granteeOverdueProblem refuses a grantee whose statement invoice from the
// tool's owner is overdue past the owner's rule.
func (h *Handler) granteeOverdueProblem(ctx context.Context, store ToolStore, acct state.Account, g agentstore.SandboxToolGrant,
	name string) *api.Problem {
	ss, ok := store.(ToolSpendStore)
	if !ok {
		return nil
	}
	overdue, err := ss.OverdueSandboxToolGrantees(ctx, g.AccountID, g.GranteeKind, g.GranteeID)
	if err != nil {
		return h.problem(acct, "sandbox.tool.call", err)
	}
	if len(overdue) == 0 {
		return nil
	}
	o := overdue[0]
	return api.NewProblem(http.StatusPaymentRequired, api.CodeSandboxToolInvoiceOverdue, "Sandbox tool invoice overdue",
		fmt.Sprintf("%q cannot be called: its owner's invoice to %s for %s was due on %s and is unpaid; calls work again within %d minutes of its payment",
			name, g.GranteeLabel, o.PeriodStart.Format(toolPeriodLayout), o.DueAt.Format(time.DateOnly),
			int(api.ConsumerOverdueHeldSyncInterval/time.Minute)))
}

// GetToolBillingPolicy handles GET /v1/sandbox-tool-statements/billing-policy:
// the rule, and the grantees it refuses now.
func (h *Handler) GetToolBillingPolicy(w http.ResponseWriter, r *http.Request, acct state.Account) {
	_, ss, ok := h.toolSpend(w, acct)
	if !ok {
		return
	}
	days, err := ss.SandboxToolBillingPolicy(r.Context(), acct.ID)
	if err != nil {
		api.WriteProblem(w, h.toolBillingPolicyProblem(acct, err))
		return
	}
	h.writeToolBillingPolicy(w, r, ss, acct, days)
}

// PutToolBillingPolicy handles PUT /v1/sandbox-tool-statements/billing-policy.
func (h *Handler) PutToolBillingPolicy(w http.ResponseWriter, r *http.Request, acct state.Account) {
	_, ss, ok := h.toolSpend(w, acct)
	if !ok {
		return
	}
	var body api.PutSandboxToolBillingPolicyRequest
	if !httpkit.DecodeJSONLimit(w, r, &body, 1<<10) {
		return
	}
	if body.BlockOverdueAfterDays == nil || *body.BlockOverdueAfterDays < 0 || *body.BlockOverdueAfterDays > api.ConsumerOverdueBlockMaxDays {
		api.WriteProblem(w, api.ErrValidation(fmt.Sprintf("block_overdue_after_days must be 0 to %d", api.ConsumerOverdueBlockMaxDays)))
		return
	}
	if prob := approvedTermsProblem(r, body.Terms()); prob != nil {
		api.WriteProblem(w, prob)
		return
	}
	if err := ss.PutSandboxToolBillingPolicy(r.Context(), acct.ID, *body.BlockOverdueAfterDays); err != nil {
		api.WriteProblem(w, h.toolBillingPolicyProblem(acct, err))
		return
	}
	if h.Audit != nil {
		h.Audit(r.Context(), "sandbox.tool.billing_policy_updated", acct.ID, map[string]any{"block_overdue_after_days": *body.BlockOverdueAfterDays})
	}
	h.writeToolBillingPolicy(w, r, ss, acct, *body.BlockOverdueAfterDays)
}

// DeleteToolBillingPolicy handles DELETE
// /v1/sandbox-tool-statements/billing-policy: overdue grantees may call again
// at once.
func (h *Handler) DeleteToolBillingPolicy(w http.ResponseWriter, r *http.Request, acct state.Account) {
	_, ss, ok := h.toolSpend(w, acct)
	if !ok {
		return
	}
	if err := ss.DeleteSandboxToolBillingPolicy(r.Context(), acct.ID); err != nil {
		api.WriteProblem(w, h.toolBillingPolicyProblem(acct, err))
		return
	}
	if h.Audit != nil {
		h.Audit(r.Context(), "sandbox.tool.billing_policy_deleted", acct.ID, nil)
	}
	w.WriteHeader(http.StatusNoContent)
}

func (h *Handler) writeToolBillingPolicy(w http.ResponseWriter, r *http.Request, ss ToolSpendStore, acct state.Account, days int) {
	overdue, err := ss.OverdueSandboxToolGrantees(r.Context(), acct.ID, "", "")
	if err != nil {
		api.WriteProblem(w, h.toolBillingPolicyProblem(acct, err))
		return
	}
	out := api.SandboxToolBillingPolicy{BlockOverdueAfterDays: days, Blocked: make([]api.SandboxToolBlockedGrantee, 0, len(overdue))}
	for _, o := range overdue {
		out.Blocked = append(out.Blocked, api.SandboxToolBlockedGrantee{Grantee: api.SandboxToolGrantee{Kind: o.GranteeKind, Label: o.GranteeLabel},
			StatementID: o.StatementID, Period: o.PeriodStart.Format(toolPeriodLayout), TotalMillicents: o.TotalMillicents, DueAt: o.DueAt})
	}
	httpkit.WriteJSON(w, http.StatusOK, out)
}

func (h *Handler) toolBillingPolicyProblem(acct state.Account, err error) *api.Problem {
	if errors.Is(err, agentstore.ErrNotFound) {
		return api.NewProblem(http.StatusNotFound, api.CodeNotFound, "No billing policy",
			"the account has no sandbox tool billing policy; grantees are never refused for unpaid invoices")
	}
	return h.problem(acct, "sandbox.tool.billing_policy", err)
}
