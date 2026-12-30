// adr: 20261224104108 amendment 2

package market_test

import (
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/onebox-faas/faas/pkg/api"
	apidmarket "github.com/onebox-faas/faas/pkg/apid/market"
	"github.com/onebox-faas/faas/pkg/market"
	"github.com/onebox-faas/faas/pkg/state"
	marketstore "github.com/onebox-faas/faas/pkg/state/market"
)

const integration = "77777777-7777-7777-7777-777777777777"

// sell publishes a service of the seller's app and returns how to make a
// settled call that ran for a while.
func sell(t *testing.T, s *marketstore.Store, name string, price market.Price) func(at time.Time, ran time.Duration, res marketstore.Result) string {
	t.Helper()
	p, err := s.Publish(t.Context(), marketstore.Publication{AccountID: seller, App: "docs", Name: name, Kind: market.KindRoute,
		Content: []byte(`{}`), Price: price, FeeBasisPoints: 1500}, time.Now())
	if err != nil {
		t.Fatal(err)
	}
	if _, err := s.Subscribe(t.Context(), p.ListingID, buyer, org, "", 1_000_000); err != nil {
		t.Fatal(err)
	}
	return func(at time.Time, ran time.Duration, res marketstore.Result) string {
		t.Helper()
		terms, err := s.Terms(t.Context(), org, p.ListingID, at)
		if err != nil {
			t.Fatal(err)
		}
		id := uuid.NewString()
		if err := s.Reserve(t.Context(), id, terms, "", at, time.Hour); err != nil {
			t.Fatal(err)
		}
		if _, err := s.Settle(t.Context(), id, res, at.Add(ran)); err != nil {
			t.Fatal(err)
		}
		return id
	}
}

func readProfit(t *testing.T, h *apidmarket.Handler, month string) api.MarketProfit {
	t.Helper()
	return as[api.MarketProfit](t, func(w http.ResponseWriter, r *http.Request) {
		r.URL.RawQuery = "month=" + month
		h.Profit(w, r, state.Account{ID: seller})
	})
}

func as[T any](t *testing.T, serve http.HandlerFunc) T {
	t.Helper()
	var out T
	call(t, serve, "", http.StatusOK, &out)
	return out
}

func aiSpend(t *testing.T, pool *pgxpool.Pool) {
	t.Helper()
	for _, q := range []string{`CREATE TABLE outbound_integrations (id uuid PRIMARY KEY, account_id uuid NOT NULL);
		CREATE TABLE outbound_ai_usage_daily (integration_id uuid, usage_date date, caller text, cost_millicents bigint);
		CREATE TABLE outbound_ai_tag_usage_daily (integration_id uuid, usage_date date, tag text, cost_millicents bigint);
		INSERT INTO outbound_integrations VALUES ('` + integration + `','` + seller + `'),('` + buyer + `','` + buyer + `');
		INSERT INTO outbound_ai_usage_daily SELECT '` + integration + `','2026-12-02',id::text,500 FROM apps;
		INSERT INTO outbound_ai_usage_daily SELECT '` + integration + `','2026-12-03',id::text,400 FROM apps;
		INSERT INTO outbound_ai_usage_daily SELECT '` + integration + `','2026-11-30',id::text,9999 FROM apps;
		INSERT INTO outbound_ai_tag_usage_daily VALUES ('` + integration + `','2026-12-02','market-service=extract',300),
		('` + integration + `','2027-01-01','market-service=extract',9999),('` + buyer + `','2026-12-02','market-service=extract',9999)`} {
		if _, err := pool.Exec(t.Context(), q); err != nil {
			t.Fatal(err)
		}
	}
}

func TestProfit(t *testing.T) {
	h, pool := newHandlerDB(t)
	now := time.Date(2026, 12, 20, 0, 0, 0, 0, time.UTC)
	h.Now = func() time.Time { return now }
	aiSpend(t, pool)
	ctx := t.Context()
	if _, err := h.Store.CreatePublisher(ctx, seller, "acme", "Acme"); err != nil {
		t.Fatal(err)
	}
	if _, err := h.Store.GrantCredit(ctx, uuid.NewString(), buyer, "", "test", 1_000_000); err != nil {
		t.Fatal(err)
	}
	summary := sell(t, h.Store, "summary", market.Price{Model: market.PerCall, Millicents: 2000})
	extract := sell(t, h.Store, "extract", market.Price{Model: market.PerUnit, Unit: "page", Millicents: 100, MaxUnitsPerCall: 50})
	at := time.Date(2026, 12, 5, 0, 0, 0, 0, time.UTC)
	ok := marketstore.Result{Outcome: market.Succeeded}
	summary(at, 10*time.Second, ok)
	refunded := summary(at, 10*time.Second, ok)
	summary(at, 20*time.Second, marketstore.Result{Outcome: market.Failed})
	summary(at.AddDate(0, -1, 0), 50*time.Second, ok) // last month's
	extract(at, 20*time.Second, marketstore.Result{Outcome: market.Succeeded, Units: 7, Metered: true})
	extract(at, 0, ok) // reported no pages
	if _, err := h.Store.Refund(ctx, seller, refunded, "", "bad answer"); err != nil {
		t.Fatal(err)
	}
	// The ledger is append-only and stamps rows with the database's clock.
	if _, err := pool.Exec(ctx, `ALTER TABLE market_ledger_entries DISABLE TRIGGER USER; UPDATE market_ledger_entries e SET created_at=c.created_at FROM market_calls c WHERE c.id=e.call_id`); err != nil {
		t.Fatal(err)
	}

	got := readProfit(t, h, "2026-12")
	if len(got.Services) != 2 || got.Services[1].Costs != nil || got.Services[1].ProfitMillicents != nil || got.Services[1].EarnedMillicents != 1700 {
		t.Fatalf("without costs: %+v", got)
	}
	// The services ran 60 of the app's 100 seconds.
	h.AppCosts = func(_ context.Context, _ state.Account, apps []string, start, end time.Time) (map[string]apidmarket.AppCost, error) {
		if len(apps) != 1 || !start.Equal(at.AddDate(0, 0, -4)) || !end.Equal(now) {
			t.Errorf("costs of %v from %s to %s", apps, start, end)
		}
		return map[string]apidmarket.AppCost{apps[0]: {Millicents: 1000, PlanFeeMillicents: 100, Busy: 100 * time.Second}}, nil
	}
	got = readProfit(t, h, "2026-12")
	x, s := got.Services[0], got.Services[1]
	if x.Calls != 2 || x.Unmetered != 1 || x.Sold != 7 || x.SalesMillicents != 700 || x.EarnedMillicents != 595 ||
		*x.Costs != (api.MarketServiceCosts{TotalMillicents: 500, GregaleMillicents: 200, PlanFeeMillicents: 20, AIMillicents: 300, AIBasis: api.MarketAITagged}) ||
		*x.ProfitMillicents != 95 || *x.CostEachMillicents != 72 {
		t.Fatalf("extract: %+v %+v", x, x.Costs)
	}
	// The other 600 of AI spend is split over 80 seconds.
	if s.Calls != 3 || s.Succeeded != 2 || s.Failed != 1 || s.Sold != 1 || s.SalesMillicents != 2000 || s.RefundedMillicents != 2000 || s.FeesMillicents != 300 ||
		*s.Costs != (api.MarketServiceCosts{TotalMillicents: 700, GregaleMillicents: 400, PlanFeeMillicents: 40, AIMillicents: 300, AIBasis: api.MarketAIShared, FailedMillicents: 350}) ||
		*s.ProfitMillicents != 1000 || *s.CostEachMillicents != 700 {
		t.Fatalf("summary: %+v %+v", s, s.Costs)
	}

	// Tags are kept 31 days. Later their spend is split like the rest.
	now = time.Date(2027, 1, 15, 0, 0, 0, 0, time.UTC)
	h.AppCosts = func(_ context.Context, _ state.Account, apps []string, _, end time.Time) (map[string]apidmarket.AppCost, error) {
		if !end.Equal(time.Date(2027, 1, 1, 0, 0, 0, 0, time.UTC)) {
			t.Errorf("a past month ends at %s", end)
		}
		return map[string]apidmarket.AppCost{apps[0]: {}}, nil // less traffic than the calls ran
	}
	if got = readProfit(t, h, "2026-12"); got.Services[0].Costs.AIMillicents != 300 || got.Services[0].Costs.AIBasis != api.MarketAIShared || got.Services[1].Costs.AIMillicents != 600 {
		t.Fatalf("old tags: %+v %+v", got.Services[0].Costs, got.Services[1].Costs)
	}
	now = time.Date(2027, 3, 15, 0, 0, 0, 0, time.UTC)
	if got = readProfit(t, h, "2026-12"); got.Services[0].Costs != nil || got.Services[0].SalesMillicents != 700 {
		t.Fatalf("AI spend that is no longer kept: %+v", got.Services[0])
	}
	now = at
	h.AppCosts = func(context.Context, state.Account, []string, time.Time, time.Time) (map[string]apidmarket.AppCost, error) {
		return nil, errors.New("down")
	}
	if got = readProfit(t, h, "2026-12"); got.Services[0].Costs != nil || got.Services[0].ProfitMillicents != nil {
		t.Fatalf("unread costs: %+v", got.Services[0])
	}
	w := httptest.NewRecorder()
	h.Profit(w, httptest.NewRequestWithContext(ctx, http.MethodGet, "/?month=12", nil), state.Account{ID: seller})
	if w.Code != http.StatusBadRequest && w.Code != http.StatusUnprocessableEntity {
		t.Fatalf("a bad month: %d", w.Code)
	}
}
