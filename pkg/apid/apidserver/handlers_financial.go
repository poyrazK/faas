package apidserver

import (
	"errors"
	"log/slog"
	"net/http"
	"net/url"
	"slices"
	"strings"
	"time"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/apid/costbreakdown"
	"github.com/onebox-faas/faas/pkg/apid/orgbilling"
	"github.com/onebox-faas/faas/pkg/billing"
	"github.com/onebox-faas/faas/pkg/state"
)

func (s *server) getFinancialCosts(w http.ResponseWriter, r *http.Request, acct state.Account) {
	now := time.Now().UTC()
	start, problem := financialMonth(r, now, "by")
	if problem != nil {
		api.WriteProblem(w, problem)
		return
	}
	by := r.URL.Query().Get("by")
	if problem := s.financialBreakdownAllowed(r, acct, by); problem != nil {
		api.WriteProblem(w, problem)
		return
	}
	report, err := billing.ReadFinancialCosts(r.Context(), s.store, acct.ID, start, now)
	if err != nil {
		api.WriteProblem(w, s.financialFailure(r, "costs", err))
		return
	}
	if by != "" {
		if report.Breakdown, err = costbreakdown.Build(r.Context(), s.store, report, by); err != nil {
			api.WriteProblem(w, s.financialFailure(r, "costs", err))
			return
		}
	}
	report.RedisCacheAppIDs = s.redisCacheAppIDs(r, acct)
	if orgbilling.CanReadInvoices(r, acct) {
		invoices, err := s.store.ListInvoicesForAccount(r.Context(), acct.ID, &start, time.Time{}, api.MaxFOCUSExportInvoices+1)
		if err != nil {
			api.WriteProblem(w, api.ErrCapacity("could not read billing invoices"))
			return
		}
		if len(invoices) > api.MaxFOCUSExportInvoices {
			api.WriteProblem(w, api.ErrValidation("invoice history exceeds the financial report limit"))
			return
		}
		for _, invoice := range invoices {
			report.Invoices = append(report.Invoices, invoiceResponse(invoice))
		}
	}
	w.Header().Set("Cache-Control", "private, no-store")
	writeJSON(w, http.StatusOK, report)
}

// financialBreakdownAllowed checks a costs request's ?by= grouping
// (ADR-20261203075738): a known grouping, and by member only for a role that
// may see members' usage.
func (s *server) financialBreakdownAllowed(r *http.Request, acct state.Account, by string) *api.Problem {
	if problem := costbreakdown.ParseBy(by); problem != nil {
		return problem
	}
	if costbreakdown.NamesMembers(by) {
		return orgbilling.AuthorizeMemberUsage(r, acct, s.audit)
	}
	return nil
}

func (s *server) getFinancialForecast(w http.ResponseWriter, r *http.Request, acct state.Account) {
	now := time.Now().UTC()
	start, problem := financialMonth(r, now)
	if problem != nil {
		api.WriteProblem(w, problem)
		return
	}
	report, err := billing.ReadFinancialCosts(r.Context(), s.store, acct.ID, start, now)
	if err != nil {
		api.WriteProblem(w, s.financialFailure(r, "forecast", err))
		return
	}
	w.Header().Set("Cache-Control", "private, no-store")
	subtotal := billing.ProjectedSubtotal(acct.Plan, report.Meters)
	writeJSON(w, http.StatusOK, api.FinancialForecastResponse{PeriodStart: report.PeriodStart, PeriodEnd: report.PeriodEnd, AsOf: report.AsOf, Currency: report.Currency, Meters: report.Meters,
		ProjectedSubtotalMillicents: subtotal, MissingBillComponents: billing.ForecastMissingComponents(report.MissingBillComponents, subtotal)})
}

// financialMonth reads the month parameter. extra names the other
// single-valued parameters the route takes (costs: by, ADR-20261203075738).
func financialMonth(r *http.Request, now time.Time, extra ...string) (time.Time, *api.Problem) {
	q, err := url.ParseQuery(r.URL.RawQuery)
	if err != nil {
		return time.Time{}, api.ErrValidation("invalid billing query")
	}
	for key, values := range q {
		if (key != "month" && !slices.Contains(extra, key)) || len(values) != 1 {
			return time.Time{}, api.ErrValidation(financialQueryHint(extra))
		}
	}
	month := q.Get("month")
	if month == "" {
		month = now.UTC().Format("2006-01")
	}
	start, err := time.Parse("2006-01", month)
	if err != nil || start.IsZero() || start.After(now) {
		return time.Time{}, api.ErrValidation("expected a current or historical month in YYYY-MM format")
	}
	return start, nil
}

// financialFailure logs an unclassified financial read error before it
// becomes a generic 503. The response cannot name the cause, and without this
// line nothing records it: October's pre-switch EUR price snapshots failed
// every cost report this way, invisibly.
func (s *server) financialFailure(r *http.Request, operation string, err error) *api.Problem {
	problem := financialProblem(err)
	if problem.Status >= http.StatusInternalServerError && !errors.Is(err, billing.ErrFinancialUnavailable) {
		s.log.WarnContext(r.Context(), "financial read failed", slog.String("operation", operation), slog.String("err", err.Error()))
	}
	return problem
}

func financialProblem(err error) *api.Problem {
	if errors.Is(err, billing.ErrFinancialUnavailable) {
		return api.NewProblem(http.StatusServiceUnavailable, api.CodeCapacity, "Financial history unavailable", "Retained financial evidence is not available on this deployment.")
	}
	if errors.Is(err, state.ErrFinancialAllocationLimit) {
		return api.NewProblem(http.StatusUnprocessableEntity, api.CodeValidation, "Cost report limit exceeded", "No partial cost report was produced.").WithLimit(api.FinancialAllocationMax, api.FinancialAllocationMax+1)
	}
	if errors.Is(err, state.ErrInvalidArgument) {
		return api.ErrValidation("invalid financial policy or period")
	}
	if errors.Is(err, state.ErrNotFound) {
		return api.NewProblem(http.StatusNotFound, api.CodeNotFound, "Budget scope not found", "The requested scope does not exist on this account.")
	}
	return api.ErrCapacity("could not read retained financial evidence")
}

func (s *server) previewFinancialBudget(w http.ResponseWriter, r *http.Request, acct state.Account) {
	if r.URL.RawQuery != "" {
		api.WriteProblem(w, api.ErrValidation("budget previews use the current UTC usage month and accept no query parameters"))
		return
	}
	var req api.FinancialBudgetPreviewRequest
	if err := decodeJSON(r, &req); err != nil {
		api.WriteProblem(w, api.ErrValidation("expected a budget spec"))
		return
	}
	preview, err := billing.PreviewFinancialBudget(r.Context(), s.store, acct.ID, req.Spec, time.Now().UTC())
	if err != nil {
		api.WriteProblem(w, s.financialFailure(r, "budget_preview", err))
		return
	}
	w.Header().Set("Cache-Control", "private, no-store")
	writeJSON(w, http.StatusOK, preview)
}

// redisCacheAppIDs lists the account's managed Redis cache apps for the cost
// report's labels, deleted and purged ones too: their usage stays in the
// period after they are gone (prod hunt 2026-12-05). A failed read only drops
// the labels.
func (s *server) redisCacheAppIDs(r *http.Request, acct state.Account) []string {
	if history, ok := s.store.(state.ManagedValkeyCacheHistoryReader); ok {
		ids, err := history.ManagedValkeyCacheHistoryAppIDs(r.Context(), acct.ID)
		if err == nil {
			return ids
		}
		s.log.WarnContext(r.Context(), "apid: financial costs: list redis cache history", "account_id", acct.ID, "err", err)
	}
	store, ok := s.store.(state.ManagedValkeyStore)
	if !ok {
		return nil
	}
	caches, err := store.ListManagedValkeyCaches(r.Context(), acct.ID)
	if err != nil {
		s.log.WarnContext(r.Context(), "apid: financial costs: list redis caches", "account_id", acct.ID, "err", err)
		return nil
	}
	ids := make([]string, 0, len(caches))
	for _, cache := range caches {
		ids = append(ids, cache.AppID)
	}
	return ids
}

func financialQueryHint(extra []string) string {
	if len(extra) == 0 {
		return "expected at most one month parameter"
	}
	return "expected at most one each of month, " + strings.Join(extra, ", ")
}
