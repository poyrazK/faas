package market

import (
	"context"
	"math/big"
	"net/http"
	"slices"
	"time"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/apid/customers"
	"github.com/onebox-faas/faas/pkg/apid/httpkit"
	"github.com/onebox-faas/faas/pkg/market"
	"github.com/onebox-faas/faas/pkg/state"
	marketstore "github.com/onebox-faas/faas/pkg/state/market"
)

// AppCost is what one app cost its account in a period, and how long it
// worked on requests from every caller.
type AppCost struct {
	Millicents, PlanFeeMillicents int64
	Busy                          time.Duration
}

// spend is what the publisher's apps cost in a period.
type spend struct {
	apps map[string]AppCost
	// aiByApp and aiByTag are AI gateway spend. aiByTag is empty when the
	// period's tags are no longer all kept.
	aiByApp, aiByTag map[string]int64
}

// AITag is the AI gateway usage tag (X-Gregale-AI-Tags) whose calls count as
// the named service's own cost.
func AITag(service string) string { return api.MarketAITagKey + "=" + service }

// Profit handles GET /v1/market/profit?month=YYYY-MM.
func (h *Handler) Profit(w http.ResponseWriter, r *http.Request, acct state.Account) {
	since, ok := h.month(w, r)
	if !ok {
		return
	}
	until := since.AddDate(0, 1, 0)
	services, err := h.Store.ServiceSales(r.Context(), acct.ID, since, until)
	if err != nil {
		h.problem(w, "services", err)
		return
	}
	out := api.MarketProfit{Month: since.Format("2006-01"), Services: make([]api.MarketServiceProfit, len(services)), TestMoney: true}
	// Sales are worth reading even when the costs cannot be read.
	costs := h.costs(r.Context(), acct, services, since, until)
	for i, s := range services {
		out.Services[i] = serviceProfit(s, costs[s.Name])
	}
	httpkit.WriteJSON(w, http.StatusOK, out)
}

// month reads ?month=YYYY-MM, by default the current UTC month.
func (h *Handler) month(w http.ResponseWriter, r *http.Request) (time.Time, bool) {
	raw := r.URL.Query().Get("month")
	if raw == "" {
		now := h.now().UTC()
		return time.Date(now.Year(), now.Month(), 1, 0, 0, 0, 0, time.UTC), true
	}
	at, err := time.Parse("2006-01", raw)
	if err != nil {
		api.WriteProblem(w, api.ErrValidation("month must be YYYY-MM"))
	}
	return at, err == nil
}

// costs prices the services for the period. It is empty when the costs are
// not known: a guess of zero would show a loss as a profit.
func (h *Handler) costs(ctx context.Context, acct state.Account, services []marketstore.ServiceSales, since, until time.Time) map[string]api.MarketServiceCosts {
	now := h.now().UTC()
	if h.AppCosts == nil || !since.Before(now) || since.Before(now.AddDate(0, 0, -api.OutboundAIUsageRetentionDays)) {
		return nil
	}
	var apps, tags []string
	for _, s := range services {
		if s.AppID != "" && !slices.Contains(apps, s.AppID) {
			apps = append(apps, s.AppID)
		}
		tags = append(tags, AITag(s.Name))
	}
	if len(apps) == 0 {
		return nil
	}
	end := until
	if now.Before(until) {
		end = now
	}
	in := spend{}
	var err error
	if in.apps, err = h.AppCosts(ctx, acct, apps, since, end); err != nil {
		h.Log.ErrorContext(ctx, "market: read app costs", "account", acct.ID, "err", err)
		return nil
	}
	if in.aiByApp, in.aiByTag, err = h.Store.AISpend(ctx, acct.ID, apps, tags, since, until); err != nil {
		h.Log.ErrorContext(ctx, "market: read AI spend", "account", acct.ID, "err", err)
		return nil
	}
	if since.Before(now.AddDate(0, 0, -api.OutboundAIUserUsageRetentionDays)) {
		in.aiByTag = nil
	}
	return serviceCosts(services, in)
}

// serviceCosts gives each service its part of its app's costs. The app's
// Gregale cost, and AI spend no service tagged, are split by the time the
// calls ran; what the app did for other callers stays out. AI spend with the
// service's own tag is exact.
func serviceCosts(services []marketstore.ServiceSales, in spend) map[string]api.MarketServiceCosts {
	byApp := map[string][]marketstore.ServiceSales{}
	for _, s := range services {
		if s.AppID != "" {
			byApp[s.AppID] = append(byApp[s.AppID], s)
		}
	}
	out := make(map[string]api.MarketServiceCosts, len(services))
	for app, sold := range byApp {
		cost, ai := in.apps[app], in.aiByApp[app]
		all, untagged := map[string]int64{}, map[string]int64{}
		var busy int64
		for _, s := range sold {
			ms := s.Busy.Milliseconds()
			all[s.Name], busy = ms, busy+ms
			if tagged := in.aiByTag[AITag(s.Name)]; tagged > 0 {
				ai -= tagged
			} else {
				untagged[s.Name] = ms
			}
		}
		// Service names are never empty: "" is the app's other work.
		others := max(0, cost.Busy.Milliseconds()-busy)
		all[""], untagged[""] = others, others
		gregale := customers.ShareByQuantity(cost.Millicents, all)
		fee := customers.ShareByQuantity(cost.PlanFeeMillicents, all)
		shared := customers.ShareByQuantity(ai, untagged)
		for _, s := range sold {
			c := api.MarketServiceCosts{GregaleMillicents: gregale[s.Name], PlanFeeMillicents: fee[s.Name],
				AIMillicents: shared[s.Name], AIBasis: api.MarketAIShared}
			if tagged := in.aiByTag[AITag(s.Name)]; tagged > 0 {
				c.AIMillicents, c.AIBasis = tagged, api.MarketAITagged
			}
			c.TotalMillicents = c.GregaleMillicents + c.AIMillicents
			c.FailedMillicents = part(c.TotalMillicents, s.FailedBusy.Milliseconds(), s.Busy.Milliseconds())
			out[s.Name] = c
		}
	}
	return out
}

func serviceProfit(s marketstore.ServiceSales, costs api.MarketServiceCosts) api.MarketServiceProfit {
	out := api.MarketServiceProfit{Name: s.Name, Kind: s.Kind, State: s.State, App: s.App, Price: api.MarketPrice(s.Price),
		Calls: s.Calls, Succeeded: s.Succeeded, Failed: s.Failed, Unmetered: s.Unmetered, Sold: s.Charged,
		SalesMillicents: s.Sales, RefundedMillicents: s.Refunded, FeesMillicents: s.Fees, EarnedMillicents: s.Earned}
	if s.Price.Model == market.PerUnit {
		out.Sold = s.Units
	}
	if costs.AIBasis == "" {
		return out
	}
	profit := s.Earned - costs.TotalMillicents
	out.Costs, out.ProfitMillicents = &costs, &profit
	if out.Sold > 0 {
		each := (costs.TotalMillicents + out.Sold - 1) / out.Sold
		out.CostEachMillicents = &each
	}
	return out
}

// part is total × some ÷ all, rounded down.
func part(total, some, all int64) int64 {
	if total <= 0 || some <= 0 || all <= 0 {
		return 0
	}
	v := new(big.Int).Mul(big.NewInt(total), big.NewInt(some))
	return v.Quo(v, big.NewInt(all)).Int64()
}
