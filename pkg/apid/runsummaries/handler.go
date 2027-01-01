// Package runsummaries serves the summaries of an account's ended runs
// (ADR-20270101112000).
package runsummaries

import (
	"context"
	"fmt"
	"net/http"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/google/uuid"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/apid/httpkit"
	"github.com/onebox-faas/faas/pkg/state"
	agentstore "github.com/onebox-faas/faas/pkg/state/agents"
)

// Store reads summaries; *agentstore.Store implements it.
type Store interface {
	RunSummaries(ctx context.Context, accountID string, f agentstore.RunSummaryFilter) ([]api.RunSummary, error)
}

// Handler serves /v1/run-summaries.
type Handler struct {
	Store Store
	// Enabled says whether the feature is released to an account.
	Enabled func(acct state.Account) bool
	// Failed logs an error and returns the problem to answer with.
	Failed func(ctx context.Context, operation string, err error) *api.Problem
}

// List handles GET /v1/run-summaries.
func (h *Handler) List(w http.ResponseWriter, r *http.Request, acct state.Account) {
	if h.Store == nil || h.Enabled == nil || !h.Enabled(acct) {
		api.WriteProblem(w, api.NewProblem(http.StatusNotFound, api.CodeNotFound, "Not found", "run summaries are not available for this account yet"))
		return
	}
	f, prob := filter(r)
	if prob != nil {
		api.WriteProblem(w, prob)
		return
	}
	limit := f.Limit
	f.Limit++ // one more says whether there is a next page
	f.KeepDays = api.RunSummaryKeepDays(acct.Plan)
	items, err := h.Store.RunSummaries(r.Context(), acct.ID, f)
	if err != nil {
		api.WriteProblem(w, h.Failed(r.Context(), "list summaries", err))
		return
	}
	out := api.RunSummaryList{Items: items}
	if len(items) > limit {
		out.Items = items[:limit]
		out.NextBefore = cursor(items[limit-1])
	}
	httpkit.WriteJSON(w, http.StatusOK, out)
}

func filter(r *http.Request) (agentstore.RunSummaryFilter, *api.Problem) {
	q := r.URL.Query()
	f := agentstore.RunSummaryFilter{Kind: q.Get("kind"), Name: q.Get("name"), Result: q.Get("result"), FailureReason: q.Get("failure_reason"),
		Limit: api.AgentListPageMax}
	for _, p := range []struct {
		name, value string
		allowed     []string
	}{{"kind", f.Kind, api.RunSummaryKinds}, {"result", f.Result, api.RunResults}, {"failure_reason", f.FailureReason, api.RunFailureReasons}} {
		if p.value != "" && !slices.Contains(p.allowed, p.value) {
			return f, api.ErrValidation(p.name + " must be one of " + strings.Join(p.allowed, ", "))
		}
	}
	if raw := q.Get("limit"); raw != "" {
		n, err := strconv.Atoi(raw)
		if err != nil || n < 1 || n > api.AgentListPageMax {
			return f, api.ErrValidation(fmt.Sprintf("limit must be between 1 and %d", api.AgentListPageMax))
		}
		f.Limit = n
	}
	if raw := q.Get("before"); raw != "" {
		at, id, ok := parseCursor(raw)
		if !ok {
			return f, api.ErrValidation("before must be the next_before of an earlier page")
		}
		f.BeforeEnded, f.BeforeID = at, id
	}
	return f, nil
}

// cursor names a row by its end, in the microseconds PostgreSQL keeps, and ID.
func cursor(s api.RunSummary) string {
	return strconv.FormatInt(s.EndedAt.UnixMicro(), 10) + "_" + s.ID
}

func parseCursor(raw string) (time.Time, string, bool) {
	micros, id, ok := strings.Cut(raw, "_")
	n, err := strconv.ParseInt(micros, 10, 64)
	if !ok || err != nil || n < 0 || n > 1<<52 {
		return time.Time{}, "", false
	}
	parsed, err := uuid.Parse(id)
	return time.UnixMicro(n), parsed.String(), err == nil
}
