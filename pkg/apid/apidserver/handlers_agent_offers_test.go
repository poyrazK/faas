package apidserver_test

// adr: 20261222164500 — a sold run reaches one finalized statement at most:
// a waiver takes it off an open draft, and grants credit once billed.

import (
	"encoding/json"
	"net/http"
	"testing"
	"time"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/apid/apidserver"
	"github.com/onebox-faas/faas/pkg/state"
	"github.com/onebox-faas/faas/pkg/state/agents"
)

func TestAgentChargesOnStatements(t *testing.T) {
	e := apidserver.SetupPGHandler(t, api.PlanPro)
	e.ConfigureAgentsForTest(t)
	ctx := t.Context()
	pool, account := (*e.Pool()), (*e.Acct()).ID
	store, runs := state.NewPgStore(pool), agents.New(pool)
	do := func(method, path string, body any, want int, out any) {
		t.Helper()
		rec := e.Do(t, method, path, body, nil)
		if rec.Code != want {
			t.Fatalf("%s %s = %d %s, want %d", method, path, rec.Code, rec.Body, want)
		}
		if out != nil {
			if err := json.Unmarshal(rec.Body.Bytes(), out); err != nil {
				t.Fatal(err)
			}
		}
	}
	tenant, _, err := store.CreatePlatformTenant(ctx, account, "acme", "Acme", 250)
	if err != nil {
		t.Fatal(err)
	}
	if _, _, err := runs.CreateAgent(ctx, account, "triage", "", agents.VersionSpec{Harness: agents.Harness{Preset: "codex"},
		PromptTemplate: "go", TimeoutSec: 60}, 5); err != nil {
		t.Fatal(err)
	}
	price := int64(50_000)
	var offer api.AgentOffer
	do(http.MethodPut, "/v1/agent-offers/triage", api.AgentOfferRequest{Title: "Triage",
		Pricing: api.AgentOfferPricing{Model: api.AgentPricingPerRun, PriceMillicents: &price}}, http.StatusOK, &offer)
	if offer.Agent != "triage" || offer.Revision != 1 || *offer.Pricing.PriceMillicents != price {
		t.Fatalf("offer = %+v", offer)
	}

	now := time.Now().UTC()
	start := time.Date(now.Year(), now.Month(), 1, 0, 0, 0, 0, time.UTC).AddDate(0, -1, 0)
	end := start.AddDate(0, 1, 0)
	sell := func() string { // one succeeded, charged run
		t.Helper()
		run, _, err := runs.AdmitRun(ctx, agents.Admission{AccountID: account, Agent: "triage", TenantID: tenant.ID, Trigger: "api",
			Limits: agents.AdmitLimits{RunsPerDay: 100, QueuedMax: 100, TimeoutMaxSec: 3600, RAMMBMax: 4096}})
		if err != nil {
			t.Fatal(err)
		}
		if _, err := pool.Exec(ctx, `UPDATE agent_runs SET state = 'succeeded', finished_at = $2 WHERE id = $1`, run.ID, start.Add(time.Hour)); err != nil {
			t.Fatal(err)
		}
		if n, err := store.ChargeFinishedAgentRuns(ctx, 10); err != nil || n != 1 {
			t.Fatalf("charged %d, %v", n, err)
		}
		return run.ID
	}
	base := "/v1/account/platform-tenants/" + tenant.ID
	statements := base + "/usage-statements"
	period := api.CreateAPIConsumerUsageStatementRequest{PeriodStart: &start, PeriodEnd: &end}
	draft := func(status int, units, amount int64) (out api.PlatformTenantStatementResponse) {
		t.Helper()
		do(http.MethodPost, statements, period, status, &out)
		if out.BillableUnits != units || out.AmountMillicents != amount || out.Currency != "USD" || len(out.Lines) != 1 ||
			out.Lines[0].AgentID == "" || out.Lines[0].AgentOfferRevision != 1 {
			t.Fatalf("statement = %+v, want %d runs for %d", out, units, amount)
		}
		return out
	}
	waive := func(run string) (out api.AgentRunCharge) {
		t.Helper()
		do(http.MethodPost, base+"/agent-charges/"+run+"/waive", api.WaiveAgentRunChargeRequest{Reason: "bad answer"}, http.StatusOK, &out)
		return out
	}

	first, second := sell(), sell()
	old := draft(http.StatusCreated, 2, 100_000)
	// Waiving a run on an open draft takes the draft back; it can no longer
	// be finalized, and the next one bills only what is left.
	if got := waive(first); got.Waiver == nil || got.Waiver.CreditGrantID != "" {
		t.Fatalf("waived before billing = %+v", got)
	}
	do(http.MethodPost, statements+"/"+old.ID+"/finalize", struct{}{}, http.StatusConflict, nil)
	billed := draft(http.StatusCreated, 1, 50_000)
	do(http.MethodPost, statements+"/"+billed.ID+"/finalize", struct{}{}, http.StatusOK, nil)

	// A finalized run is not billed again.
	if again := draft(http.StatusOK, 1, 50_000); again.ID != billed.ID {
		t.Fatalf("drafted again = %+v", again)
	}
	var charges api.AgentRunChargeList
	do(http.MethodGet, base+"/agent-charges?month="+start.Format("2006-01"), nil, http.StatusOK, &charges)
	if len(charges.Items) != 2 {
		t.Fatalf("charges = %+v", charges)
	}
	for _, c := range charges.Items {
		if (c.RunID == second) != (c.StatementID == billed.ID) || (c.RunID == first) != (c.Waiver != nil) {
			t.Errorf("charge = %+v", c)
		}
	}

	// Waiving it now leaves the statement and grants credit for the amount.
	got := waive(second)
	grants, err := store.ListPlatformTenantCreditGrants(ctx, account, tenant.ID)
	if err != nil || len(grants) != 1 || grants[0].AmountMillicents != 50_000 || got.Waiver == nil || got.Waiver.CreditGrantID != grants[0].ID {
		t.Fatalf("credit = %+v, waiver %+v, %v", grants, got.Waiver, err)
	}
	waive(second)
	if grants, err = store.ListPlatformTenantCreditGrants(ctx, account, tenant.ID); err != nil || len(grants) != 1 {
		t.Fatalf("a repeated waiver granted again: %+v, %v", grants, err)
	}
	do(http.MethodPost, statements+"/"+billed.ID+"/finalize", struct{}{}, http.StatusOK, nil)

	// A late run bills alone on the next revision. Waived there, the period
	// falls back to its finalized statement.
	late := sell()
	if next := draft(http.StatusCreated, 1, 50_000); next.Revision <= billed.Revision {
		t.Fatalf("late revision = %+v", next)
	}
	waive(late)
	if back := draft(http.StatusOK, 1, 50_000); back.ID != billed.ID {
		t.Fatalf("after waiving the late run = %+v, want %s", back, billed.ID)
	}
}
