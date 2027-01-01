package gateway

import (
	"context"
	"net/http"
	"strconv"
	"time"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/state"
)

// TenantRequestBudgetStore admits one request against a customer-wide,
// cross-replica counter. It must never fall back to a local allowance on error.
type TenantRequestBudgetStore interface {
	AdmitTenantRequest(context.Context, string, string) (TenantRequestBudgetDecision, error)
}

type TenantRequestBudgetDecision struct {
	Allowed           bool
	Scope             string
	Limit             int64
	Observed          int64
	RetryAfterSeconds int64
	// OverdueDueAt is the due date of the invoice holding the tenant when
	// Scope is TenantBudgetScopeOverdue (ADR-1324).
	OverdueDueAt time.Time
	// SpendCurrency is the cap's currency when Scope is
	// TenantBudgetScopeSpendCap; Limit is the cap and Observed the month's
	// amount due (ADR-20261019100331).
	SpendCurrency string
}

// TenantBudgetScopeOverdue refuses a tenant held for an overdue invoice
// (ADR-1324).
const TenantBudgetScopeOverdue = "overdue"

// TenantBudgetScopeSpendCap refuses a tenant past its monthly spend cap
// (ADR-20261019100331).
const TenantBudgetScopeSpendCap = "spend_cap"

// TenantBudgetScopeDay refuses a tenant that used its requests for the UTC
// day; its other budget scope is the minute.
const TenantBudgetScopeDay = "day"

type suppressFinancialUsageKey struct{}

func suppressFinancialUsage(r *http.Request) {
	*r = *r.WithContext(context.WithValue(r.Context(), suppressFinancialUsageKey{}, true))
}

func (h *Handler) WithTenantRequestBudgetStore(store TenantRequestBudgetStore) *Handler {
	h.tenantRequestBudgetStore = store
	h.tenantRequestBudgetEnabled = true
	return h
}

func (h *Handler) enforceTenantRequestBudget(w http.ResponseWriter, r *http.Request, rec *statusRecorder, app App, deploymentSmoke bool) bool {
	tenantID := authenticatedFrom(r.Context()).PlatformTenantID
	if deploymentSmoke || !h.tenantRequestBudgetEnabled || tenantID == "" {
		return true
	}
	if h.tenantRequestBudgetStore == nil {
		h.denyTenantBudgetUnavailable(w, r, rec, app)
		return false
	}
	decision, err := h.tenantRequestBudgetStore.AdmitTenantRequest(r.Context(), app.AccountID, tenantID)
	if err != nil {
		if h.log != nil {
			h.log.Error("platform tenant request admission unavailable", "err", err, "tenant_id", tenantID)
		}
		h.denyTenantBudgetUnavailable(w, r, rec, app)
		return false
	}
	// Overdue holds and spend caps are API monetization: while it is off the
	// tenant is served (ADR-20261018090210). They refused before its budget
	// was counted, so this request does not use budget.
	monetized := decision.Scope == TenantBudgetScopeOverdue || decision.Scope == TenantBudgetScopeSpendCap
	if decision.Allowed || monetized && !h.APIMonetizationEnabledFor(app.AccountID) {
		return true
	}
	recordTrafficLimiter(r.Context(), "tenant")
	recordTrafficRefusal(r.Context(), "rate_limited")
	suppressFinancialUsage(r)
	if decision.Scope == TenantBudgetScopeOverdue {
		h.denyTenantOverdue(w, r, rec, app, decision.OverdueDueAt)
		return false
	}
	if decision.Scope == TenantBudgetScopeSpendCap {
		h.tenantRefusals.record(app.AccountID, tenantID, state.PlatformTenantRefusalSpendCap, decision.Limit)
		h.denyTenantSpendCap(w, r, rec, app, decision)
		return false
	}
	kind := state.PlatformTenantRefusalRequestsMinute
	if decision.Scope == TenantBudgetScopeDay {
		kind = state.PlatformTenantRefusalRequestsDay
	}
	h.tenantRefusals.record(app.AccountID, tenantID, kind, decision.Limit)
	if decision.RetryAfterSeconds < 1 {
		decision.RetryAfterSeconds = 1
	}
	w.Header().Set("Retry-After", strconv.FormatInt(decision.RetryAfterSeconds, 10))
	w.Header().Set("X-Faas-Rate-Limit-Scope", "platform-tenant")
	problem := api.NewProblem(http.StatusTooManyRequests, "tenant_request_budget_exceeded",
		"Customer request budget exceeded", "the platform customer has exhausted its request budget")
	// A bigger plan lifts the budget: the tenant's plan page, when it may
	// pick one (ADR-20261219084814 §5).
	problem.UpgradeURL = h.tenantUpgradeURL(r.Context(), app.AccountID, tenantID)
	api.WriteProblem(w, problem)
	h.observe(r, rec.status, app.ID, string(app.Plan), false, Target{})
	return false
}

// denyTenantOverdue refuses a tenant whose exported invoice is unpaid past
// its account's rule (ADR-1324) until it is paid or voided.
func (h *Handler) denyTenantOverdue(w http.ResponseWriter, r *http.Request, rec *statusRecorder, app App, dueAt time.Time) {
	detail := "the platform customer has an overdue invoice"
	if !dueAt.IsZero() {
		detail += " due " + dueAt.UTC().Format(time.RFC3339)
	}
	api.WriteProblem(w, api.NewProblem(http.StatusPaymentRequired, api.CodeTenantInvoiceOverdue,
		"Customer invoice overdue", detail))
	h.observe(r, rec.status, app.ID, string(app.Plan), false, Target{})
}

// denyTenantSpendCap refuses a tenant whose month to date passed its
// spend cap (ADR-20261019100331); it resumes when credit or a raised cap
// lifts it, or next month.
func (h *Handler) denyTenantSpendCap(w http.ResponseWriter, r *http.Request, rec *statusRecorder, app App, decision TenantRequestBudgetDecision) {
	w.Header().Set("X-Faas-Rate-Limit-Scope", "platform-tenant-spend-cap")
	detail := "the platform customer's monthly spend cap is " + strconv.FormatInt(decision.Limit, 10) + " " + decision.SpendCurrency +
		" millicents; requests resume next month or once credit or a higher cap covers the amount due"
	api.WriteProblem(w, api.NewProblem(http.StatusPaymentRequired, api.CodeTenantSpendCapReached, "Customer spend cap reached", detail).
		WithLimit(decision.Limit, decision.Observed))
	h.observe(r, rec.status, app.ID, string(app.Plan), false, Target{})
}

func (h *Handler) denyTenantBudgetUnavailable(w http.ResponseWriter, r *http.Request, rec *statusRecorder, app App) {
	recordTrafficLimiter(r.Context(), "tenant")
	recordTrafficRefusal(r.Context(), "rate_limit_unavailable")
	suppressFinancialUsage(r)
	api.WriteProblem(w, api.NewProblem(http.StatusServiceUnavailable, "tenant_request_budget_unavailable",
		"Customer request budget unavailable", "request admission could not be verified"))
	h.observe(r, rec.status, app.ID, string(app.Plan), false, Target{})
}
