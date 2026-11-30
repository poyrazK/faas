//go:build !no_pg

package migrations_test

import (
	"errors"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/db"
	"github.com/onebox-faas/faas/pkg/db/pgtest"
	"github.com/onebox-faas/faas/pkg/state"
)

func TestMigrations_CacheWakeRefillControls(t *testing.T) {
	ctx := t.Context()
	pool := pgtest.OpenMigrated(t)
	if err := db.MigrateUp(ctx, pool); err != nil {
		t.Fatal(err)
	}

	store := state.NewPgStore(pool)
	account, err := store.CreateAccount(ctx, uuid.NewString()+"@example.com", api.PlanPro)
	if err != nil {
		t.Fatal(err)
	}
	app, err := store.CreateApp(ctx, state.App{AccountID: account.ID, Slug: "refill-fixture", Type: state.AppTypeApp, RAMMB: 128, MaxConcurrency: 1, IdleTimeoutS: 60})
	if err != nil {
		t.Fatal(err)
	}
	appID := app.ID
	host := "refill-fixture.apps.example.com"
	deployment := uuid.NewString()
	if _, err := pool.Exec(ctx, `INSERT INTO deployments
        (id,app_id,image_digest,scope,status,traffic_percent,rollout_state,rollout_completed_at)
        VALUES ($1,$2,$3,'production','live',100,'complete',clock_timestamp())`,
		deployment, appID, "sha256:"+strings.Repeat("a", 64)); err != nil {
		t.Fatal(err)
	}

	makeCacheRule := func(path string) state.EdgeRule {
		t.Helper()
		rule, err := store.CreateEdgeRule(ctx, state.CreateEdgeRuleParams{
			AppID: appID, AccountID: account.ID, MatchHost: "@app", MatchPath: path, Enabled: true,
			Kind: state.EdgeRuleKindCache, Action: state.EdgeRuleAction{Cache: &state.EdgeRuleCacheAction{MaxAgeSeconds: 60}},
		})
		if err != nil {
			t.Fatal(err)
		}
		return rule
	}

	rule := makeCacheRule("/api/refill")
	route := state.ResponseCachePublicationRoute{RuleID: rule.ID, Path: rule.MatchPath, RuleUpdatedAt: rule.UpdatedAt}
	refillPlan := api.CacheDeployPlan{Enabled: true, Host: host}
	save := func() api.CacheDeployPlan {
		t.Helper()
		if err := store.SaveCacheDeployPlan(ctx, appID, refillPlan, []state.ResponseCachePublicationRoute{route}); err != nil {
			t.Fatal(err)
		}
		p, err := store.GetCacheDeployPlan(ctx, appID)
		if err != nil {
			t.Fatal(err)
		}
		return p
	}
	disabled := save()
	node := uuid.NewString()
	if _, err := pool.Exec(ctx, `INSERT INTO compute_nodes
		(id,name,target_url,vpcpus,mem_mb,max_concurrency,admission_ceiling_mb)
		VALUES ($1,'cache-refill-fixture','tcp://127.0.0.1:9000',4,8192,5,8192)`, node); err != nil {
		t.Fatal(err)
	}
	target := state.CacheWakeRefillTarget{AppID: appID, DeploymentID: deployment, InstanceID: uuid.NewString(), WakeID: uuid.NewString(), RequestRuleID: rule.ID, RequestHost: host}
	if _, err := pool.Exec(ctx, `INSERT INTO instances
		(id,app_id,deployment_id,state,ram_mb,started_at,node_id,wake_id)
		VALUES ($1,$2,$3,'running',128,clock_timestamp(),$4,$5)`, target.InstanceID, appID, deployment, node, target.WakeID); err != nil {
		t.Fatal(err)
	}
	if p, _, err := store.ClaimCacheWakeRefill(ctx, target); err != nil || p.Enabled {
		t.Fatalf("a plan without opt-in claimed a wake: %+v, %v", p, err)
	}
	refillPlan.RefillAfterWake = true
	enabled := save()
	if !enabled.RefillAfterWake || enabled.Version != disabled.Version {
		t.Fatalf("toggling wake refill changed the release plan version: %+v", enabled)
	}
	type claimResult struct {
		plan   api.CacheDeployPlan
		routes []state.ResponseCachePublicationRoute
		err    error
	}
	claims := make(chan claimResult, 2)
	for range 2 {
		go func() {
			p, routes, err := store.ClaimCacheWakeRefill(ctx, target)
			claims <- claimResult{p, routes, err}
		}()
	}
	admitted := 0
	for range 2 {
		result := <-claims
		if result.err != nil {
			t.Fatal(result.err)
		}
		if result.plan.Enabled {
			admitted++
			if len(result.routes) != 1 || result.routes[0].RuleID != rule.ID {
				t.Fatalf("claimed routes = %+v", result.routes)
			}
		}
	}
	if admitted != 1 {
		t.Fatalf("claimed the same wake %d times", admitted)
	}
	if counts, err := store.ListCacheWakeRefillDemand(ctx, appID, []string{rule.ID}); err != nil || counts[rule.ID] != 1 {
		t.Fatalf("concurrent claims recorded demand %v, %v", counts, err)
	}
	oldWake := uuid.NewString()
	if _, err := pool.Exec(ctx, `INSERT INTO response_cache_wake_refill_observations
		(rule_id,wake_id,outcome,observed_at) VALUES ($1,$2,'demand',now()-interval '26 hours')`,
		rule.ID, oldWake); err != nil {
		t.Fatal(err)
	}
	if counts, err := store.ListCacheWakeRefillDemand(ctx, appID, []string{rule.ID}); err != nil || counts[rule.ID] != 1 {
		t.Fatalf("past-day demand = %v, %v", counts, err)
	}
	if recorded, err := store.RecordCacheWakeRefillUse(ctx, uuid.NewString(), rule.ID, target.WakeID, time.Now()); err != nil || recorded {
		t.Fatalf("another app recorded use = %v, %v", recorded, err)
	}
	for _, want := range []bool{true, false} {
		if recorded, err := store.RecordCacheWakeRefillUse(ctx, appID, rule.ID, target.WakeID, time.Now()); err != nil || recorded != want {
			t.Fatalf("deduplicated use = %v, %v, want %v", recorded, err, want)
		}
	}
	if err := store.PruneResponseCachePublications(ctx); err != nil {
		t.Fatal(err)
	}
	var oldEvents int
	if err := pool.QueryRow(ctx, "SELECT count(*) FROM response_cache_wake_refill_observations WHERE wake_id = $1", oldWake).Scan(&oldEvents); err != nil || oldEvents != 0 {
		t.Fatalf("expired observations = %d, %v", oldEvents, err)
	}
	version, err := time.Parse(time.RFC3339Nano, enabled.Version)
	if err != nil {
		t.Fatal(err)
	}
	baseline, current, err := store.CacheWakeRefillCurrent(ctx, target, version, route)
	if err != nil || !current {
		t.Fatalf("claimed ready target = %v, %v", current, err)
	}
	purge, err := store.CreateResponseCachePurge(ctx, appID, rule.MatchPath, "")
	if err != nil {
		t.Fatal(err)
	}
	latest, current, err := store.CacheWakeRefillCurrent(ctx, target, version, route)
	if err != nil || !current || latest != purge || latest <= baseline {
		t.Fatalf("purge revision for in-flight refill = %d, %v, %v", latest, current, err)
	}
	if _, err := pool.Exec(ctx, "UPDATE instances SET state = 'frozen' WHERE id = $1", target.InstanceID); err != nil {
		t.Fatal(err)
	}
	if _, current, err := store.CacheWakeRefillCurrent(ctx, target, version, route); err != nil || current {
		t.Fatalf("frozen instance was still eligible: %v, %v", current, err)
	}
	thawed := target
	thawed.WakeID = uuid.NewString()
	thawed.RequestHost = "a-different-host.example"
	if _, err := pool.Exec(ctx, "UPDATE instances SET state = 'running', wake_id = $2 WHERE id = $1", thawed.InstanceID, thawed.WakeID); err != nil {
		t.Fatal(err)
	}
	if p, _, err := store.ClaimCacheWakeRefill(ctx, target); err != nil || p.Enabled {
		t.Fatalf("stale wake after thaw = %+v, %v", p, err)
	}
	if p, _, err := store.ClaimCacheWakeRefill(ctx, thawed); err != nil || !p.Enabled {
		t.Fatalf("new wake after thaw = %+v, %v", p, err)
	}
	if counts, err := store.ListCacheWakeRefillDemand(ctx, appID, []string{rule.ID}); err != nil || counts[rule.ID] != 1 {
		t.Fatalf("wake on a different host affected the plan's priority: %v, %v", counts, err)
	}
	otherRule := makeCacheRule("/api/other-refill")
	otherRoute := state.ResponseCachePublicationRoute{RuleID: otherRule.ID, Path: otherRule.MatchPath, RuleUpdatedAt: otherRule.UpdatedAt}
	saveRoutes := func(routes ...state.ResponseCachePublicationRoute) api.CacheDeployPlan {
		t.Helper()
		if err := store.SaveCacheDeployPlan(ctx, appID, refillPlan, routes); err != nil {
			t.Fatal(err)
		}
		plan, err := store.GetCacheDeployPlan(ctx, appID)
		if err != nil {
			t.Fatal(err)
		}
		return plan
	}
	group := saveRoutes(route, otherRoute)
	if _, err := store.SetCacheWakeRefillPause(ctx, uuid.NewString(), rule.ID, true); !errors.Is(err, state.ErrNotFound) {
		t.Fatalf("another app changed the route: %v", err)
	}
	paused, err := store.SetCacheWakeRefillPause(ctx, appID, strings.ReplaceAll(rule.ID, "-", ""), true)
	if err != nil || paused.Version != group.Version || len(paused.RuleIDs) != 2 || !paused.WakeRefillControls[rule.ID].Paused {
		t.Fatalf("paused plan = %+v, %v", paused, err)
	}
	retry, err := store.SetCacheWakeRefillPause(ctx, appID, rule.ID, true)
	if err != nil || !retry.WakeRefillControls[rule.ID].ChangedAt.Equal(paused.WakeRefillControls[rule.ID].ChangedAt) {
		t.Fatalf("retry reset pause time = %+v, %v", retry, err)
	}
	saved := saveRoutes(route, otherRoute)
	if !saved.WakeRefillControls[rule.ID].Paused || saved.Version != paused.Version {
		t.Fatalf("ordinary plan save lost route control: %+v", saved)
	}
	thawed.WakeID = uuid.NewString()
	if _, err := pool.Exec(ctx, "UPDATE instances SET wake_id = $2 WHERE id = $1", thawed.InstanceID, thawed.WakeID); err != nil {
		t.Fatal(err)
	}
	plan, refills, err := store.ClaimCacheWakeRefill(ctx, thawed)
	if err != nil || len(plan.RuleIDs) != 2 || len(refills) != 1 || refills[0].RuleID != otherRule.ID {
		t.Fatalf("paused route entered after-wake work: %+v %+v %v", plan, refills, err)
	}
	version, err = time.Parse(time.RFC3339Nano, paused.Version)
	if err != nil {
		t.Fatal(err)
	}
	if _, current, err := store.CacheWakeRefillCurrent(ctx, thawed, version, route); err != nil || current {
		t.Fatalf("paused rule passed in-flight fence: %v, %v", current, err)
	}
	resumed, err := store.SetCacheWakeRefillPause(ctx, appID, rule.ID, false)
	if err != nil || resumed.WakeRefillControls[rule.ID].Paused {
		t.Fatalf("resumed route = %+v, %v", resumed, err)
	}
	if _, current, err := store.CacheWakeRefillCurrent(ctx, thawed, version, route); err != nil || !current {
		t.Fatalf("resumed route was excluded: %v, %v", current, err)
	}
	pausedAgain, err := store.SetCacheWakeRefillPause(ctx, appID, rule.ID, true)
	enabledSince := pausedAgain.WakeRefillControls[rule.ID].EnabledSince
	if err != nil || enabledSince == nil || !enabledSince.Equal(resumed.WakeRefillControls[rule.ID].ChangedAt) {
		t.Fatalf("next pause lost its baseline start: %+v, %v", pausedAgain, err)
	}

	if _, err := pool.Exec(ctx, `UPDATE response_cache_deploy_plans
		SET updated_at = now() - interval '2 days', wake_refill_enabled_at = now() - interval '2 days'
		WHERE app_id = $1`, appID); err != nil {
		t.Fatal(err)
	}
	storedAt := time.Now().Add(-time.Hour)
	for i := range 20 {
		wake := uuid.NewString()
		if err := store.RecordCacheWakeRefillCompletion(ctx, appID, rule.ID, wake, storedAt, storedAt.Add(time.Minute)); err != nil {
			t.Fatal(err)
		}
		if i < 3 {
			served := storedAt.Add(time.Second)
			if i == 2 {
				served = storedAt.Add(time.Minute) // The freshness boundary has expired.
			}
			if _, err := store.RecordCacheWakeRefillUse(ctx, appID, rule.ID, wake, served); err != nil {
				t.Fatal(err)
			}
		}
	}
	now := time.Now()
	if err := store.RecordCacheWakeRefillCompletion(ctx, appID, rule.ID, uuid.NewString(), now, now.Add(time.Minute)); err != nil {
		t.Fatal(err)
	}
	evidence, err := store.ListCacheWakeRefillEvidence(ctx, appID)
	if err != nil || evidence[rule.ID] != (api.CacheWakeRefillEvidence{Completed: 20, Used: 2, SuggestPause: true}) {
		t.Fatalf("completed freshness windows = %+v, %v", evidence, err)
	}
	if reduced := saveRoutes(otherRoute); len(reduced.WakeRefillControls) != 0 {
		t.Fatalf("removed route kept pause controls: %+v", reduced)
	}
	refillPlan.RefillAfterWake = false
	save()
	if _, current, err := store.CacheWakeRefillCurrent(ctx, thawed, version, route); err != nil || current {
		t.Fatalf("disabled feature still allowed refill: %v, %v", current, err)
	}
}
