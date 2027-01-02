package agentoffers

import (
	"cmp"
	"context"
	"net/http"
	"slices"
	"time"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/apid/httpkit"
	"github.com/onebox-faas/faas/pkg/state"
	agentstore "github.com/onebox-faas/faas/pkg/state/agents"
)

// What sold agents earn (ADR-20270102120000).

// EarningStore sums sold runs.
type EarningStore interface {
	AgentEarnings(ctx context.Context, accountID, agent string, since, until time.Time) ([]agentstore.Earnings, error)
}

// ListEarnings handles GET /v1/agent-earnings?month=YYYY-MM.
func (s *Service) ListEarnings(w http.ResponseWriter, r *http.Request, acct state.Account) {
	store, ok := s.offers(w, acct)
	if !ok {
		return
	}
	month, prob := utcMonth(r.URL.Query().Get("month"), time.Now())
	if prob != nil {
		api.WriteProblem(w, prob)
		return
	}
	ctx := r.Context()
	rows, err := store.AgentEarnings(ctx, acct.ID, "", month, month.AddDate(0, 1, 0))
	if err != nil {
		s.fail(w, acct, "agent_earnings.list", err)
		return
	}
	offers, err := store.Offers(ctx, acct.ID)
	if err != nil {
		s.fail(w, acct, "agent_earnings.list", err)
		return
	}
	ratings, err := s.earningRatings(ctx, store, acct, "")
	if err != nil {
		s.fail(w, acct, "agent_earnings.list", err)
		return
	}
	// An offer that nobody used is worth seeing too.
	for _, o := range offers {
		if !slices.ContainsFunc(rows, func(e agentstore.Earnings) bool { return !e.Deleted && e.AgentName == o.AgentName }) {
			rows = append(rows, agentstore.Earnings{AgentName: o.AgentName})
		}
	}
	slices.SortFunc(rows, func(a, b agentstore.Earnings) int {
		return cmp.Or(cmp.Compare(b.RevenueMillicents, a.RevenueMillicents), cmp.Compare(a.AgentName, b.AgentName), cmp.Compare(a.AgentID, b.AgentID))
	})
	out := api.AgentEarningsList{Currency: api.BillingCurrency, Month: month.Format("2006-01"), Total: earningSums(addEarnings(rows)),
		Items: make([]api.AgentEarnings, 0, len(rows))}
	for _, e := range rows {
		out.Items = append(out.Items, agentEarnings(e, ratings))
	}
	httpkit.WriteJSON(w, http.StatusOK, out)
}

// GetEarnings handles GET /v1/agent-offers/{agent}/earnings?month=YYYY-MM.
func (s *Service) GetEarnings(w http.ResponseWriter, r *http.Request, acct state.Account) {
	store, ok := s.offers(w, acct)
	if !ok {
		return
	}
	month, prob := utcMonth(r.URL.Query().Get("month"), time.Now())
	if prob != nil {
		api.WriteProblem(w, prob)
		return
	}
	ctx, agent := r.Context(), r.PathValue("agent")
	rows, err := store.AgentEarnings(ctx, acct.ID, agent, month, month.AddDate(0, 1, 0))
	if err == nil && len(rows) == 0 {
		// No sold run in the month: an empty report only for an offered agent.
		_, err = store.Offer(ctx, acct.ID, agent)
	}
	if err != nil {
		s.fail(w, acct, "agent_earnings.get", err)
		return
	}
	ratings, err := s.earningRatings(ctx, store, acct, agent)
	if err != nil {
		s.fail(w, acct, "agent_earnings.get", err)
		return
	}
	sum := addEarnings(rows)
	sum.AgentName = agent
	out := api.AgentEarningsReport{Currency: api.BillingCurrency, Month: month.Format("2006-01"), AgentEarnings: agentEarnings(sum, ratings),
		Items: make([]api.AgentCustomerEarnings, 0, len(rows))}
	for _, e := range rows {
		out.Items = append(out.Items, api.AgentCustomerEarnings{TenantID: e.TenantID, Customer: e.TenantName, AgentEarningsSums: earningSums(e)})
	}
	slices.SortFunc(out.Items, func(a, b api.AgentCustomerEarnings) int {
		return cmp.Or(cmp.Compare(a.MarginMillicents, b.MarginMillicents), cmp.Compare(a.TenantID, b.TenantID))
	})
	out.Items = out.Items[:min(len(out.Items), api.AgentEarningsCustomersMax)]
	httpkit.WriteJSON(w, http.StatusOK, out)
}

// earningRatings are the ratings by agent, none while ratings are off.
func (s *Service) earningRatings(ctx context.Context, store Store, acct state.Account, agent string) (map[string]agentstore.RatingSummary, error) {
	if !s.Host.RatingsOn(acct) {
		return nil, nil
	}
	return store.RatingSummaries(ctx, acct.ID, agent)
}

func agentEarnings(e agentstore.Earnings, ratings map[string]agentstore.RatingSummary) api.AgentEarnings {
	out := api.AgentEarnings{Agent: e.AgentName, Deleted: e.Deleted, Customers: e.Customers, AgentEarningsSums: earningSums(e)}
	if !e.Deleted {
		out.Rating = ratingSummary(ratings[e.AgentName], 1)
	}
	return out
}

func addEarnings(rows []agentstore.Earnings) agentstore.Earnings {
	var sum agentstore.Earnings
	for _, e := range rows {
		sum.Runs += e.Runs
		sum.Customers += e.Customers
		sum.Succeeded += e.Succeeded
		sum.Charged += e.Charged
		sum.Trial += e.Trial
		sum.Included += e.Included
		sum.Pending += e.Pending
		sum.RevenueMillicents += e.RevenueMillicents
		sum.WaivedMillicents += e.WaivedMillicents
		sum.AICostMillicents += e.AICostMillicents
		sum.BillableMBMS += e.BillableMBMS
	}
	return sum
}

func earningSums(e agentstore.Earnings) api.AgentEarningsSums {
	compute := api.AgentRunComputeCostMillicents(e.BillableMBMS)
	return api.AgentEarningsSums{Runs: e.Runs, Succeeded: e.Succeeded, ChargedRuns: e.Charged, TrialRuns: e.Trial, IncludedRuns: e.Included,
		PendingRuns: e.Pending, RevenueMillicents: e.RevenueMillicents, WaivedMillicents: e.WaivedMillicents, AICostMillicents: e.AICostMillicents,
		ComputeCostMillicents: compute, MarginMillicents: e.RevenueMillicents - e.AICostMillicents - compute}
}
