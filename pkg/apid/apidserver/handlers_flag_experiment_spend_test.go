package apidserver_test

import (
	"context"
	"encoding/json"
	"net/http"
	"testing"
	"time"

	"github.com/google/uuid"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/apid/apidserver"
	"github.com/onebox-faas/faas/pkg/flags"
	"github.com/onebox-faas/faas/pkg/platformflags"
	"github.com/onebox-faas/faas/pkg/state"
)

// ADR-20261215190241 §1–3: a reconciler pass folds each exposed customer's
// AI gateway use from the project's apps, from its first exposure on, and
// the results list each variant's AI cost and issue events per exposed
// customer, control first, with the change against control. Use before
// exposure, from an app outside the project, and in minutes the pass has
// not reached yet are left out.
func TestFlagExperimentResultsReportAISpendPerVariant(t *testing.T) {
	f := newFlagExperimentTestEnv(t)
	ctx := context.Background()
	acct := (*f.e.Acct()).ID
	app, err := f.mem.CreateApp(ctx, state.App{AccountID: acct, ProjectID: f.scope.ProjectID, Slug: "shop-web", WorkloadName: "web",
		Type: state.AppTypeApp, Status: state.AppActive, RAMMB: 512})
	if err != nil {
		t.Fatal(err)
	}
	other, err := f.mem.CreateApp(ctx, state.App{AccountID: acct, Slug: "standalone", Type: state.AppTypeApp, Status: state.AppActive, RAMMB: 512})
	if err != nil {
		t.Fatal(err)
	}
	x := f.create(t, api.FlagExperimentCreateRequest{Key: "spend", Flag: "checkout", RuleID: "weighted", Control: "legacy",
		MetricEvent: "order_completed", Start: true})
	start := x.StartedAt.UTC().Truncate(time.Minute)
	minute := func(appID string, at time.Duration, tokens, cost int64) state.PlatformTenantAIUsageMinute {
		return state.PlatformTenantAIUsageMinute{AppID: appID, IntegrationID: uuid.NewString(), WindowStart: start.Add(at), Tokens: tokens, CostMillicents: cost}
	}
	// Two legacy customers and two new ones; new customers cost twice as much.
	legacy1, legacy2, new1, new2 := uuid.NewString(), uuid.NewString(), uuid.NewString(), uuid.NewString()
	for _, c := range []struct {
		id, variant string
		cost        int64
	}{{legacy1, "legacy", 100}, {legacy2, "legacy", 0}, {new1, "new", 200}, {new2, "new", 0}} {
		f.mem.SeedFlagExperimentUnitForTest(x.ID, c.id, c.variant, start.Add(10*time.Minute), 1, 0, 0, 0, 10)
		if c.cost > 0 {
			f.mem.SeedPlatformTenantAIUsage(acct, c.id, minute(app.ID, 20*time.Minute, 50, c.cost))
			// Before exposure, from another app and after the folded range.
			f.mem.SeedPlatformTenantAIUsage(acct, c.id, minute(app.ID, 5*time.Minute, 50, 1_000))
			f.mem.SeedPlatformTenantAIUsage(acct, c.id, minute(other.ID, 20*time.Minute, 50, 1_000))
			f.mem.SeedPlatformTenantAIUsage(acct, c.id, minute(app.ID, 58*time.Minute, 50, 1_000))
		}
	}
	f.mem.SeedFlagExperimentUnitIssuesForTest(x.ID, new1, 3, 1)

	// MemStore keeps no request telemetry, so the test moves the telemetry
	// cursor; the fold stops there, five minutes short of the pass.
	if err := f.mem.SaveFlagExperimentProgress(ctx, x.ID, start.Add(55*time.Minute), nil, nil); err != nil {
		t.Fatal(err)
	}
	apidserver.RunFlagExperimentPass(*f.e.S(), start.Add(time.Hour))

	code, body := f.do(t, http.MethodGet, f.base+"/spend/results", nil)
	var res api.FlagExperimentResults
	if err := json.Unmarshal([]byte(body), &res); code != http.StatusOK || err != nil {
		t.Fatalf("results = %d %s", code, body)
	}
	if len(res.Spend) != 2 || res.Spend[0].Variant != "legacy" || res.Spend[1].Variant != "new" {
		t.Fatalf("spend = %+v; want legacy (control) then new", res.Spend)
	}
	if res.SpendThrough == nil || !res.SpendThrough.Equal(start.Add(55*time.Minute)) {
		t.Fatalf("spend_through = %v; want the telemetry cursor, 55 minutes after the start", res.SpendThrough)
	}
	legacy, fresh := res.Spend[0], res.Spend[1]
	if legacy.Exposed != 2 || legacy.AI.CostMillicents != 100 || legacy.AI.MeanCostMillicents != 50 || legacy.AI.Tokens != 50 ||
		legacy.AI.CustomersWithAI != 1 || legacy.AI.ChangeVsControl != nil {
		t.Errorf("legacy = %+v; want 100 millicents over 2 customers, no change", legacy.AI)
	}
	if fresh.AI.CostMillicents != 200 || fresh.AI.MeanCostMillicents != 100 || fresh.AI.ChangeVsControl == nil || *fresh.AI.ChangeVsControl != 1 {
		t.Errorf("new = %+v; want 200 millicents, 100 per customer, +100%%", fresh.AI)
	}
	if fresh.Issues.Events != 3 || fresh.Issues.IssueDays != 1 || fresh.Issues.CustomersWithIssues != 1 || fresh.Issues.EventsPerCustomer != 1.5 ||
		fresh.Issues.ChangeVsControl != nil {
		t.Errorf("new issues = %+v; want 3 events over 2 customers and no change while control has none", fresh.Issues)
	}

	// A second pass over the same range adds nothing.
	apidserver.RunFlagExperimentPass(*f.e.S(), start.Add(time.Hour))
	code, body = f.do(t, http.MethodGet, f.base+"/spend/results", nil)
	if err := json.Unmarshal([]byte(body), &res); code != http.StatusOK || err != nil || res.Spend[1].AI.CostMillicents != 200 {
		t.Fatalf("results after a second pass = %d %s; want the fold not repeated", code, body)
	}
}

// ADR-20261215190241 §1: subject-unit experiments have no AI or issue
// attribution, so their results carry no spend.
func TestFlagExperimentSubjectResultsOmitSpend(t *testing.T) {
	f := newFlagExperimentTestEnv(t)
	(*f.e.S()).EnablePlatformFlagForAll(platformflags.ProductAnalytics)
	everyone := 10000
	customer, _, err := f.mem.CreatePlatformTenant(context.Background(), f.scope.AccountID, "subject-customer", "Subject Customer", 100)
	if err != nil {
		t.Fatal(err)
	}
	cur, err := f.mem.GetFeatureFlags(context.Background(), f.scope, 0)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := f.mem.UpdateFeatureFlags(context.Background(), state.FeatureFlagUpdate{Scope: f.scope, Actor: f.scope.AccountID, ExpectedVersion: cur.Version,
		Config: flags.Config{Groups: map[string][]string{}, Flags: []flags.Flag{
			{Key: "checkout", Type: "variant", Enabled: true, Default: "legacy", Variants: []flags.FlagVariant{{Key: "legacy", Weight: 5000}, {Key: "new", Weight: 5000}},
				Rules: []flags.Rule{{ID: "weighted", Customers: []string{customer.ID}, RolloutUnit: "subject", Rollout: &everyone}}},
		}},
	}); err != nil {
		t.Fatal(err)
	}
	f.create(t, api.FlagExperimentCreateRequest{Key: "subjects", Flag: "checkout", RuleID: "weighted", Control: "legacy",
		MetricEvent: "order_completed", Unit: "subject"})
	code, body := f.do(t, http.MethodGet, f.base+"/subjects/results", nil)
	var res api.FlagExperimentResults
	if err := json.Unmarshal([]byte(body), &res); code != http.StatusOK || err != nil {
		t.Fatalf("results = %d %s", code, body)
	}
	if res.Spend != nil || res.SpendThrough != nil {
		t.Fatalf("subject results carry spend %+v", res.Spend)
	}
}

// ADR-20261215190241 §4, §6: ai_cost is refused while its platform flag is
// off and with a metric event; on, it compares the mean AI cost per exposed
// customer, lower is better, and the pass fills each unit's CUPED
// pre-period from AI usage.
func TestFlagExperimentAICostMetric(t *testing.T) {
	f := newFlagExperimentTestEnv(t)
	req := api.FlagExperimentCreateRequest{Key: "cheaper", Flag: "checkout", RuleID: "weighted", Control: "legacy", MetricKind: flags.ExperimentMetricAICost, Start: true}
	if code, body := f.do(t, http.MethodPost, f.base, req); code != http.StatusUnprocessableEntity {
		t.Fatalf("create with the flag off = %d %s; want 422", code, body)
	}
	(*f.e.S()).EnablePlatformFlagForAll(platformflags.FlagExperimentAICost)
	withEvent := req
	withEvent.MetricEvent = "order_completed"
	if code, body := f.do(t, http.MethodPost, f.base, withEvent); code != http.StatusUnprocessableEntity {
		t.Fatalf("create with a metric event = %d %s; want 422", code, body)
	}
	x := f.create(t, req)
	if x.MetricEvent != flags.ExperimentMetricAICostEvent || x.MetricKind != flags.ExperimentMetricAICost {
		t.Fatalf("experiment = %s %s; want ai_cost on %s", x.MetricKind, x.MetricEvent, flags.ExperimentMetricAICostEvent)
	}
	now := time.Now()
	for i := 0; i < 150; i++ {
		legacy, fresh := uuid.NewString(), uuid.NewString()
		f.mem.SeedFlagExperimentUnitForTest(x.ID, legacy, "legacy", now, 20, 0, 0, 0, 100)
		f.mem.SeedFlagExperimentUnitForTest(x.ID, fresh, "new", now, 20, 0, 0, 0, 100)
		f.mem.SeedFlagExperimentUnitAICostForTest(x.ID, legacy, int64(1000+10*(i%7)))
		f.mem.SeedFlagExperimentUnitAICostForTest(x.ID, fresh, int64(500+10*(i%7)))
	}
	apidserver.RunFlagExperimentPass(*f.e.S(), now)

	code, body := f.do(t, http.MethodGet, f.base+"/cheaper/results", nil)
	var res api.FlagExperimentResults
	if err := json.Unmarshal([]byte(body), &res); code != http.StatusOK || err != nil {
		t.Fatalf("results = %d %s", code, body)
	}
	if res.Control.Rate < 1000 || res.Control.Rate > 1060 || len(res.Variants) != 1 || res.Variants[0].Rate > 560 {
		t.Fatalf("means = control %v, %+v; want mean millicents per customer", res.Control.Rate, res.Variants)
	}
	if res.Recommendation.Action != flags.RecommendShipVariant || res.Recommendation.Variant != "new" {
		t.Fatalf("recommendation = %+v; want ship the cheaper variant", res.Recommendation)
	}
	if res.Cuped.Reason == flags.CupedPending {
		t.Fatalf("cuped = %+v; want the pass to fill every pre-period", res.Cuped)
	}
}

// ADR-20261215190241 §5: the opt-in AI cost guardrail is refused while its
// platform flag is off or out of bounds; on, a variant clearly dearer than
// control by more than the tolerance sends every customer to control and
// stops the experiment.
func TestFlagExperimentAICostGuardrailRollsBack(t *testing.T) {
	f := newFlagExperimentTestEnv(t)
	tol := 0.2
	req := api.FlagExperimentCreateRequest{Key: "guarded-cost", Flag: "checkout", RuleID: "weighted", Control: "legacy", MetricEvent: "order_completed",
		Start: true, Guardrails: &api.FlagExperimentGuardrailsRequest{AICost: &api.FlagExperimentGuardrailRequest{MaxIncrease: &tol}}}
	if code, body := f.do(t, http.MethodPost, f.base, req); code != http.StatusUnprocessableEntity {
		t.Fatalf("create with the flag off = %d %s; want 422", code, body)
	}
	(*f.e.S()).EnablePlatformFlagForAll(platformflags.FlagExperimentAICost)
	tiny := 0.01
	bad := req
	bad.Guardrails = &api.FlagExperimentGuardrailsRequest{AICost: &api.FlagExperimentGuardrailRequest{MaxIncrease: &tiny}}
	if code, body := f.do(t, http.MethodPost, f.base, bad); code != http.StatusUnprocessableEntity {
		t.Fatalf("create with a 1%% tolerance = %d %s; want 422", code, body)
	}
	x := f.create(t, req)
	if !x.Guardrails.AICostOn() || x.Guardrails.AICost.MaxIncrease != tol {
		t.Fatalf("guardrails = %+v; want the AI cost guardrail at 20%%", x.Guardrails)
	}
	now := time.Now()
	for i := 0; i < 150; i++ {
		legacy, fresh := uuid.NewString(), uuid.NewString()
		f.mem.SeedFlagExperimentUnitForTest(x.ID, legacy, "legacy", now, 20, 0, 0, 0, 100)
		f.mem.SeedFlagExperimentUnitForTest(x.ID, fresh, "new", now, 20, 0, 0, 0, 100)
		f.mem.SeedFlagExperimentUnitAICostForTest(x.ID, legacy, int64(1000+10*(i%7)))
		f.mem.SeedFlagExperimentUnitAICostForTest(x.ID, fresh, int64(2000+10*(i%7)))
	}

	apidserver.RunFlagExperimentPass(*f.e.S(), now)

	if got := f.ruleValue(t); got != "legacy" {
		t.Fatalf("rule value after breach = %v; want legacy for everyone", got)
	}
	code, body := f.do(t, http.MethodGet, f.base+"/guarded-cost/results", nil)
	var res api.FlagExperimentResults
	if err := json.Unmarshal([]byte(body), &res); code != http.StatusOK || err != nil {
		t.Fatalf("results = %d %s", code, body)
	}
	if res.Experiment.Status != flags.ExperimentStopped || res.Experiment.StopReason != flags.StopGuardrailBreach ||
		res.Experiment.Breach["guardrail"] != flags.GuardrailAICost {
		t.Fatalf("experiment = %+v; want stopped by the AI cost guardrail", res.Experiment)
	}
	if a := res.Experiment.Guardrails.AICost; a == nil || !a.Enabled || a.MaxIncrease != tol {
		t.Fatalf("guardrail settings = %+v; want ai_cost on at 20%%", res.Experiment.Guardrails)
	}
}
