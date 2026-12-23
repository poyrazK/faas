package sandboxes

// Sandbox tool statements (ADR-20261218142233 §9): grantees owe the owner
// the agreed price of every succeeded call. Each month's charges become one
// statement per grantee once the owner finalizes the month, and a
// statement exports to the owner's own Stripe, Paddle or Lago through the
// statement invoice export; Gregale never holds the money.

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"strings"
	"time"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/apid/httpkit"
	"github.com/onebox-faas/faas/pkg/apid/statementinvoices"
	"github.com/onebox-faas/faas/pkg/billing"
	"github.com/onebox-faas/faas/pkg/state"
	agentstore "github.com/onebox-faas/faas/pkg/state/agents"
)

// ToolStatementStore is the agents store's statement half.
type ToolStatementStore interface {
	SandboxToolChargeStatements(ctx context.Context, accountID string, period time.Time) ([]agentstore.SandboxToolStatement, error)
	FinalizeSandboxToolStatements(ctx context.Context, accountID string, period, now time.Time) ([]agentstore.SandboxToolStatement, error)
	SandboxToolStatements(ctx context.Context, accountID string, period *time.Time) ([]agentstore.SandboxToolStatement, error)
	SandboxToolStatement(ctx context.Context, accountID, id string) (agentstore.SandboxToolStatement, error)
	HandoffSandboxToolStatement(ctx context.Context, accountID, id, invoiceID string) error
}

// ToolStatementExports exports statements to the owner's billing provider
// (statementinvoices.Service).
type ToolStatementExports interface {
	ExportExternalStatement(ctx context.Context, acct state.Account, st statementinvoices.ExternalStatement,
		provider, customer string) (api.StatementInvoiceExportResponse, *api.Problem)
	ExternalStatementExport(ctx context.Context, accountID, kind, id string) (*api.StatementInvoiceExportResponse, error)
}

const toolPeriodLayout = "2006-01"

func (h *Handler) toolStatements(w http.ResponseWriter, acct state.Account) (ToolStatementStore, bool) {
	store, ok := h.tools(w, acct)
	if !ok {
		return nil, false
	}
	ss, ok := store.(ToolStatementStore)
	if !ok {
		api.WriteProblem(w, api.ErrSandboxUnsupported("tool", "sandbox tool statements are not available on this platform yet"))
		return nil, false
	}
	return ss, true
}

// toolPeriod reads a YYYY-MM month; "" is the current one.
func (h *Handler) toolPeriod(v string) (time.Time, *api.Problem) {
	if v == "" {
		return agentstore.SandboxToolPeriod(h.now()), nil
	}
	t, err := time.Parse(toolPeriodLayout, v)
	if err != nil {
		return time.Time{}, api.ErrValidation(fmt.Sprintf("period must be a month as YYYY-MM, not %q", v))
	}
	return t.UTC(), nil
}

// ListToolStatements handles GET /v1/sandbox-tool-statements?period=:
// the month's finalized statements, then open ones for grantees whose
// statement is not finalized.
func (h *Handler) ListToolStatements(w http.ResponseWriter, r *http.Request, acct state.Account) {
	store, ok := h.toolStatements(w, acct)
	if !ok {
		return
	}
	period, prob := h.toolPeriod(r.URL.Query().Get("period"))
	if prob != nil {
		api.WriteProblem(w, prob)
		return
	}
	final, err := store.SandboxToolStatements(r.Context(), acct.ID, &period)
	if err != nil {
		api.WriteProblem(w, h.problem(acct, "sandbox.tool.statements", err))
		return
	}
	open, err := store.SandboxToolChargeStatements(r.Context(), acct.ID, period)
	if err != nil {
		api.WriteProblem(w, h.problem(acct, "sandbox.tool.statements", err))
		return
	}
	out := api.ListSandboxToolStatementsResponse{Statements: make([]api.SandboxToolStatement, 0, len(final)+len(open))}
	done := map[string]bool{}
	for _, st := range final {
		done[st.GranteeKind+"/"+st.GranteeID] = true
		out.Statements = append(out.Statements, h.toolStatementView(r.Context(), acct.ID, st))
	}
	for _, st := range open {
		if !done[st.GranteeKind+"/"+st.GranteeID] {
			out.Statements = append(out.Statements, h.toolStatementView(r.Context(), acct.ID, st))
		}
	}
	httpkit.WriteJSON(w, http.StatusOK, out)
}

// FinalizeToolStatements handles POST /v1/sandbox-tool-statements/finalize.
func (h *Handler) FinalizeToolStatements(w http.ResponseWriter, r *http.Request, acct state.Account) {
	store, ok := h.toolStatements(w, acct)
	if !ok {
		return
	}
	var body api.FinalizeSandboxToolStatementsRequest
	if !httpkit.DecodeJSONLimit(w, r, &body, 1<<10) {
		return
	}
	if strings.TrimSpace(body.Period) == "" {
		api.WriteProblem(w, api.ErrValidation("period is required: a month that has ended, as YYYY-MM"))
		return
	}
	period, prob := h.toolPeriod(body.Period)
	if prob != nil {
		api.WriteProblem(w, prob)
		return
	}
	final, err := store.FinalizeSandboxToolStatements(r.Context(), acct.ID, period, h.now())
	if err != nil {
		api.WriteProblem(w, h.toolStatementProblem(acct, "sandbox.tool.statements.finalize", err))
		return
	}
	out := api.ListSandboxToolStatementsResponse{Statements: make([]api.SandboxToolStatement, 0, len(final))}
	for _, st := range final {
		out.Statements = append(out.Statements, h.toolStatementView(r.Context(), acct.ID, st))
	}
	if h.Audit != nil {
		h.Audit(r.Context(), "sandbox.tool.statements.finalized", acct.ID, map[string]any{"period": body.Period, "statements": len(final)})
	}
	httpkit.WriteJSON(w, http.StatusOK, out)
}

// GetToolStatement handles GET /v1/sandbox-tool-statements/{id}.
func (h *Handler) GetToolStatement(w http.ResponseWriter, r *http.Request, acct state.Account) {
	store, ok := h.toolStatements(w, acct)
	if !ok {
		return
	}
	st, err := store.SandboxToolStatement(r.Context(), acct.ID, r.PathValue("id"))
	if err != nil {
		api.WriteProblem(w, h.toolStatementProblem(acct, "sandbox.tool.statement", err))
		return
	}
	httpkit.WriteJSON(w, http.StatusOK, h.toolStatementView(r.Context(), acct.ID, st))
}

// InvoiceToolStatement handles POST /v1/sandbox-tool-statements/{id}/invoice:
// the finalized statement becomes an invoice in the account's own billing
// provider, for the grantee's customer there.
func (h *Handler) InvoiceToolStatement(w http.ResponseWriter, r *http.Request, acct state.Account) {
	store, ok := h.toolStatements(w, acct)
	if !ok {
		return
	}
	if h.ToolStatementExports == nil {
		api.WriteProblem(w, api.ErrSandboxUnsupported("tool", "statement invoices are not available on this platform yet"))
		return
	}
	var body api.InvoiceSandboxToolStatementRequest
	if !httpkit.DecodeJSONLimit(w, r, &body, 2<<10) {
		return
	}
	st, err := store.SandboxToolStatement(r.Context(), acct.ID, r.PathValue("id"))
	if err != nil {
		api.WriteProblem(w, h.toolStatementProblem(acct, "sandbox.tool.statement.invoice", err))
		return
	}
	invoice, err := toolStatementInvoice(st)
	if err != nil {
		api.WriteProblem(w, statementinvoices.StatementInvoiceProblem(err))
		return
	}
	ext := statementinvoices.ExternalStatement{Kind: state.StatementSourceSandboxTool, ID: st.ID, Start: st.PeriodStart,
		End: st.PeriodEnd(), Invoice: invoice, ExistingHandoff: st.HandoffInvoiceID,
		Handoff: func(ctx context.Context, invoiceID string) error {
			return store.HandoffSandboxToolStatement(ctx, acct.ID, st.ID, invoiceID)
		}}
	if _, prob := h.ToolStatementExports.ExportExternalStatement(r.Context(), acct, ext, body.Provider, strings.TrimSpace(body.Customer)); prob != nil {
		api.WriteProblem(w, prob)
		return
	}
	if h.Audit != nil {
		h.Audit(r.Context(), "sandbox.tool.statement.invoiced", acct.ID, map[string]any{"statement_id": st.ID,
			"period": st.PeriodStart.Format(toolPeriodLayout), "provider": body.Provider})
	}
	httpkit.WriteJSON(w, http.StatusOK, h.toolStatementView(r.Context(), acct.ID, st))
}

// toolStatementInvoice is one invoice item per tool version and price.
func toolStatementInvoice(st agentstore.SandboxToolStatement) (billing.StatementInvoice, error) {
	lines := make([]billing.LabeledInvoiceLine, 0, len(st.Lines))
	for _, l := range st.Lines {
		lines = append(lines, billing.LabeledInvoiceLine{Label: fmt.Sprintf("Succeeded calls of %s version %d", l.Tool, l.Version),
			Units: l.Calls, PriceMillicentsPerUnit: l.PriceMillicents})
	}
	return billing.LabeledStatementInvoice(strings.ToUpper(st.Currency), lines, st.TotalMillicents)
}

func (h *Handler) toolStatementView(ctx context.Context, accountID string, st agentstore.SandboxToolStatement) api.SandboxToolStatement {
	out := api.SandboxToolStatement{ID: st.ID, Period: st.PeriodStart.Format(toolPeriodLayout), Status: api.SandboxToolStatementOpen,
		Grantee: api.SandboxToolGrantee{Kind: st.GranteeKind, Label: st.GranteeLabel}, Currency: st.Currency,
		TotalMillicents: st.TotalMillicents, FinalizedAt: st.FinalizedAt, Lines: make([]api.SandboxToolStatementLine, 0, len(st.Lines))}
	for _, l := range st.Lines {
		out.Lines = append(out.Lines, api.SandboxToolStatementLine(l))
	}
	if st.ID == "" {
		return out
	}
	out.Status = api.SandboxToolStatementFinalized
	if h.ToolStatementExports != nil {
		// A failed read leaves the invoice out; the statement itself stands.
		if export, err := h.ToolStatementExports.ExternalStatementExport(ctx, accountID, state.StatementSourceSandboxTool, st.ID); err == nil {
			out.Invoice = export
		}
	}
	return out
}

func (h *Handler) toolStatementProblem(acct state.Account, operation string, err error) *api.Problem {
	switch {
	case errors.Is(err, agentstore.ErrNotFound):
		return api.NewProblem(http.StatusNotFound, api.CodeNotFound, "Statement not found", "no such sandbox tool statement")
	case errors.Is(err, agentstore.ErrSandboxToolPeriodOpen):
		return api.NewProblem(http.StatusConflict, api.CodeSandboxToolPeriodOpen, "Month still open",
			"finalize a month once it has ended and its priced grantee calls have finished")
	case errors.Is(err, agentstore.ErrSandboxToolStatementHandedOff):
		return api.NewProblem(http.StatusConflict, api.CodeConflict, "Statement already handed off",
			"the statement was already handed off to another invoice")
	}
	return h.problem(acct, operation, err)
}
