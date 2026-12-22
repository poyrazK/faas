package state_test

import (
	"context"
	"encoding/json"
	"slices"
	"testing"
	"time"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/state"
)

func TestAnalyticsCohortEventsMem(t *testing.T) {
	analyticsCohortEvents(t, state.NewMemStore(), context.Background())
}

func TestAnalyticsCohortEventsPG(t *testing.T) {
	s, ctx := pgStore(t)
	analyticsCohortEvents(t, s, ctx)
}

// ADR-20261218100941: a cohort with events on publishes gregale.analytics
// cohort.entered / cohort.left from its refreshes; the first computation is
// a silent baseline, and a cohort with events off publishes nothing.
func analyticsCohortEvents(t *testing.T, st state.Store, ctx context.Context) {
	acct, err := st.CreateAccount(ctx, "cohort-events@example.com", api.PlanPro)
	if err != nil {
		t.Fatal(err)
	}
	project, err := st.CreateProject(ctx, state.Project{AccountID: acct.ID, Slug: "cohort-events", ProductionBranch: "main", ScanSource: state.ProjectScanSourceCompose})
	if err != nil {
		t.Fatal(err)
	}
	env, err := st.ProjectEnvironmentBySlug(ctx, acct.ID, project.ID, "production")
	if err != nil {
		t.Fatal(err)
	}
	app, err := st.CreateApp(ctx, state.App{AccountID: acct.ID, Slug: "cohort-events", Type: state.AppTypeApp, RAMMB: 512, MaxConcurrency: 1, IdleTimeoutS: 60})
	if err != nil {
		t.Fatal(err)
	}
	tenants := st.(state.PlatformTenantStore)
	var ids []string
	for _, ref := range []string{"a", "b", "c"} {
		tenant, _, err := tenants.CreatePlatformTenant(ctx, acct.ID, ref, ref, 100)
		if err != nil {
			t.Fatal(err)
		}
		ids = append(ids, tenant.ID)
	}
	if _, _, err = st.(state.EventSubscriptionStore).UpsertEventSubscription(ctx, acct.ID, app.ID, api.AnalyticsEventSource, "cohort.*", json.RawMessage(`{}`)); err != nil {
		t.Fatal(err)
	}
	cohorts := st.(state.AnalyticsCohortStore)
	def := state.AnalyticsCohortDefinition{Kind: state.CohortDid, Event: "order_completed", WithinDays: 7}
	create := func(key string, events bool) state.AnalyticsCohort {
		c, err := cohorts.CreateAnalyticsCohort(ctx, state.AnalyticsCohort{AccountID: acct.ID, EnvironmentID: env.ID, Key: key, Definition: def, CreatedBy: acct.ID, Events: events}, 5)
		if err != nil {
			t.Fatal(err)
		}
		return c
	}
	refresh := func(c state.AnalyticsCohort, members ...string) {
		if err := cohorts.ReplaceAnalyticsCohortMembers(ctx, c, members, false, time.Now()); err != nil {
			t.Fatal(err)
		}
	}
	power, quiet := create("power", true), create("quiet", false)
	if !power.Events || quiet.Events {
		t.Fatalf("events setting not stored: power %v quiet %v", power.Events, quiet.Events)
	}

	refresh(power, ids[0], ids[1])
	refresh(quiet, ids[0])
	reader := st.(state.FlagCustomerReader)
	for i, want := range [][]string{{"power", "quiet"}, {"power"}, nil} {
		if got, err := reader.FlagCohortsForCustomer(ctx, env.ID, ids[i]); err != nil || !slices.Equal(got, want) {
			t.Fatalf("cohorts of customer %d = %v, %v; want %v", i, got, err, want)
		}
	}
	if got := drainPlatformEvents(ctx, t, st); len(got) != 0 {
		t.Fatalf("first computation published %d events", len(got))
	}

	refresh(power, ids[1], ids[2])
	refresh(quiet, ids[1])
	got := drainPlatformEvents(ctx, t, st)
	byType := map[string]api.CohortMemberEvent{}
	for _, envelope := range got {
		if envelope.Source != api.AnalyticsEventSource || envelope.AccountID != acct.ID || envelope.EnvironmentID != "" || envelope.Producer != "" {
			t.Fatalf("envelope %+v; want gregale.analytics, no environment for production, no producer", envelope)
		}
		var data api.CohortMemberEvent
		if err := json.Unmarshal(envelope.Data, &data); err != nil {
			t.Fatal(err)
		}
		byType[envelope.Type] = data
	}
	entered, left := byType[api.AnalyticsEventCohortEntered], byType[api.AnalyticsEventCohortLeft]
	if len(got) != 2 || entered.TenantID != ids[2] || left.TenantID != ids[0] || entered.Cohort != "power" || entered.CohortID != power.ID {
		t.Fatalf("events = %+v; want power's entered %s and left %s only", byType, ids[2], ids[0])
	}

	// Turning events off silences the next refresh; on again, the members it
	// already has are the baseline.
	if _, err := cohorts.SetAnalyticsCohortEvents(ctx, env.ID, "power", false); err != nil {
		t.Fatal(err)
	}
	refresh(power, ids[2])
	if got := drainPlatformEvents(ctx, t, st); len(got) != 0 {
		t.Fatalf("events off published %d events", len(got))
	}
	if c, err := cohorts.SetAnalyticsCohortEvents(ctx, env.ID, "power", true); err != nil || !c.Events {
		t.Fatalf("events on: %+v, %v", c, err)
	}
	refresh(power, ids[2], ids[0])
	if got := drainPlatformEvents(ctx, t, st); len(got) != 1 || got[0].Type != api.AnalyticsEventCohortEntered {
		t.Fatalf("after events on = %+v; want one entered", got)
	}
}

// A cohort computed before members_computed existed (the column defaults to
// false) still counts as computed: turning events on takes its current
// members as the baseline and the next refresh publishes its changes.
func TestPg_AnalyticsCohortEventsPreMigrationBaseline(t *testing.T) {
	s, pool, ctx := pgStoreWithPool(t)
	acct, err := s.CreateAccount(ctx, "cohort-events-legacy@example.com", api.PlanPro)
	if err != nil {
		t.Fatal(err)
	}
	project, err := s.CreateProject(ctx, state.Project{AccountID: acct.ID, Slug: "cohort-legacy", ProductionBranch: "main", ScanSource: state.ProjectScanSourceCompose})
	if err != nil {
		t.Fatal(err)
	}
	env, err := s.ProjectEnvironmentBySlug(ctx, acct.ID, project.ID, "production")
	if err != nil {
		t.Fatal(err)
	}
	app, err := s.CreateApp(ctx, state.App{AccountID: acct.ID, Slug: "cohort-legacy", Type: state.AppTypeApp, RAMMB: 512, MaxConcurrency: 1, IdleTimeoutS: 60})
	if err != nil {
		t.Fatal(err)
	}
	if _, _, err = s.UpsertEventSubscription(ctx, acct.ID, app.ID, api.AnalyticsEventSource, "cohort.*", json.RawMessage(`{}`)); err != nil {
		t.Fatal(err)
	}
	var ids []string
	for _, ref := range []string{"a", "b"} {
		tenant, _, err := s.CreatePlatformTenant(ctx, acct.ID, ref, ref, 100)
		if err != nil {
			t.Fatal(err)
		}
		ids = append(ids, tenant.ID)
	}
	c, err := s.CreateAnalyticsCohort(ctx, state.AnalyticsCohort{AccountID: acct.ID, EnvironmentID: env.ID, Key: "legacy",
		Definition: state.AnalyticsCohortDefinition{Kind: state.CohortDid, Event: "order_completed", WithinDays: 7}, CreatedBy: acct.ID}, 5)
	if err != nil {
		t.Fatal(err)
	}
	if err = s.ReplaceAnalyticsCohortMembers(ctx, c, []string{ids[0]}, false, time.Now()); err != nil {
		t.Fatal(err)
	}
	if _, err = pool.Exec(ctx, `UPDATE analytics_cohorts SET members_computed = false WHERE id = $1`, c.ID); err != nil {
		t.Fatal(err)
	}
	if _, err = s.SetAnalyticsCohortEvents(ctx, env.ID, "legacy", true); err != nil {
		t.Fatal(err)
	}
	if err = s.ReplaceAnalyticsCohortMembers(ctx, c, ids, false, time.Now()); err != nil {
		t.Fatal(err)
	}
	if got := drainPlatformEvents(ctx, t, s); len(got) != 1 || got[0].Type != api.AnalyticsEventCohortEntered {
		t.Fatalf("events = %+v; want one cohort.entered", got)
	}
}
