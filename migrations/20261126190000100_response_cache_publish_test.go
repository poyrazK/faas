//go:build !no_pg

package migrations_test

import (
	"encoding/json"
	"errors"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/onebox-faas/faas/pkg/alertchannels"
	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/db"
	"github.com/onebox-faas/faas/pkg/db/pgtest"
	"github.com/onebox-faas/faas/pkg/gateway"
	"github.com/onebox-faas/faas/pkg/state"
)

func TestMigrations_CachePublicationQueueAndConfirmation(t *testing.T) {
	ctx := t.Context()
	pool := pgtest.OpenMigrated(t)
	if err := db.MigrateUp(ctx, pool); err != nil {
		t.Fatal(err)
	}
	store := state.NewPgStore(pool)
	acct, err := store.CreateAccount(ctx, uuid.NewString()+"@example.com", api.PlanPro)
	if err != nil {
		t.Fatal(err)
	}
	app, err := store.CreateApp(ctx, state.App{AccountID: acct.ID, Slug: "pricing-fixture", Type: state.AppTypeApp, RAMMB: 128, MaxConcurrency: 1, IdleTimeoutS: 60})
	if err != nil {
		t.Fatal(err)
	}
	accountID, appID := acct.ID, app.ID
	rule, err := store.CreateEdgeRule(ctx, state.CreateEdgeRuleParams{
		AppID: appID, AccountID: accountID, MatchHost: "@app", MatchPath: "/api/pricing", Enabled: true,
		Kind: state.EdgeRuleKindCache, Action: state.EdgeRuleAction{Cache: &state.EdgeRuleCacheAction{MaxAgeSeconds: 60}},
	})
	if err != nil {
		t.Fatal(err)
	}
	role, gatewayURL := "compute-only", "tcp://127.0.0.1:9090"
	makeServingGateway := func(name string) state.GatewayTrafficEpoch {
		t.Helper()
		_, err := store.CreateComputeNode(ctx, state.ComputeNode{
			Name: name, Role: &role, GatewayTargetURL: &gatewayURL, Active: true, TargetURL: "unix:///run/vmmd.sock",
			VPCPUs: 1, MemMB: 1024, MaxConcurrency: 1, AdmissionCeilingMB: 512, VCPUBudget: 1,
		})
		if err != nil {
			t.Fatal(err)
		}
		epoch, err := store.RegisterGatewayTrafficEpoch(ctx, name, uuid.NewString(), 0)
		if err != nil {
			t.Fatal(err)
		}
		if err := store.ReportGatewayTrafficRuntime(ctx, epoch, state.GatewayTrafficFeatures{RateCounterMode: "local", RetryCounterMode: "local"}); err != nil {
			t.Fatal(err)
		}
		return epoch
	}
	first := makeServingGateway("publish-a")
	second := makeServingGateway("publish-b")
	for i, gateway := range []state.GatewayTrafficEpoch{first, second} {
		if err := store.ReportCachePublicationSupport(ctx, gateway); err != nil {
			t.Fatal(err)
		}
		ready, err := store.CachePublicationFleetReady(ctx)
		if err != nil || ready != (i == 1) {
			t.Fatalf("publish readiness at gateway %d = %v, %v", i, ready, err)
		}
	}

	initial, err := store.CreateResponseCachePublication(ctx, state.ResponseCachePublication{
		AppID: appID, RuleID: rule.ID, RuleUpdatedAt: rule.UpdatedAt, Host: "pricing-fixture.apps.example.com", Path: "/api/pricing",
	})
	if err != nil || initial.State != "queued" || initial.AllowWake {
		t.Fatalf("create = %+v, %v", initial, err)
	}
	if _, err := store.CreateResponseCachePublication(ctx, initial); !errors.Is(err, state.ErrConflict) {
		t.Fatalf("duplicate request error = %v", err)
	}
	claimed, err := store.ClaimResponseCachePublication(ctx)
	if err != nil || claimed.ID != initial.ID || claimed.State != "refreshing" {
		t.Fatalf("claim = %+v, %v", claimed, err)
	}
	gatewayRules, err := store.OwnedEdgeRulesForHost(ctx, claimed.Host, accountID, appID)
	if err != nil || len(gatewayRules) != 1 {
		t.Fatalf("load gateway rules = %+v, %v", gatewayRules, err)
	}
	if claimed.RuleID != gatewayRules[0].ID {
		t.Fatalf("claimed rule ID = %q, gateway rule ID = %q", claimed.RuleID, gatewayRules[0].ID)
	}
	if _, err := store.ClaimResponseCachePublication(ctx); !errors.Is(err, state.ErrNotFound) {
		t.Fatalf("duplicate worker claim = %v", err)
	}
	if err := store.SetResponseCachePublicationOutcome(ctx, claimed, "waiting_for_app", "", false); err != nil {
		t.Fatal(err)
	}
	if _, err := store.ClaimResponseCachePublication(ctx); !errors.Is(err, state.ErrNotFound) {
		t.Fatalf("waiting refresh reclaimed before the retry interval: %v", err)
	}
	if _, err := pool.Exec(ctx, "UPDATE response_cache_publications SET next_attempt_at = now() WHERE id = $1", initial.ID); err != nil {
		t.Fatal(err)
	}
	claimed, err = store.ClaimResponseCachePublication(ctx)
	if err != nil {
		t.Fatal(err)
	}
	until := time.Now().Add(time.Minute)
	if err := store.CompleteResponseCachePublication(ctx, claimed, []byte("prepared"), until, until, false); err != nil {
		t.Fatal(err)
	}
	read := func(want string) state.ResponseCachePublication {
		t.Helper()
		row, err := store.GetResponseCachePublication(ctx, appID, rule.ID, initial.ID)
		if err != nil || row.State != want {
			t.Fatalf("receipt = %+v, %v, want %s", row, err, want)
		}
		return row
	}
	published := read("publishing")
	found, payload, err := store.CachePublicationForRevision(ctx, published.Revision)
	if err != nil || !found || string(payload) != "prepared" {
		t.Fatalf("replay = %v %q %v", found, payload, err)
	}
	otherApp, err := store.CreateApp(ctx, state.App{AccountID: accountID, Slug: "catalog-fixture", Type: state.AppTypeApp, RAMMB: 128, MaxConcurrency: 1, IdleTimeoutS: 60})
	if err != nil {
		t.Fatal(err)
	}
	otherRule, err := store.CreateEdgeRule(ctx, state.CreateEdgeRuleParams{
		AppID: otherApp.ID, AccountID: accountID, MatchHost: "@app", MatchPath: "/api/catalog", Enabled: true,
		Kind: state.EdgeRuleKindCache, Action: state.EdgeRuleAction{Cache: &state.EdgeRuleCacheAction{MaxAgeSeconds: 60}},
	})
	if err != nil {
		t.Fatal(err)
	}
	later, err := store.CreateResponseCachePublication(ctx, state.ResponseCachePublication{
		AppID: otherApp.ID, RuleID: otherRule.ID, RuleUpdatedAt: otherRule.UpdatedAt, Host: "catalog-fixture.apps.example.com", Path: otherRule.MatchPath,
	})
	if err != nil {
		t.Fatal(err)
	}
	job, err := store.ClaimResponseCachePublication(ctx)
	if err != nil || job.ID != later.ID {
		t.Fatalf("claim independent publication = %+v, %v", job, err)
	}
	if err := store.CompleteResponseCachePublication(ctx, job, []byte("catalog"), until, until, false); err != nil {
		t.Fatal(err)
	}
	later, err = store.GetResponseCachePublication(ctx, otherApp.ID, otherRule.ID, later.ID)
	if err != nil || later.Revision <= published.Revision {
		t.Fatalf("independent receipt = %+v, %v", later, err)
	}
	for _, gateway := range []state.GatewayTrafficEpoch{first, second} {
		if err := store.ReportGatewayPolicyProgress(ctx, gateway, state.GatewayPolicyCachePurge, later.Revision); err != nil {
			t.Fatal(err)
		}
		if err := store.AcknowledgeCachePublication(ctx, gateway, later.Revision); err != nil {
			t.Fatal(err)
		}
		if err := store.ReportCachePublicationSupport(ctx, gateway); err != nil {
			t.Fatal(err)
		}
	}
	read("publishing")
	if receipt, err := store.GetResponseCachePublication(ctx, otherApp.ID, otherRule.ID, later.ID); err != nil || receipt.State != "active" {
		t.Fatalf("independent publication did not confirm: %+v, %v", receipt, err)
	}
	assertProgress := func(revision int64, applied int) {
		t.Helper()
		progress, err := store.CachePublicationGatewayProgress(ctx, revision)
		if err != nil || progress.ServingGateways != 2 || progress.AppliedGateways != applied || progress.PendingGateways != 2-applied {
			t.Fatalf("progress for %d = %+v, %v; want %d applied", revision, progress, err, applied)
		}
	}
	assertProgress(published.Revision, 0)
	assertProgress(later.Revision, 2)
	if pending, err := store.ListPendingCachePublications(ctx, first, 0, later.Revision); err != nil ||
		len(pending) != 1 || pending[0].Revision != published.Revision || pending[0].Err != nil {
		t.Fatalf("gateway should retry only the unacknowledged publication: %+v, %v", pending, err)
	}
	for i, gateway := range []state.GatewayTrafficEpoch{first, second} {
		if err := store.AcknowledgeCachePublication(ctx, gateway, published.Revision); err != nil {
			t.Fatal(err)
		}
		if err := store.ReportCachePublicationSupport(ctx, gateway); err != nil {
			t.Fatal(err)
		}
		if i == 0 {
			read("publishing")
			assertProgress(published.Revision, 1)
		}
	}
	if receipt := read("active").Receipt(); receipt.ConfirmedAt == nil || receipt.ConfirmedAt.Before(receipt.CreatedAt) {
		t.Fatalf("confirmation timestamp missing: %+v", receipt)
	}
	assertProgress(published.Revision, 2)
	oldSecond := second
	second, err = store.RegisterGatewayTrafficEpoch(ctx, oldSecond.NodeName, uuid.NewString(), oldSecond.Generation)
	if err != nil {
		t.Fatal(err)
	}
	if err := store.ReportGatewayTrafficRuntime(ctx, second, state.GatewayTrafficFeatures{RateCounterMode: "local", RetryCounterMode: "local"}); err != nil {
		t.Fatal(err)
	}
	if err := store.ReportCachePublicationSupport(ctx, second); err != nil {
		t.Fatal(err)
	}
	if err := store.AcknowledgeCachePublication(ctx, oldSecond, published.Revision); err != nil {
		t.Fatal(err)
	}
	assertProgress(published.Revision, 1)
	if pending, err := store.ListPendingCachePublications(ctx, second, 0, later.Revision); err != nil ||
		len(pending) != 2 || pending[0].Revision != published.Revision || pending[1].Revision != later.Revision {
		t.Fatalf("restarted gateway should replay both live publications: %+v, %v", pending, err)
	}
	if _, err := store.CreateResponseCachePurge(ctx, appID, "/api/pricing", ""); err != nil {
		t.Fatal(err)
	}
	found, payload, err = store.CachePublicationForRevision(ctx, published.Revision)
	if err != nil || !found || len(payload) != 0 {
		t.Fatalf("purged response is still replayable: %v, %q, %v", found, payload, err)
	}
	read("active")

	// A mixed gateway fleet keeps the single-route capability available.
	if _, err := pool.Exec(ctx, "UPDATE gateway_traffic_runtime_observations SET response_cache_group_publication_boot = NULL WHERE node_name = $1", second.NodeName); err != nil {
		t.Fatal(err)
	}
	if ready, err := store.CachePublicationGroupFleetReady(ctx); err != nil || ready {
		t.Fatalf("old gateway admitted grouped refresh: %v, %v", ready, err)
	}
	if err := store.ReportCachePublicationSupport(ctx, second); err != nil {
		t.Fatal(err)
	}
	makeCacheRule := func(path string) state.EdgeRule {
		t.Helper()
		additional, err := store.CreateEdgeRule(ctx, state.CreateEdgeRuleParams{
			AppID: appID, AccountID: accountID, MatchHost: "@app", MatchPath: path, Enabled: true,
			Kind: state.EdgeRuleKindCache, Action: state.EdgeRuleAction{Cache: &state.EdgeRuleCacheAction{MaxAgeSeconds: 60}},
		})
		if err != nil {
			t.Fatal(err)
		}
		return additional
	}
	plans, limits := makeCacheRule("/api/plans"), makeCacheRule("/api/limits")
	group, err := store.CreateResponseCachePublication(ctx, state.ResponseCachePublication{
		AppID: appID, RuleID: plans.ID, RuleUpdatedAt: plans.UpdatedAt, Host: initial.Host, Path: plans.MatchPath,
		AdditionalRoutes: []state.ResponseCachePublicationRoute{
			{RuleID: limits.ID, Path: limits.MatchPath, RuleUpdatedAt: limits.UpdatedAt},
		},
	})
	if err != nil || len(group.Receipt().Paths) != 2 || group.State != "queued" {
		t.Fatalf("group receipt = %+v, %v", group, err)
	}
	// The exact original claim predicate deliberately cannot see grouped jobs.
	var legacyClaimable bool
	if err := pool.QueryRow(ctx, `SELECT EXISTS (SELECT 1 FROM response_cache_publications WHERE id = $1
		AND state IN ('queued', 'waiting_for_app') AND next_attempt_at <= now())`, group.ID).Scan(&legacyClaimable); err != nil || legacyClaimable {
		t.Fatalf("legacy worker could claim group: %v, %v", legacyClaimable, err)
	}
	if read, err := store.GetResponseCachePublication(ctx, appID, limits.ID, group.ID); err != nil || read.ID != group.ID {
		t.Fatalf("group receipt lookup via a secondary rule = %+v, %v", read, err)
	}
	single := state.ResponseCachePublication{
		AppID: appID, RuleID: limits.ID, RuleUpdatedAt: limits.UpdatedAt, Host: initial.Host, Path: limits.MatchPath,
	}
	if _, err := store.CreateResponseCachePublication(ctx, single); !errors.Is(err, state.ErrConflict) {
		t.Fatalf("single route overlapping a queued group: %v", err)
	}
	claimed, err = store.ClaimResponseCachePublication(ctx)
	if err != nil || claimed.ID != group.ID {
		t.Fatalf("claim group = %+v, %v", claimed, err)
	}
	batch, err := json.Marshal(state.CachePublicationBatch{Members: []state.CachePublicationBatchMember{
		{Path: plans.MatchPath, Response: json.RawMessage(`{"response":"plans"}`)},
		{Path: limits.MatchPath, Response: json.RawMessage(`{"response":"limits"}`)},
	}})
	if err != nil {
		t.Fatal(err)
	}
	until = time.Now().Add(time.Minute)
	if err := store.CompleteResponseCachePublication(ctx, claimed, batch, until, until, false); err != nil {
		t.Fatal(err)
	}
	group, err = store.GetResponseCachePublication(ctx, appID, plans.ID, group.ID)
	if err != nil || group.State != "publishing" || group.Revision <= published.Revision {
		t.Fatalf("published group = %+v, %v", group, err)
	}
	for index, peer := range []state.GatewayTrafficEpoch{first, second} {
		if err := store.ReportGatewayPolicyProgress(ctx, peer, state.GatewayPolicyCachePurge, group.Revision); err != nil {
			t.Fatal(err)
		}
		if err := store.AcknowledgeCachePublication(ctx, peer, group.Revision); err != nil {
			t.Fatal(err)
		}
		if err := store.ReportCachePublicationSupport(ctx, peer); err != nil {
			t.Fatal(err)
		}
		receipt, err := store.GetResponseCachePublication(ctx, appID, plans.ID, group.ID)
		if err != nil || (receipt.State == "active") != (index == 1) {
			t.Fatalf("receipt after peer %d = %+v, %v", index, receipt, err)
		}
	}

	// Replacing a secondary route later keeps the unrelated group member
	// available for gateway recovery until its own expiry.
	if _, err := pool.Exec(ctx, "UPDATE response_cache_publications SET created_at = now() - interval '1 minute' WHERE id = $1", group.ID); err != nil {
		t.Fatal(err)
	}
	single, err = store.CreateResponseCachePublication(ctx, single)
	if err != nil {
		t.Fatal(err)
	}
	claimed, err = store.ClaimResponseCachePublication(ctx)
	if err != nil || claimed.ID != single.ID {
		t.Fatalf("claim later single = %+v, %v", claimed, err)
	}
	if err := store.CompleteResponseCachePublication(ctx, claimed, []byte("new limits"), until, until, false); err != nil {
		t.Fatal(err)
	}
	found, payload, err = store.CachePublicationForRevision(ctx, group.Revision)
	if err != nil || !found || !strings.Contains(string(payload), plans.MatchPath) || strings.Contains(string(payload), limits.MatchPath) {
		t.Fatalf("group recovery payload = %v %q %v", found, payload, err)
	}

	features := makeCacheRule("/api/features")
	baseline, err := store.LatestAppResponseCachePurgeID(ctx, appID)
	if err != nil {
		t.Fatal(err)
	}
	verified, err := store.CreateResponseCachePublication(ctx, state.ResponseCachePublication{
		AppID: appID, RuleID: features.ID, RuleUpdatedAt: features.UpdatedAt,
		Path: features.MatchPath, Host: initial.Host, ExpectedReleaseID: "pricing-42",
	})
	if err != nil || verified.State != "queued" || verified.Receipt().ExpectedReleaseID != "pricing-42" {
		t.Fatalf("verified publication = %+v, %v", verified, err)
	}
	verifyQueue := func(want string) {
		t.Helper()
		var phase string
		if err := pool.QueryRow(ctx, `SELECT state FROM response_cache_publications WHERE id = $1`, verified.ID).Scan(&phase); err != nil || phase != want {
			t.Fatalf("release job queue state = %q, %v, want %q", phase, err, want)
		}
	}
	verifyQueue("verified_queued")
	claimed, err = store.ClaimResponseCachePublication(ctx)
	if err != nil || claimed.ID != verified.ID || claimed.ExpectedReleaseID != "pricing-42" {
		t.Fatalf("claim verified publication = %+v, %v", claimed, err)
	}
	if err := store.SetResponseCachePublicationOutcome(ctx, claimed, "waiting_for_app", "", false); err != nil {
		t.Fatal(err)
	}
	verifyQueue("verified_waiting_for_app")
	if _, err := pool.Exec(ctx, "UPDATE response_cache_publications SET next_attempt_at = now() WHERE id = $1", verified.ID); err != nil {
		t.Fatal(err)
	}
	claimed, err = store.ClaimResponseCachePublication(ctx)
	if err != nil || claimed.ID != verified.ID || claimed.ExpectedReleaseID != "pricing-42" {
		t.Fatalf("reclaimed verified publication = %+v, %v", claimed, err)
	}
	claimed.FailedPath, claimed.ObservedReleaseID = features.MatchPath, "pricing-41"
	if err := store.SetResponseCachePublicationOutcome(ctx, claimed, "failed", "release_version_mismatch", false); err != nil {
		t.Fatal(err)
	}
	failed, err := store.GetResponseCachePublication(ctx, appID, features.ID, verified.ID)
	if err != nil {
		t.Fatal(err)
	}
	receipt := failed.Receipt()
	if receipt.State != "failed" || receipt.FailedPath != features.MatchPath || receipt.ExpectedReleaseID != "pricing-42" ||
		receipt.ObservedReleaseID != "pricing-41" || receipt.Revision != 0 {
		t.Fatalf("release verification receipt = %+v", receipt)
	}
	if latest, err := store.LatestAppResponseCachePurgeID(ctx, appID); err != nil || latest != baseline {
		t.Fatalf("failed release verification updated the cache ledger: %d, %v", latest, err)
	}

	t.Run("restore a verified group", func(t *testing.T) {
		prices, terms := makeCacheRule("/api/prices"), makeCacheRule("/api/terms")
		confirm := func(p state.ResponseCachePublication) state.ResponseCachePublication {
			t.Helper()
			for _, peer := range []state.GatewayTrafficEpoch{first, second} {
				if err := store.ReportGatewayPolicyProgress(ctx, peer, state.GatewayPolicyCachePurge, p.Revision); err != nil {
					t.Fatal(err)
				}
				if err := store.AcknowledgeCachePublication(ctx, peer, p.Revision); err != nil {
					t.Fatal(err)
				}
				if err := store.ReportCachePublicationSupport(ctx, peer); err != nil {
					t.Fatal(err)
				}
			}
			p, err := store.GetResponseCachePublication(ctx, appID, prices.ID, p.ID)
			if err != nil || p.State != "active" {
				t.Fatalf("confirm = %+v, %v", p, err)
			}
			if _, err := pool.Exec(ctx, "UPDATE response_cache_publications SET created_at = now() - interval '11 seconds' WHERE id = $1", p.ID); err != nil {
				t.Fatal(err)
			}
			return p
		}
		publish := func(primary, additional state.EdgeRule, release string, retain bool) state.ResponseCachePublication {
			t.Helper()
			request, err := store.CreateResponseCachePublication(ctx, state.ResponseCachePublication{
				AppID: appID, RuleID: primary.ID, RuleUpdatedAt: primary.UpdatedAt, Host: initial.Host, Path: primary.MatchPath,
				ExpectedReleaseID: release, RetainPrevious: retain,
				AdditionalRoutes: []state.ResponseCachePublicationRoute{{RuleID: additional.ID, Path: additional.MatchPath, RuleUpdatedAt: additional.UpdatedAt}},
			})
			if err != nil {
				t.Fatal(err)
			}
			job, err := store.ClaimResponseCachePublication(ctx)
			if err != nil || job.ID != request.ID {
				t.Fatalf("claim = %+v, %v", job, err)
			}
			expiry := time.Now().Add(time.Minute)
			var batch state.CachePublicationBatch
			for _, route := range job.Routes() {
				record, err := json.Marshal(map[string]any{
					"fresh_until": expiry, "rule_action": state.EdgeRuleCacheAction{MaxAgeSeconds: 60},
					"body": release + route.Path,
				})
				if err != nil {
					t.Fatal(err)
				}
				batch.Members = append(batch.Members, state.CachePublicationBatchMember{Path: route.Path, Response: record})
			}
			payload, err := json.Marshal(batch)
			if err != nil {
				t.Fatal(err)
			}
			if err := store.CompleteResponseCachePublication(ctx, job, payload, expiry, expiry, false); err != nil {
				t.Fatal(err)
			}
			p, err := store.GetResponseCachePublication(ctx, appID, primary.ID, job.ID)
			if err != nil {
				t.Fatal(err)
			}
			return p
		}

		firstRelease := confirm(publish(prices, terms, "pricing-41", false))
		current := publish(terms, prices, "pricing-42", true)
		if undo, err := store.ResponseCachePublicationUndoInfo(ctx, current.ID); err != nil || undo != nil {
			t.Fatalf("unconfirmed publish offered undo: %+v, %v", undo, err)
		}
		current = confirm(current)
		undo, err := store.ResponseCachePublicationUndoInfo(ctx, current.ID)
		if err != nil || undo == nil || undo.ReleaseID != "pricing-41" || !undo.ExpiresAt.After(time.Now()) {
			t.Fatalf("eligible prior snapshot = %+v, %v", undo, err)
		}
		restored, err := store.UndoResponseCachePublication(ctx, current)
		if err != nil || restored.State != "publishing" || restored.ExpectedReleaseID != "pricing-41" || restored.AllowWake ||
			restored.WokeApp || restored.RestoredFromReceiptID != firstRelease.ID || restored.Revision <= current.Revision {
			t.Fatalf("undo receipt = %+v, %v", restored, err)
		}
		found, replay, err := store.CachePublicationForRevision(ctx, restored.Revision)
		if err != nil || !found || !strings.Contains(string(replay), "pricing-41/api/prices") ||
			!strings.Contains(string(replay), "pricing-41/api/terms") || !strings.Contains(string(replay), "stored_at") {
			t.Fatalf("undo replay = %t %s, %v", found, replay, err)
		}
		if retry, err := store.UndoResponseCachePublication(ctx, current); err != nil || retry.ID != restored.ID {
			t.Fatalf("undo retry = %+v, %v", retry, err)
		}
		confirm(restored)

		confirm(publish(prices, terms, "pricing-43", false))
		next := confirm(publish(prices, terms, "pricing-44", true))
		if undo, err := store.ResponseCachePublicationUndoInfo(ctx, next.ID); err != nil || undo == nil {
			t.Fatalf("prior snapshot before purge = %+v, %v", undo, err)
		}
		if _, err := store.CreateResponseCachePurge(ctx, appID, prices.MatchPath, ""); err != nil {
			t.Fatal(err)
		}
		if undo, err := store.ResponseCachePublicationUndoInfo(ctx, next.ID); err != nil || undo != nil {
			t.Fatalf("purged snapshot is still available: %+v, %v", undo, err)
		}
		if _, err := store.UndoResponseCachePublication(ctx, next); !errors.Is(err, state.ErrConflict) {
			t.Fatalf("undo after purge = %v", err)
		}

		confirm(publish(prices, terms, "pricing-45", false))
		next = confirm(publish(prices, terms, "pricing-46", true))
		if undo, err := store.ResponseCachePublicationUndoInfo(ctx, next.ID); err != nil || undo == nil {
			t.Fatalf("prior snapshot before rule change = %+v, %v", undo, err)
		}
		if _, err := pool.Exec(ctx, "UPDATE edge_rules SET enabled = false WHERE id = $1", terms.ID); err != nil {
			t.Fatal(err)
		}
		if _, err := store.UndoResponseCachePublication(ctx, next); !errors.Is(err, state.ErrConflict) {
			t.Fatalf("undo with a disabled member = %v", err)
		}
	})

	t.Run("schedule only full production deployments", func(t *testing.T) {
		pricing, stock := makeCacheRule("/api/auto-pricing"), makeCacheRule("/api/auto-stock")
		ctx := t.Context()
		newDeployment := func(scope string, traffic int, rollout string) string {
			t.Helper()
			id := uuid.NewString()
			if _, err := pool.Exec(ctx, `INSERT INTO deployments
				(id,app_id,image_digest,scope,status,traffic_percent,rollout_state,rollout_completed_at)
				VALUES ($1,$2,$3,$4,'live',$5,$6,clock_timestamp())`,
				id, appID, "sha256:"+strings.Repeat("a", 64), scope, traffic, rollout); err != nil {
				t.Fatal(err)
			}
			return id
		}
		promote := func(from, to string) {
			t.Helper()
			tx, err := pool.Begin(ctx)
			if err != nil {
				t.Fatal(err)
			}
			defer func() { _ = tx.Rollback(ctx) }()
			if _, err := tx.Exec(ctx, "UPDATE deployments SET status = 'superseded', traffic_percent = 0 WHERE id = $1", from); err != nil {
				t.Fatal(err)
			}
			if _, err := tx.Exec(ctx, `UPDATE deployments SET status = 'live', traffic_percent = 100,
				rollout_state = 'complete', rollout_completed_at = clock_timestamp() WHERE id = $1`, to); err != nil {
				t.Fatal(err)
			}
			if err := tx.Commit(ctx); err != nil {
				t.Fatal(err)
			}
		}
		queue := func() {
			t.Helper()
			if err := store.QueueCacheDeployPublication(ctx); err != nil {
				t.Fatal(err)
			}
		}
		noJob := func(id string) {
			t.Helper()
			if _, err := store.GetCacheDeploymentPublication(ctx, appID, id); !errors.Is(err, state.ErrNotFound) {
				t.Fatalf("unexpected automatic receipt for %s: %v", id, err)
			}
		}
		stable := newDeployment("default", 100, "complete")
		plan := api.CacheDeployPlan{Enabled: true, Host: initial.Host, RetainPrevious: true}
		routes := []state.ResponseCachePublicationRoute{
			{RuleID: pricing.ID, Path: pricing.MatchPath, RuleUpdatedAt: pricing.UpdatedAt},
			{RuleID: stock.ID, Path: stock.MatchPath, RuleUpdatedAt: stock.UpdatedAt},
		}
		if err := store.SaveCacheDeployPlan(ctx, appID, plan, routes); err != nil {
			t.Fatal(err)
		}
		saved, err := store.GetCacheDeployPlan(ctx, appID)
		if err != nil || !saved.Enabled || saved.AllowWake || len(saved.RuleIDs) != 2 {
			t.Fatalf("saved plan = %+v, %v", saved, err)
		}
		stage := newDeployment("staging", 100, "complete")
		canary := newDeployment("default", 20, "rolling_out")
		queue()
		noJob(stable)
		noJob(stage)
		noJob(canary)

		promote(stable, canary)
		queue()
		queue()
		job, err := store.ClaimResponseCachePublication(ctx)
		if err != nil || job.TargetDeploymentID != canary || job.AllowWake || len(job.Routes()) != 2 {
			t.Fatalf("claimed production refresh = %+v, %v", job, err)
		}
		newer := newDeployment("production", 0, "rolling_out")
		promote(canary, newer)
		fresh := time.Now().Add(time.Minute)
		if err := store.CompleteResponseCachePublication(ctx, job, []byte("old response"), fresh, fresh, false); !errors.Is(err, state.ErrDeploymentSuperseded) {
			t.Fatalf("superseded lease was allowed to publish: %v", err)
		}
		queue()
		superseded, err := store.GetCacheDeploymentPublication(ctx, appID, canary)
		if err != nil || superseded.Revision != 0 || superseded.Reason != "deployment_superseded" {
			t.Fatalf("superseded receipt = %+v, %v", superseded, err)
		}
		job, err = store.ClaimResponseCachePublication(ctx)
		if err != nil || job.TargetDeploymentID != newer {
			t.Fatalf("newer production refresh = %+v, %v", job, err)
		}
		var failedAttemptID, unsentNoticeID string
		t.Run("notify and retry on the same production deployment", func(t *testing.T) {
			for _, name := range []string{"release-team", "oncall-email"} {
				channel, err := store.CreateNotificationChannel(ctx, state.NotificationChannel{
					AccountID: accountID, Name: name, Kind: "email", Email: name + "@example.com",
				}, 5)
				if err != nil {
					t.Fatal(err)
				}
				plan.NotificationChannelIDs = append(plan.NotificationChannelIDs, channel.ID)
			}
			if err := store.SaveCacheDeployPlan(ctx, appID, plan, routes); err != nil {
				t.Fatal(err)
			}
			if current, err := store.CacheDeployPublicationCurrent(ctx, job); err != nil || !current {
				t.Fatalf("editing recipients invalidated the current refresh: %v, %v", current, err)
			}
			if err := store.SetResponseCachePublicationOutcome(ctx, job, "waiting_for_app", "", false); err != nil {
				t.Fatal(err)
			}
			if notices, err := store.DueReleaseApprovalEvents(ctx, time.Now(), 20); err != nil || len(notices) != 0 {
				t.Fatalf("notices while waiting = %+v, %v", notices, err)
			}
			if _, err := pool.Exec(ctx, "UPDATE response_cache_publications SET next_attempt_at = now() WHERE id = $1", job.ID); err != nil {
				t.Fatal(err)
			}
			job, err = store.ClaimResponseCachePublication(ctx)
			if err != nil {
				t.Fatal(err)
			}
			job.FailedPath = stock.MatchPath
			if err := store.SetResponseCachePublicationOutcome(ctx, job, "failed", "response_ineligible", false); err != nil {
				t.Fatal(err)
			}
			failed, err := store.GetCacheDeploymentPublication(ctx, appID, newer)
			if err != nil || failed.State != "failed" || !failed.RetryAvailable {
				t.Fatalf("failed receipt = %+v, %v", failed, err)
			}
			notices, err := store.DueReleaseApprovalEvents(ctx, time.Now(), 20)
			if err != nil || len(notices) != 2 {
				t.Fatalf("notices = %+v, %v", notices, err)
			}
			failedAttemptID, unsentNoticeID = failed.ID, notices[1].ID
			for _, notice := range notices {
				var payload alertchannels.ReleaseNotice
				if err := json.Unmarshal(notice.Payload, &payload); err != nil {
					t.Fatal(err)
				}
				if notice.CachePublicationID != failed.ID || len(notice.ChannelIDs) != 1 ||
					payload.Event != alertchannels.EventCacheRefreshFailed || payload.FailedPath != stock.MatchPath ||
					payload.Reason != "response_ineligible" || len(payload.CachePaths) != 2 || payload.CachePaths[0] != pricing.MatchPath {
					t.Fatalf("failure notice = %+v, payload %+v", notice, payload)
				}
			}
			if claimed, err := store.ClaimCacheRefreshFailureNotice(ctx, notices[0].ID); err != nil || !claimed {
				t.Fatalf("claim = %v, %v", claimed, err)
			}
			if claimed, err := store.ClaimCacheRefreshFailureNotice(ctx, notices[0].ID); err != nil || claimed {
				t.Fatalf("duplicate claim = %v, %v", claimed, err)
			}
			retry, err := store.RetryCacheDeploymentPublication(ctx, appID, newer, failed.ID)
			if err != nil || retry.State != "queued" || retry.RetryOfReceiptID != failed.ID || retry.ID == failed.ID ||
				retry.TargetDeploymentID != newer || retry.AllowWake != failed.AllowWake || len(retry.Routes()) != 2 {
				t.Fatalf("retry = %+v, %v", retry, err)
			}
			repeated, err := store.RetryCacheDeploymentPublication(ctx, appID, newer, failed.ID)
			if err != nil || repeated.ID != retry.ID {
				t.Fatalf("repeated retry = %+v, %v", repeated, err)
			}
			if _, err := store.RetryCacheDeploymentPublication(ctx, appID, canary, failed.ID); !errors.Is(err, state.ErrNotFound) {
				t.Fatalf("cross-deployment retry = %v", err)
			}
			history, err := store.GetCacheDeploymentPublicationReceipt(ctx, appID, newer, failed.ID)
			if err != nil || history.ID != failed.ID || history.RetryAvailable || history.FailedPath != stock.MatchPath {
				t.Fatalf("historical receipt = %+v, %v", history, err)
			}
			job, err = store.ClaimResponseCachePublication(ctx)
			if err != nil || job.ID != retry.ID {
				t.Fatalf("claim retry = %+v, %v", job, err)
			}
		})
		response, err := json.Marshal(map[string]any{
			"body": "verified deployment content", "fresh_until": fresh,
			"rule_action": state.EdgeRuleCacheAction{MaxAgeSeconds: 60},
		})
		if err != nil {
			t.Fatal(err)
		}
		payload, err := json.Marshal(state.CachePublicationBatch{Members: []state.CachePublicationBatchMember{
			{Path: pricing.MatchPath, Response: response},
			{Path: stock.MatchPath, Response: response},
		}})
		if err != nil {
			t.Fatal(err)
		}
		if err := store.CompleteResponseCachePublication(ctx, job, payload, fresh, fresh, false); err != nil {
			t.Fatal(err)
		}
		receipt, err := store.GetCacheDeploymentPublication(ctx, appID, newer)
		if err != nil || receipt.State != "publishing" || receipt.Receipt().DeploymentID != newer || receipt.Receipt().RuleID == "" {
			t.Fatalf("deployment receipt = %+v, %v", receipt, err)
		}
		for _, peer := range []state.GatewayTrafficEpoch{first, second} {
			if err := store.ReportGatewayPolicyProgress(ctx, peer, state.GatewayPolicyCachePurge, receipt.Revision); err != nil {
				t.Fatal(err)
			}
			if err := store.AcknowledgeCachePublication(ctx, peer, receipt.Revision); err != nil {
				t.Fatal(err)
			}
			if err := store.ReportCachePublicationSupport(ctx, peer); err != nil {
				t.Fatal(err)
			}
		}
		receipt, err = store.GetCacheDeploymentPublication(ctx, appID, newer)
		if err != nil || receipt.State != "active" {
			t.Fatalf("confirmed deployment receipt = %+v, %v", receipt, err)
		}
		if _, err := pool.Exec(ctx, "UPDATE response_cache_publications SET created_at = now() - interval '11 seconds' WHERE id = $1", receipt.ID); err != nil {
			t.Fatal(err)
		}
		replacement := newDeployment("production", 0, "rolling_out")
		promote(newer, replacement)
		if claimed, err := store.ClaimCacheRefreshFailureNotice(ctx, unsentNoticeID); err != nil || claimed {
			t.Fatalf("stale production notice claim = %v, %v", claimed, err)
		}
		if _, err := store.RetryCacheDeploymentPublication(ctx, appID, newer, failedAttemptID); !errors.Is(err, state.ErrConflict) {
			t.Fatalf("retry after production moved = %v", err)
		}
		queue()
		job, err = store.ClaimResponseCachePublication(ctx)
		if err != nil || job.TargetDeploymentID != replacement {
			t.Fatalf("replacement job = %+v, %v", job, err)
		}
		if err := store.CompleteResponseCachePublication(ctx, job, payload, fresh, fresh, false); err != nil {
			t.Fatal(err)
		}
		replacementReceipt, err := store.GetCacheDeploymentPublication(ctx, appID, replacement)
		if err != nil {
			t.Fatal(err)
		}
		for _, peer := range []state.GatewayTrafficEpoch{first, second} {
			if err := store.ReportGatewayPolicyProgress(ctx, peer, state.GatewayPolicyCachePurge, replacementReceipt.Revision); err != nil {
				t.Fatal(err)
			}
			if err := store.AcknowledgeCachePublication(ctx, peer, replacementReceipt.Revision); err != nil {
				t.Fatal(err)
			}
			if err := store.ReportCachePublicationSupport(ctx, peer); err != nil {
				t.Fatal(err)
			}
		}
		undo, err := store.ResponseCachePublicationUndoInfo(ctx, replacementReceipt.ID)
		if err != nil || undo == nil || undo.ReleaseID != newer {
			t.Fatalf("automatic undo snapshot = %+v, %v", undo, err)
		}
		restored, err := store.UndoResponseCachePublication(ctx, replacementReceipt)
		if err != nil || restored.RestoredFromReceiptID != receipt.ID || restored.WokeApp {
			t.Fatalf("automatic undo = %+v, %v", restored, err)
		}
		visible, err := store.GetCacheDeploymentPublication(ctx, appID, replacement)
		if err != nil || visible.ID != restored.ID {
			t.Fatalf("deployment page still shows the original publication: %+v, %v", visible, err)
		}
		if !t.Run("prepare privately and activate the exact full cutover", func(t *testing.T) {
			preparedRule := makeCacheRule("/api/prepare-pricing")
			preparedRoutes := []state.ResponseCachePublicationRoute{
				{RuleID: preparedRule.ID, Path: preparedRule.MatchPath, RuleUpdatedAt: preparedRule.UpdatedAt},
			}
			if err := store.SaveCacheDeployPlan(ctx, appID, plan, preparedRoutes); err != nil {
				t.Fatal(err)
			}
			saved, err := store.GetCacheDeployPlan(ctx, appID)
			if err != nil {
				t.Fatal(err)
			}
			prepare := func(id string) {
				t.Helper()
				baseline, err := store.GetCachePreparationBaseline(ctx, appID, id, saved.Version)
				if err != nil {
					t.Fatal(err)
				}
				expires, err := store.SaveCachePreparation(ctx, appID, id, saved.Version, baseline, []byte("private body"), time.Now().Add(time.Minute), false)
				if err != nil || expires.IsZero() {
					t.Fatalf("preparation = %s, %v", expires, err)
				}
				if found, err := store.GetCachePreparationExpiry(ctx, appID, id, saved.Version); err != nil || !found.Equal(expires) {
					t.Fatalf("preparation status = %s, %v", found, err)
				}
			}
			candidate := newDeployment("production", 0, "rolling_out")
			prepare(candidate)
			queue()
			noJob(candidate)
			if _, err := pool.Exec(ctx, "UPDATE deployments SET traffic_percent = 20 WHERE id = $1", candidate); err != nil {
				t.Fatal(err)
			}
			queue()
			noJob(candidate)
			promote(replacement, candidate)
			queue()
			prepared, err := store.GetCacheDeploymentPublication(ctx, appID, candidate)
			if err != nil || prepared.State != "publishing" || prepared.Revision <= 0 || prepared.WokeApp ||
				prepared.PreparedAt.IsZero() || !prepared.CutoverAt.After(prepared.PreparedAt) {
				t.Fatalf("prepared receipt = %+v, %v", prepared, err)
			}
			found, body, err := store.CachePublicationForRevision(ctx, prepared.Revision)
			if err != nil || !found || string(body) != "private body" {
				t.Fatalf("prepared replay = %v, %q, %v", found, body, err)
			}
			for _, peer := range []state.GatewayTrafficEpoch{first, second} {
				if err := store.ReportGatewayPolicyProgress(ctx, peer, state.GatewayPolicyCachePurge, prepared.Revision); err != nil {
					t.Fatal(err)
				}
				if err := store.AcknowledgeCachePublication(ctx, peer, prepared.Revision); err != nil {
					t.Fatal(err)
				}
				if err := store.ReportCachePublicationSupport(ctx, peer); err != nil {
					t.Fatal(err)
				}
			}
			confirmed, err := store.GetCacheDeploymentPublication(ctx, appID, candidate)
			if err != nil || confirmed.State != "active" || confirmed.ConfirmedAt.Before(confirmed.CutoverAt) {
				t.Fatalf("confirmed preparation = %+v, %v", confirmed, err)
			}
			// Advance the receipt past the admission cooldown for overlapping routes.
			if _, err := pool.Exec(ctx, "UPDATE response_cache_publications SET created_at = now() - interval '11 seconds' WHERE id = $1", confirmed.ID); err != nil {
				t.Fatal(err)
			}
			purged := newDeployment("production", 0, "rolling_out")
			prepare(purged)
			if _, err := store.CreateResponseCachePurge(ctx, appID, preparedRule.MatchPath, ""); err != nil {
				t.Fatal(err)
			}
			promote(candidate, purged)
			queue()
			fallback, err := store.ClaimResponseCachePublication(ctx)
			if err != nil || fallback.TargetDeploymentID != purged || fallback.Revision != 0 {
				t.Fatalf("purged preparation must use ordinary refresh: %+v, %v", fallback, err)
			}
			if err := store.SetResponseCachePublicationOutcome(ctx, fallback, "failed", "response_ineligible", false); err != nil {
				t.Fatal(err)
			}
			expiring := newDeployment("production", 0, "rolling_out")
			prepare(expiring)
			promote(purged, expiring)
			queue()
			prepared, err = store.GetCacheDeploymentPublication(ctx, appID, expiring)
			if err != nil || prepared.State != "publishing" || prepared.PreparedAt.IsZero() {
				t.Fatalf("second preparation = %+v, %v", prepared, err)
			}
			if _, err := pool.Exec(ctx, "UPDATE response_cache_publications SET fresh_until = now(), retain_until = now() WHERE id = $1", prepared.ID); err != nil {
				t.Fatal(err)
			}
			queue()
			fallback, err = store.ClaimResponseCachePublication(ctx)
			if err != nil || fallback.TargetDeploymentID != expiring || fallback.RetryOfReceiptID != prepared.ID || fallback.Revision != 0 {
				t.Fatalf("expired publication must use ordinary refresh: %+v, %v", fallback, err)
			}
			if err := store.SetResponseCachePublicationOutcome(ctx, fallback, "failed", "response_ineligible", false); err != nil {
				t.Fatal(err)
			}

			changed := newDeployment("production", 0, "rolling_out")
			prepare(changed)
			plan.AllowWake = true
			if err := store.SaveCacheDeployPlan(ctx, appID, plan, preparedRoutes); err != nil {
				t.Fatal(err)
			}
			promote(expiring, changed)
			queue()
			fallback, err = store.ClaimResponseCachePublication(ctx)
			if err != nil || fallback.TargetDeploymentID != changed || !fallback.AllowWake || fallback.Revision != 0 {
				t.Fatalf("changed plan must use ordinary refresh: %+v, %v", fallback, err)
			}
			replacement = changed
		}) {
			return
		}
		if !t.Run("commit prepared cache with traffic or roll back both", func(t *testing.T) {
			rule := makeCacheRule("/api/promote-cache")
			if err := store.SaveCacheDeployPlan(ctx, appID, plan, []state.ResponseCachePublicationRoute{
				{RuleID: rule.ID, Path: rule.MatchPath, RuleUpdatedAt: rule.UpdatedAt},
			}); err != nil {
				t.Fatal(err)
			}
			saved, err := store.GetCacheDeployPlan(ctx, appID)
			if err != nil {
				t.Fatal(err)
			}
			target := newDeployment("production", 0, "complete")
			if _, err := pool.Exec(ctx, "UPDATE deployments SET rootfs_key = 'fixture/rootfs' WHERE id IN ($1, $2)", target, replacement); err != nil {
				t.Fatal(err)
			}
			viewKey := state.PublicRoutingViewKey{AppID: appID, AccountID: accountID, Scope: "production"}
			readStage := func() state.PublicRoutingView {
				t.Helper()
				views, err := store.ReadPublicRoutingViews(ctx, []state.PublicRoutingViewKey{viewKey})
				if err != nil || views[viewKey].Err != nil {
					t.Fatalf("read routing view: %+v, %v", views, err)
				}
				return views[viewKey].View
			}
			fence := func() (state.BindingPromotionFence, string) {
				t.Helper()
				baseline, err := store.GetCachePreparationBaseline(ctx, appID, target, saved.Version)
				if err != nil {
					t.Fatal(err)
				}
				stage := state.CacheStageIdentity{StageID: uuid.NewString(), AttemptID: uuid.NewString()}
				for _, peer := range []state.GatewayTrafficEpoch{first, second} {
					if err := store.ReportGatewayPolicyProgress(ctx, peer, state.GatewayPolicyCachePurge, baseline); err != nil {
						t.Fatal(err)
					}
				}
				expires, err := store.SaveCachePreparation(ctx, appID, target, saved.Version, baseline, []byte("captured release response"), time.Now().Add(time.Minute), true, stage)
				if err != nil || expires.IsZero() {
					t.Fatalf("prepare = %s, %v", expires, err)
				}
				revision, err := store.ReadBindingPromotionRevision(ctx, accountID, appID)
				if err != nil {
					t.Fatal(err)
				}
				return state.BindingPromotionFence{AppID: appID, AccountID: accountID, Scope: "production",
					DeploymentID: target, Revision: revision, PreparedCache: &state.PreparedCacheFence{StageID: stage.StageID, PlanVersion: saved.Version, ExpiresAt: expires}}, stage.AttemptID
			}
			assertPrivate := func() {
				t.Helper()
				noJob(target)
				if view := readStage(); view.CacheStageID != "" {
					t.Fatalf("uncommitted stage entered the public routing view: %+v", view)
				}
				for id, weight := range map[string]int{replacement: 100, target: 0} {
					got, err := store.DeploymentByID(ctx, id)
					if err != nil || got.TrafficPercent != weight {
						t.Fatalf("unexpected traffic for %s: %d, %v", id, got.TrafficPercent, err)
					}
				}
			}
			stageOn := func(peer state.GatewayTrafficEpoch, expected string) {
				t.Helper()
				stages, err := store.ListPendingCacheStages(ctx, peer)
				if err != nil || len(stages) != 1 || stages[0].ID != expected || string(stages[0].Payload) != "captured release response" {
					t.Fatalf("stages for %s = %+v, %v", peer.NodeName, stages, err)
				}
				if err := store.AcknowledgeCacheStage(ctx, peer, stages[0]); err != nil {
					t.Fatal(err)
				}
			}
			checkProgress := func(attempt string, want int) {
				t.Helper()
				p, err := store.ReadCacheStagingProgress(ctx, appID, target, attempt, true)
				if err != nil || !p.Prepared || p.ReadyGateways != want || p.ServingGateways != 2 {
					t.Fatalf("readiness = %+v, %v, want %d ready", p, err, want)
				}
			}
			stale, attempt := fence()
			checkProgress(attempt, 0)
			stageOn(first, stale.PreparedCache.StageID)
			checkProgress(attempt, 1)
			if _, err := store.PromoteDeploymentWithBindings(ctx, target, stale, replacement); !errors.Is(err, state.ErrPreparedCachePromotion) {
				t.Fatalf("promoted before every gateway was ready: %v", err)
			}
			assertPrivate()
			stageOn(second, stale.PreparedCache.StageID)
			checkProgress(attempt, 2)
			if _, err := store.CreateResponseCachePurge(ctx, appID, rule.MatchPath, ""); err != nil {
				t.Fatal(err)
			}
			if _, err := store.PromoteDeploymentWithBindings(ctx, target, stale, replacement); !errors.Is(err, state.ErrPreparedCachePromotion) {
				t.Fatalf("invalid preparation did not stop promotion: %v", err)
			}
			assertPrivate()

			current, attempt := fence()
			stageOn(first, current.PreparedCache.StageID)
			stageOn(second, current.PreparedCache.StageID)
			checkProgress(attempt, 2)
			newEpoch, err := store.RegisterGatewayTrafficEpoch(ctx, second.NodeName, uuid.NewString(), second.Generation)
			if err != nil {
				t.Fatal(err)
			}
			second = newEpoch
			if err := store.ReportGatewayTrafficRuntime(ctx, second, state.GatewayTrafficFeatures{RateCounterMode: "local", RetryCounterMode: "local"}); err != nil {
				t.Fatal(err)
			}
			if err := store.ReportCachePublicationSupport(ctx, second); err != nil {
				t.Fatal(err)
			}
			checkProgress(attempt, 1)
			if _, err := store.PromoteDeploymentWithBindings(ctx, target, current, replacement); !errors.Is(err, state.ErrPreparedCachePromotion) {
				t.Fatalf("stale boot acknowledged readiness: %v", err)
			}
			assertPrivate()
			cursor, err := store.LatestResponseCachePurgeID(ctx)
			if err != nil {
				t.Fatal(err)
			}
			if err := store.ReportGatewayPolicyProgress(ctx, second, state.GatewayPolicyCachePurge, cursor); err != nil {
				t.Fatal(err)
			}
			stageOn(second, current.PreparedCache.StageID)
			checkProgress(attempt, 2)
			if _, err := store.PromoteDeploymentWithBindings(ctx, target, current, uuid.NewString()); !errors.Is(err, state.ErrTrafficServingChanged) {
				t.Fatalf("ignored serving pin: %v", err)
			}
			assertPrivate()

			moved, err := store.PromoteDeploymentWithBindings(ctx, target, current, replacement)
			if err != nil || moved.FromPercent != 0 || moved.Deployment.TrafficPercent != 100 {
				t.Fatalf("prepared promotion = %+v, %v", moved, err)
			}
			got, err := store.GetCacheDeploymentPublication(ctx, appID, target)
			if err != nil || got.State != "publishing" || got.PreparedAt.IsZero() || got.CutoverAt.IsZero() || got.WokeApp {
				t.Fatalf("cache publish was not committed with traffic: %+v, %v", got, err)
			}
			view := readStage()
			if view.CacheStageID != current.PreparedCache.StageID || view.CacheStageRevision != got.Revision {
				t.Fatalf("public routing view did not carry the committed stage: %+v", view)
			}
			if data, err := store.ReadCommittedCacheStage(ctx, appID, target, view.CacheStageID, got.Revision); err != nil || string(data) != "captured release response" {
				t.Fatalf("committed stage recovery = %q, %v", data, err)
			}
			found, body, err := store.CachePublicationForRevision(ctx, got.Revision)
			if err != nil || !found || string(body) != "captured release response" {
				t.Fatalf("committed publication = %v, %q, %v", found, body, err)
			}
			if _, err := store.CreateResponseCachePurge(ctx, appID, rule.MatchPath, ""); err != nil {
				t.Fatal(err)
			}
			if data, err := store.ReadCommittedCacheStage(ctx, appID, target, view.CacheStageID, got.Revision); err != nil || len(data) != 0 {
				t.Fatalf("purged stage could recover from the committed cache: %q, %v", data, err)
			}
			if _, err := pool.Exec(ctx, "UPDATE response_cache_publications SET created_at = now() - interval '11 seconds' WHERE id = $1", got.ID); err != nil {
				t.Fatal(err)
			}
			regular := newDeployment("production", 0, "complete")
			if _, err := pool.Exec(ctx, "UPDATE deployments SET rootfs_key = 'fixture/regular' WHERE id = $1", regular); err != nil {
				t.Fatal(err)
			}
			baseline, err := store.GetCachePreparationBaseline(ctx, appID, regular, saved.Version)
			if err != nil {
				t.Fatal(err)
			}
			if _, err := store.SaveCachePreparation(ctx, appID, regular, saved.Version, baseline, []byte("unused prior preparation"), time.Now().Add(time.Minute), false); err != nil {
				t.Fatal(err)
			}
			revision, err := store.ReadBindingPromotionRevision(ctx, accountID, appID)
			if err != nil {
				t.Fatal(err)
			}
			if _, err := store.PromoteDeploymentWithBindings(ctx, regular, state.BindingPromotionFence{
				AccountID: accountID, AppID: appID, DeploymentID: regular, Scope: "production", Revision: revision, UseRegularCacheRefresh: true,
			}, target); err != nil {
				t.Fatal(err)
			}
			queue()
			receipt, err := store.GetCacheDeploymentPublication(ctx, appID, regular)
			if err != nil || receipt.Revision != 0 || !receipt.PreparedAt.IsZero() || receipt.CutoverAt.IsZero() {
				t.Fatalf("regular refresh used the prior preparation or lost its cutover timestamp: %+v, %v", receipt, err)
			}
			replacement = regular
		}) {
			return
		}
		if !t.Run("scheduled preparation follows the exact schedule and failure policy", func(t *testing.T) {
			rule := makeCacheRule("/api/scheduled-cache")
			if err := store.SaveCacheDeployPlan(ctx, appID, plan, []state.ResponseCachePublicationRoute{
				{RuleID: rule.ID, Path: rule.MatchPath, RuleUpdatedAt: rule.UpdatedAt},
			}); err != nil {
				t.Fatal(err)
			}
			saved, err := store.GetCacheDeployPlan(ctx, appID)
			if err != nil {
				t.Fatal(err)
			}
			now := time.Now().UTC()
			target := newDeployment("production", 0, "complete")
			if _, err := pool.Exec(ctx, "UPDATE deployments SET rootfs_key = 'fixture/schedule' WHERE id = $1", target); err != nil {
				t.Fatal(err)
			}
			scheduleFor := func(deployment, policy string) state.ScheduledRelease {
				t.Helper()
				sr, _, err := store.ScheduleRelease(ctx, state.ScheduledRelease{
					AccountID: accountID, AppID: appID, DeploymentID: deployment,
					ReleaseAt: now, ScheduledBy: "user:fixture",
					CachePreparation: api.ScheduledCachePreparation{PlanVersion: saved.Version, FailurePolicy: policy},
				}, "replaced", "schedule moved", now)
				if err != nil {
					t.Fatal(err)
				}
				return sr
			}
			claim := func(scheduleID string) string {
				t.Helper()
				id := uuid.NewString()
				if claimed, err := store.ClaimScheduledCachePreparation(ctx, scheduleID, id, now); err != nil || !claimed {
					t.Fatalf("claim = %v, %v", claimed, err)
				}
				if claimed, err := store.ClaimScheduledCachePreparation(ctx, scheduleID, uuid.NewString(), now); err != nil || claimed {
					t.Fatalf("duplicate claim = %v, %v", claimed, err)
				}
				return id
			}
			save := func(deployment, scheduleID, claimID string) (state.PreparedCacheFence, error) {
				t.Helper()
				baseline, err := store.GetCachePreparationBaseline(ctx, appID, deployment, saved.Version)
				if err != nil {
					t.Fatal(err)
				}
				for _, peer := range []state.GatewayTrafficEpoch{first, second} {
					if err := store.ReportGatewayPolicyProgress(ctx, peer, state.GatewayPolicyCachePurge, baseline); err != nil {
						t.Fatal(err)
					}
				}
				stage := state.CacheStageIdentity{StageID: uuid.NewString(), AttemptID: claimID, ScheduleID: scheduleID}
				expires, err := store.SaveCachePreparation(ctx, appID, deployment, saved.Version, baseline,
					[]byte("scheduled response"), time.Now().Add(time.Minute), true, stage)
				return state.PreparedCacheFence{StageID: stage.StageID, PlanVersion: saved.Version, ExpiresAt: expires}, err
			}
			assertUnchanged := func(sr state.ScheduledRelease, wantState string) {
				t.Helper()
				got, err := store.ScheduledRelease(ctx, sr.ID)
				if err != nil || got.State != wantState {
					t.Fatalf("schedule = %+v, %v, want %s", got, err, wantState)
				}
				for id, weight := range map[string]int{replacement: 100, target: 0} {
					d, err := store.DeploymentByID(ctx, id)
					if err != nil || d.TrafficPercent != weight {
						t.Fatalf("traffic on %s = %d, %v, want %d", id, d.TrafficPercent, err, weight)
					}
				}
				noJob(target)
			}

			original := scheduleFor(target, api.ScheduledCacheHold)
			originalClaim := claim(original.ID)
			originalFence, err := save(target, original.ID, originalClaim)
			if err != nil || originalFence.ExpiresAt.IsZero() {
				t.Fatalf("original preparation = %+v, %v", originalFence, err)
			}
			moved := scheduleFor(target, api.ScheduledCacheHold)
			assertUnchanged(original, state.ScheduledReleaseCancelled)
			if p, err := store.ReadCacheStagingProgress(ctx, appID, target, originalFence.StageID, false); err != nil || p.Prepared {
				t.Fatalf("moved schedule retained preparation: %+v, %v", p, err)
			}
			if _, err := save(target, original.ID, originalClaim); !errors.Is(err, state.ErrConflict) {
				t.Fatalf("stale capture after move: %v", err)
			}

			movedClaim := claim(moved.ID)
			fence, err := save(target, moved.ID, movedClaim)
			if err != nil {
				t.Fatal(err)
			}
			start := state.ScheduledReleaseStart{ScheduleID: moved.ID, DeploymentID: target, Now: now,
				Cache: &state.ScheduledReleaseCacheStart{ClaimID: movedClaim, Prepared: &fence}}
			if _, err := store.StartScheduledRelease(ctx, start); !errors.Is(err, state.ErrPreparedCachePromotion) {
				t.Fatalf("unchecked gateways allowed start: %v", err)
			}
			assertUnchanged(moved, state.ScheduledReleasePending)
			if _, err := store.StartScheduledRelease(ctx, state.ScheduledReleaseStart{
				ScheduleID: moved.ID, DeploymentID: target, Now: now,
				Cache: &state.ScheduledReleaseCacheStart{ClaimID: movedClaim, Detail: "cache unavailable"},
			}); !errors.Is(err, state.ErrPreparedCachePromotion) {
				t.Fatalf("hold schedule allowed fallback: %v", err)
			}
			if _, err := store.FinishScheduledRelease(ctx, moved.ID, state.ScheduledReleaseBlocked, api.CodeScheduledCacheHeld, "cache unavailable", now); err != nil {
				t.Fatal(err)
			}
			assertUnchanged(moved, state.ScheduledReleaseBlocked)
			if _, err := save(target, moved.ID, movedClaim); !errors.Is(err, state.ErrConflict) {
				t.Fatalf("stale capture after hold: %v", err)
			}

			cancelled := scheduleFor(target, api.ScheduledCacheHold)
			cancelledClaim := claim(cancelled.ID)
			cancelledFence, err := save(target, cancelled.ID, cancelledClaim)
			if err != nil {
				t.Fatal(err)
			}
			if _, err := store.FinishScheduledRelease(ctx, cancelled.ID, state.ScheduledReleaseCancelled, "cancelled", "cancelled by request", now); err != nil {
				t.Fatal(err)
			}
			if p, err := store.ReadCacheStagingProgress(ctx, appID, target, cancelledFence.StageID, false); err != nil || p.Prepared {
				t.Fatalf("cancelled schedule retained preparation: %+v, %v", p, err)
			}
			if _, err := store.StartScheduledRelease(ctx, state.ScheduledReleaseStart{
				ScheduleID: cancelled.ID, DeploymentID: target, Now: now,
				Cache: &state.ScheduledReleaseCacheStart{ClaimID: cancelledClaim, Prepared: &cancelledFence},
			}); !errors.Is(err, state.ErrNotFound) {
				t.Fatalf("cancelled cache schedule allowed start: %v", err)
			}
			assertUnchanged(cancelled, state.ScheduledReleaseCancelled)

			future := now.Add(api.ScheduledCacheCandidateStartLead)
			opted, _, err := store.ScheduleRelease(ctx, state.ScheduledRelease{
				AccountID: accountID, AppID: appID, DeploymentID: target, ReleaseAt: future, ScheduledBy: "user:fixture",
				CachePreparation: api.ScheduledCachePreparation{
					PlanVersion: saved.Version, FailurePolicy: api.ScheduledCacheRegularRefresh, StartCandidate: true,
				},
			}, "replaced", "schedule moved", now)
			if err != nil || !opted.CachePreparation.StartCandidate {
				t.Fatalf("opted-in schedule = %+v, %v", opted, err)
			}
			if candidates, err := store.ListScheduledCacheCandidateStarts(ctx, now.Add(-time.Second), 10); err != nil || len(candidates) != 0 {
				t.Fatalf("candidate listed before its start window: %+v, %v", candidates, err)
			}
			if candidates, err := store.ListScheduledCacheCandidateStarts(ctx, now, 10); err != nil || len(candidates) != 1 || candidates[0].ID != opted.ID {
				t.Fatalf("candidate list at start window = %+v, %v", candidates, err)
			}
			startClaim := uuid.NewString()
			if claimed, err := store.ClaimScheduledCacheCandidateStart(ctx, opted.ID, startClaim, now); err != nil || !claimed {
				t.Fatalf("candidate start claim = %v, %v", claimed, err)
			}
			if claimed, err := store.ClaimScheduledCacheCandidateStart(ctx, opted.ID, uuid.NewString(), now); err != nil || claimed {
				t.Fatalf("duplicate candidate start claim = %v, %v", claimed, err)
			}
			if allowed, err := store.ValidateScheduledCacheCandidateStart(ctx, opted.ID, startClaim, appID, target, saved.Version); err != nil || !allowed {
				t.Fatalf("start authority for exact release = %v, %v", allowed, err)
			}
			if allowed, err := store.ValidateScheduledCacheCandidateStart(ctx, opted.ID, startClaim, appID, replacement, saved.Version); err != nil || allowed {
				t.Fatalf("start authorized for a different release: %v, %v", allowed, err)
			}
			if recorded, err := store.RecordScheduledCacheCandidateStart(ctx, opted.ID, startClaim, api.ScheduledCacheCandidateFailed, "candidate start timed out"); err != nil || !recorded {
				t.Fatalf("record candidate start outcome = %v, %v", recorded, err)
			}
			if got, err := store.ScheduledRelease(ctx, opted.ID); err != nil || got.CacheCandidateStart != api.ScheduledCacheCandidateFailed ||
				got.CacheCandidateStartDetail != "candidate start timed out" {
				t.Fatalf("candidate start receipt = %+v, %v", got, err)
			}
			prepClaim := uuid.NewString()
			if claimed, err := store.ClaimScheduledCachePreparation(ctx, opted.ID, prepClaim, now); err != nil || claimed {
				t.Fatalf("cache cutover preparation admitted early: %v, %v", claimed, err)
			}
			if claimed, err := store.ClaimScheduledCachePreparation(ctx, opted.ID, prepClaim, future); err != nil || !claimed {
				t.Fatalf("cache cutover preparation at due time = %v, %v", claimed, err)
			}
			if _, err := store.StartScheduledRelease(ctx, state.ScheduledReleaseStart{
				ScheduleID: opted.ID, DeploymentID: target, Now: now,
				Cache: &state.ScheduledReleaseCacheStart{ClaimID: prepClaim, Detail: "candidate start timed out"},
			}); !errors.Is(err, state.ErrNotFound) {
				t.Fatalf("scheduled traffic admitted before release time: %v", err)
			}
			assertUnchanged(opted, state.ScheduledReleasePending)
			if _, err := store.FinishScheduledRelease(ctx, opted.ID, state.ScheduledReleaseCancelled, "cancelled", "cancelled by request", now); err != nil {
				t.Fatal(err)
			}
			if allowed, err := store.ValidateScheduledCacheCandidateStart(ctx, opted.ID, startClaim, appID, target, saved.Version); err != nil || allowed {
				t.Fatalf("cancelled schedule's start authority = %v, %v", allowed, err)
			}

			opted.ID = ""
			waking, _, err := store.ScheduleRelease(ctx, opted, "replaced", "schedule moved", now)
			if err != nil {
				t.Fatal(err)
			}
			wakingClaim := uuid.NewString()
			if claimed, err := store.ClaimScheduledCacheCandidateStart(ctx, waking.ID, wakingClaim, now); err != nil || !claimed {
				t.Fatalf("start claim before move = %v, %v", claimed, err)
			}
			scheduleFor(target, api.ScheduledCacheHold)
			if allowed, err := store.ValidateScheduledCacheCandidateStart(ctx, waking.ID, wakingClaim, appID, target, saved.Version); err != nil || allowed {
				t.Fatalf("moved schedule's start authority = %v, %v", allowed, err)
			}
			if recorded, err := store.RecordScheduledCacheCandidateStart(ctx, waking.ID, wakingClaim, api.ScheduledCacheCandidateStarted, ""); err != nil || recorded {
				t.Fatalf("old candidate worker completed a moved schedule: %v, %v", recorded, err)
			}

			prestageNow := time.Now().UTC()
			readyAt := prestageNow.Add(20 * time.Second)
			ready, _, err := store.ScheduleRelease(ctx, state.ScheduledRelease{
				AccountID: accountID, AppID: appID, DeploymentID: target, ReleaseAt: readyAt, ScheduledBy: "user:fixture",
				CachePreparation: api.ScheduledCachePreparation{PlanVersion: saved.Version, FailurePolicy: api.ScheduledCacheHold},
			}, "replaced", "schedule moved", prestageNow)
			if err != nil {
				t.Fatal(err)
			}
			if items, err := store.ListScheduledCachePrestages(ctx, prestageNow.Add(-20*time.Second), 10); err != nil || len(items) != 0 {
				t.Fatalf("prestage visible before its window: %+v, %v", items, err)
			}
			if items, err := store.ListScheduledCachePrestages(ctx, prestageNow, 10); err != nil || len(items) != 1 || items[0].ID != ready.ID {
				t.Fatalf("prestage list = %+v, %v", items, err)
			}
			earlyClaim := uuid.NewString()
			if ok, err := store.ClaimScheduledCachePrestage(ctx, ready.ID, earlyClaim, prestageNow); err != nil || !ok {
				t.Fatalf("claim advance preparation = %v, %v", ok, err)
			}
			fence, err = save(target, ready.ID, earlyClaim)
			if err != nil || fence.ExpiresAt.IsZero() {
				t.Fatalf("preparation = %+v, %v", fence, err)
			}
			if err := store.ReleaseScheduledCachePreparationClaim(ctx, ready.ID, earlyClaim); err != nil {
				t.Fatal(err)
			}
			if ok, err := store.ClaimScheduledCachePrestage(ctx, ready.ID, uuid.NewString(), prestageNow); err != nil || ok {
				t.Fatalf("duplicate advance claim = %v, %v", ok, err)
			}
			stage, err := store.ReadScheduledCacheStage(ctx, ready)
			if err != nil || !stage.Prestaged || stage.Fence.StageID != fence.StageID || stage.Progress.ReadyGateways != 0 {
				t.Fatalf("preparation progress before staging = %+v, %v", stage, err)
			}
			readyClaim := uuid.NewString()
			if ok, err := store.ClaimScheduledCachePreparation(ctx, ready.ID, readyClaim, readyAt); err != nil || !ok {
				t.Fatalf("claim due preparation = %v, %v", ok, err)
			}
			start = state.ScheduledReleaseStart{ScheduleID: ready.ID, DeploymentID: target, Now: prestageNow,
				Cache: &state.ScheduledReleaseCacheStart{ClaimID: readyClaim, Prepared: &fence, Prestaged: true}}
			if _, err := store.StartScheduledRelease(ctx, start); !errors.Is(err, state.ErrNotFound) {
				t.Fatalf("advance preparation moved traffic early: %v", err)
			}
			start.Now = readyAt
			if _, err := store.StartScheduledRelease(ctx, start); !errors.Is(err, state.ErrPreparedCachePromotion) {
				t.Fatalf("advance preparation skipped the current fleet check: %v", err)
			}
			assertUnchanged(ready, state.ScheduledReleasePending)
			for _, peer := range []state.GatewayTrafficEpoch{first, second} {
				stages, err := store.ListPendingCacheStages(ctx, peer)
				if err != nil || len(stages) != 1 || stages[0].ID != fence.StageID {
					t.Fatalf("stages = %+v, %v", stages, err)
				}
				if err := store.AcknowledgeCacheStage(ctx, peer, stages[0]); err != nil {
					t.Fatal(err)
				}
			}
			stage, err = store.ReadScheduledCacheStage(ctx, ready)
			if err != nil || !stage.Progress.AllReady() || stage.Progress.ServingGateways != 2 {
				t.Fatalf("preparation progress after staging = %+v, %v", stage, err)
			}
			if d, err := store.StartScheduledRelease(ctx, start); err != nil || d.TrafficPercent != 100 {
				t.Fatalf("prepared start = %+v, %v", d, err)
			}
			if sr, err := store.ScheduledRelease(ctx, ready.ID); err != nil || sr.State != state.ScheduledReleaseStarted || sr.CacheOutcome != api.ScheduledCachePrepared || !sr.CacheUsedPrestage || sr.StartedAt == nil || sr.StartedAt.Before(sr.ReleaseAt) {
				t.Fatalf("prepared outcome = %+v, %v", sr, err)
			}
			published, err := store.GetCacheDeploymentPublication(ctx, appID, target)
			if err != nil || published.PreparedAt.IsZero() || published.CutoverAt.IsZero() || published.WokeApp {
				t.Fatalf("prepared publication = %+v, %v", published, err)
			}

			regular := newDeployment("production", 0, "complete")
			if _, err := pool.Exec(ctx, "UPDATE deployments SET rootfs_key = 'fixture/fallback' WHERE id = $1", regular); err != nil {
				t.Fatal(err)
			}
			fallback := scheduleFor(regular, api.ScheduledCacheRegularRefresh)
			fallbackClaim := claim(fallback.ID)
			fence, err = save(regular, fallback.ID, fallbackClaim)
			if err != nil {
				t.Fatal(err)
			}
			if err := store.RecordScheduledCacheCutoverDelay(ctx, fallback.ID, api.ScheduledCacheDelayCandidate); err != nil {
				t.Fatal(err)
			}
			start = state.ScheduledReleaseStart{ScheduleID: fallback.ID, DeploymentID: regular, Now: now.Add(10 * time.Second),
				Cache: &state.ScheduledReleaseCacheStart{ClaimID: fallbackClaim, Detail: "cache unavailable", PreparedAtCutover: true}}
			if d, err := store.StartScheduledRelease(ctx, start); err != nil || d.TrafficPercent != 100 {
				t.Fatalf("regular start = %+v, %v", d, err)
			}
			if sr, err := store.ScheduledRelease(ctx, fallback.ID); err != nil || sr.State != state.ScheduledReleaseStarted ||
				sr.CacheOutcome != api.ScheduledCacheRegularRefresh || sr.CacheDetail != "cache unavailable" ||
				sr.CacheCutoverDelayReason != api.ScheduledCacheDelayCandidate {
				t.Fatalf("regular outcome = %+v, %v", sr, err)
			}
			if p, err := store.ReadCacheStagingProgress(ctx, appID, regular, fence.StageID, false); err != nil || p.Prepared {
				t.Fatalf("fallback retained preparation: %+v, %v", p, err)
			}
			queue()
			if job, err := store.GetCacheDeploymentPublication(ctx, appID, regular); err != nil || job.Revision != 0 || !job.PreparedAt.IsZero() {
				t.Fatalf("scheduled regular refresh = %+v, %v", job, err)
			}
			replacement = regular
		}) {
			return
		}
		if !t.Run("final canary preserves the split until cache cutover", func(t *testing.T) {
			rule := makeCacheRule("/api/canary-cache")
			routes := []state.ResponseCachePublicationRoute{{RuleID: rule.ID, Path: rule.MatchPath, RuleUpdatedAt: rule.UpdatedAt}}
			savePlan := func(policy string) {
				t.Helper()
				plan.CanaryPreparationPolicy = policy
				if err := store.SaveCacheDeployPlan(ctx, appID, plan, routes); err != nil {
					t.Fatal(err)
				}
			}
			newCanary := func() string {
				t.Helper()
				// The fixture advances canaries immediately. Account for the
				// publication cooldown that elapses between real cutovers.
				if _, err := pool.Exec(ctx, `UPDATE response_cache_publications
					SET created_at = least(created_at, clock_timestamp() - interval '11 seconds'),
					    published_at = CASE WHEN published_at IS NOT NULL
					        THEN least(published_at, clock_timestamp() - interval '11 seconds') END
					WHERE target_deployment_id = $1`, replacement); err != nil {
					t.Fatal(err)
				}
				target := newDeployment("production", 10, "rolling_out")
				if _, err := pool.Exec(ctx, "UPDATE deployments SET traffic_percent = 90 WHERE id = $1", replacement); err != nil {
					t.Fatal(err)
				}
				if _, err := pool.Exec(ctx, `UPDATE deployments SET canary_step = 0, canary_total_steps = 3,
					canary_step_started_at = clock_timestamp(), rootfs_key = 'fixture/canary' WHERE id = $1`, target); err != nil {
					t.Fatal(err)
				}
				return target
			}
			enterFinalStage := func(target string) {
				t.Helper()
				if dep, _, err := store.AdvanceCanary(ctx, target, state.CanaryAdvanceParams{ExpectedStep: 0, TrafficPercent: 50}); err != nil || dep.TrafficPercent != 50 {
					t.Fatalf("earlier step = %+v, %v", dep, err)
				}
				if _, err := store.ClaimCanaryCachePreparation(ctx); !errors.Is(err, state.ErrNotFound) {
					t.Fatalf("earlier step queued preparation: %v", err)
				}
			}
			final := state.CanaryAdvanceParams{ExpectedStep: 1, TrafficPercent: 100}
			queueFinal := func(target string, params state.CanaryAdvanceParams) state.CanaryCacheWork {
				t.Helper()
				if _, _, err := store.AdvanceCanary(ctx, target, params); !errors.Is(err, state.ErrCanaryCachePreparing) {
					t.Fatalf("final step did not queue preparation: %v", err)
				}
				work, err := store.ClaimCanaryCachePreparation(ctx)
				if err != nil || work.DeploymentID != target || work.Step != 1 {
					t.Fatalf("claim = %+v, %v", work, err)
				}
				return work
			}
			assertSplit := func(candidate string) {
				t.Helper()
				for _, id := range []string{replacement, candidate} {
					got, err := store.DeploymentByID(ctx, id)
					if err != nil || got.TrafficPercent != 50 {
						t.Fatalf("split changed during preparation: %+v, %v", got, err)
					}
				}
				noJob(candidate)
			}
			prestage := func(deployment string) state.CanaryCacheWork {
				t.Helper()
				candidates, err := store.ListCanaryCachePrestageCandidates(ctx, "", 32)
				if err != nil || len(candidates) != 1 || candidates[0].Deployment.ID != deployment {
					t.Fatalf("prestage candidates = %+v, %v", candidates, err)
				}
				if err := store.QueueCanaryCachePrestage(ctx, candidates[0]); err != nil {
					t.Fatal(err)
				}
				if err := store.QueueCanaryCachePrestage(ctx, candidates[0]); !errors.Is(err, state.ErrNotFound) {
					t.Fatalf("duplicate prestage = %v", err)
				}
				assertSplit(deployment)
				work, err := store.ClaimCanaryCachePreparation(ctx)
				if err != nil || work.DeploymentID != deployment {
					t.Fatalf("claim prestage = %+v, %v", work, err)
				}
				return work
			}
			readPreparation := func(id string) *api.CanaryCachePreparation {
				t.Helper()
				dep, err := store.DeploymentByID(ctx, id)
				if err != nil {
					t.Fatal(err)
				}
				got, err := store.CanaryCachePreparation(ctx, dep)
				if err != nil {
					t.Fatal(err)
				}
				return got
			}
			capture := func(work state.CanaryCacheWork) {
				t.Helper()
				if _, err := store.GetCachePreparationBaseline(ctx, work.AppID, work.DeploymentID, work.PlanVersion); !errors.Is(err, state.ErrConflict) {
					t.Fatalf("parked preparation accepted a partial canary: %v", err)
				}
				if _, err := store.GetCanaryCachePreparationBaseline(ctx, work.AppID, work.DeploymentID, work.PlanVersion, work.AttemptID, 0); !errors.Is(err, state.ErrConflict) {
					t.Fatalf("accepted a different stage: %v", err)
				}
				baseline, err := store.GetCanaryCachePreparationBaseline(ctx, work.AppID, work.DeploymentID, work.PlanVersion, work.AttemptID, work.Step)
				if err != nil {
					t.Fatal(err)
				}
				stage := state.CacheStageIdentity{StageID: uuid.NewString(), AttemptID: work.AttemptID, CanaryStep: &work.Step}
				fresh, err := store.SaveCachePreparation(ctx, work.AppID, work.DeploymentID, work.PlanVersion, baseline, []byte("canary cache body"), time.Now().Add(time.Minute), true, stage)
				if err != nil || fresh.IsZero() {
					t.Fatalf("prepare failed: %s, %v", fresh, err)
				}
				for _, peer := range []state.GatewayTrafficEpoch{first, second} {
					// A real serving gateway refreshes its observation throughout the rollout.
					if err := store.ReportGatewayTrafficRuntime(ctx, peer, state.GatewayTrafficFeatures{RateCounterMode: "local", RetryCounterMode: "local"}); err != nil {
						t.Fatal(err)
					}
					if err := store.ReportGatewayPolicyProgress(ctx, peer, state.GatewayPolicyCachePurge, baseline); err != nil {
						t.Fatal(err)
					}
					if err := store.ReportCachePublicationSupport(ctx, peer); err != nil {
						t.Fatal(err)
					}
					stages, err := store.ListPendingCacheStages(ctx, peer)
					if err != nil || len(stages) != 1 || stages[0].ID != stage.StageID {
						t.Fatalf("pending stages = %+v, %v", stages, err)
					}
					if err := store.AcknowledgeCacheStage(ctx, peer, stages[0]); err != nil {
						t.Fatal(err)
					}
				}
				if err := store.FinishCanaryCachePreparation(ctx, work, state.PreparedCacheFence{
					StageID: stage.StageID, PlanVersion: work.PlanVersion, ExpiresAt: fresh,
				}, ""); err != nil {
					t.Fatal(err)
				}
			}

			totalBefore, heldBefore, err := store.CanaryCacheFinalStepStats(ctx)
			if err != nil {
				t.Fatal(err)
			}
			savePlan(api.CanaryCachePolicyHold)
			ready := newCanary()
			early, err := store.ClaimCanaryCachePreflight(ctx, "", "")
			if err != nil || early.DeploymentID != ready || early.Step != 0 {
				t.Fatalf("first-stage check = %+v, %v", early, err)
			}
			if _, err := store.ClaimCanaryCachePreflight(ctx, ready, early.PlanVersion); !errors.Is(err, state.ErrNotFound) {
				t.Fatalf("manual check acquired a second lease: %v", err)
			}
			report := api.DeploymentCachePreflight{
				DeploymentID: ready, PlanVersion: early.PlanVersion, Host: plan.Host, CheckedAt: time.Now().UTC(),
				Routes: []api.DeploymentCachePreflightRoute{{Path: rule.MatchPath, Result: api.CachePreflightNeedsAttention, Reason: "sets_cookie", HTTPStatus: 200}},
			}
			if err := store.FinishCanaryCachePreflight(ctx, early, &report, false); err != nil {
				t.Fatal(err)
			}
			if got, err := store.ReadCanaryCachePreflight(ctx, ready); err != nil || len(got.Routes) != 1 || got.Routes[0] != report.Routes[0] {
				t.Fatalf("saved first-stage check = %+v, %v", got, err)
			}
			if _, err := store.ClaimCanaryCachePreflight(ctx, "", ""); !errors.Is(err, state.ErrNotFound) {
				t.Fatalf("automatic check repeated an actionable result: %v", err)
			}
			noJob(ready)
			if dep, err := store.DeploymentByID(ctx, ready); err != nil || dep.TrafficPercent != 10 {
				t.Fatalf("early check moved traffic: %+v, %v", dep, err)
			}
			if _, err := pool.Exec(ctx, "UPDATE canary_cache_preflights SET started_at = clock_timestamp() - interval '6 seconds' WHERE deployment_id = $1", ready); err != nil {
				t.Fatal(err)
			}
			rerun, err := store.ClaimCanaryCachePreflight(ctx, ready, early.PlanVersion)
			if err != nil || rerun.AttemptID == early.AttemptID {
				t.Fatalf("manual rerun = %+v, %v", rerun, err)
			}
			enterFinalStage(ready)
			if err := store.FinishCanaryCachePreflight(ctx, rerun, &report, false); !errors.Is(err, state.ErrConflict) {
				t.Fatalf("a stale stage wrote its result: %v", err)
			}
			earlyPreparation := prestage(ready)
			if err := store.FinishCanaryCachePreparation(ctx, earlyPreparation, state.PreparedCacheFence{}, "early response unavailable"); err != nil {
				t.Fatal(err)
			}
			if got := readPreparation(ready); got.State != "failed" || !got.Prestaged || got.ChecksPassedAt != nil || got.HoldID != "" || got.HeldAt != nil {
				t.Fatalf("speculative failure became a hold: %+v", got)
			}
			if total, held, err := store.CanaryCacheFinalStepStats(ctx); err != nil || total != totalBefore || held != heldBefore {
				t.Fatalf("speculative failure counted toward hold rate: %d total, %d held, %v", total, held, err)
			}
			due, err := store.DueReleaseApprovalEvents(ctx, time.Now(), 20)
			if err != nil {
				t.Fatal(err)
			}
			for _, notice := range due {
				if notice.DeploymentID == ready {
					t.Fatalf("speculative failure alerted: %+v", notice)
				}
			}
			work := queueFinal(ready, final)
			if work.AttemptID == earlyPreparation.AttemptID {
				t.Fatal("the guarded capture reused a failed speculative attempt")
			}
			assertSplit(ready)
			if err := store.FinishCanaryCachePreparation(ctx, work, state.PreparedCacheFence{}, "candidate response failed"); err != nil {
				t.Fatal(err)
			}
			var held *state.CanaryCacheHeldError
			if _, _, err := store.AdvanceCanary(ctx, ready, final); !errors.As(err, &held) || held.Detail != "candidate response failed" {
				t.Fatalf("cache failure did not hold: %v", err)
			}
			assertSplit(ready)
			holdReceipt := func(id string) *api.CanaryCachePreparation {
				t.Helper()
				candidate, err := store.DeploymentByID(ctx, id)
				if err != nil {
					t.Fatal(err)
				}
				receipt, err := store.CanaryCachePreparation(ctx, candidate)
				if err != nil || receipt.HoldID == "" || receipt.HeldAt == nil {
					t.Fatalf("actionable cache hold = %+v, %v", receipt, err)
				}
				return receipt
			}
			choose := func(holdID, action string, receipt *api.CanaryCachePreparation) state.CanaryAdvanceParams {
				params := final
				params.CacheRecovery = &api.CanaryCacheRecovery{HoldID: holdID, Action: action}
				params.Audit.Actor = "account:" + accountID
				params.CacheCutover = receipt
				return params
			}
			receipt := holdReceipt(ready)
			checkNotices := func(id, detail string) []state.ReleaseApprovalEvent {
				t.Helper()
				due, err := store.DueReleaseApprovalEvents(ctx, time.Now(), 20)
				if err != nil {
					t.Fatal(err)
				}
				var notices []state.ReleaseApprovalEvent
				for _, notice := range due {
					if notice.DeploymentID != id {
						continue
					}
					var payload alertchannels.ReleaseNotice
					if err := json.Unmarshal(notice.Payload, &payload); err != nil {
						t.Fatal(err)
					}
					if len(notice.ChannelIDs) != 1 || payload.Event != alertchannels.EventCanaryCacheHeld ||
						payload.TrafficPercent != 50 || !strings.Contains(payload.Detail, detail) {
						t.Fatalf("hold notice = %+v, payload %+v", notice, payload)
					}
					notices = append(notices, notice)
				}
				if len(notices) != len(plan.NotificationChannelIDs) || len(notices) == 0 {
					t.Fatalf("hold notices = %+v want one per selected channel %+v", notices, plan.NotificationChannelIDs)
				}
				return notices
			}
			checkNotices(ready, receipt.Detail)
			var retryReceipt api.CanaryCachePreparation
			retry := choose(receipt.HoldID, api.CanaryCacheRecoveryRetry, &retryReceipt)
			if dep, _, err := store.AdvanceCanary(ctx, ready, retry); err != nil || dep.TrafficPercent != 50 ||
				retryReceipt.State != "queued" || retryReceipt.RecoveryAction != api.CanaryCacheRecoveryRetry ||
				retryReceipt.RecoveryActor != retry.Audit.Actor || !retryReceipt.HeldAt.Equal(*receipt.HeldAt) {
				t.Fatalf("retry choice = %+v, %+v, %v", dep, retryReceipt, err)
			}
			if _, _, err := store.AdvanceCanary(ctx, ready, retry); !errors.Is(err, state.ErrCanaryCacheHoldChanged) {
				t.Fatalf("duplicate retry was not refused: %v", err)
			}
			retried, err := store.ClaimCanaryCachePreparation(ctx)
			if err != nil || retried.AttemptID == work.AttemptID || retried.DeploymentID != ready {
				t.Fatalf("retry claim = %+v, %v", retried, err)
			}
			if err := store.FinishCanaryCachePreparation(ctx, retried, state.PreparedCacheFence{}, "another attempt failed"); err != nil {
				t.Fatal(err)
			}
			checkNotices(ready, receipt.Detail)
			if _, _, err := store.AdvanceCanary(ctx, ready, retry); !errors.Is(err, state.ErrCanaryCacheHoldChanged) {
				t.Fatalf("a newer hold accepted the earlier choice: %v", err)
			}
			retry.CacheRecovery.HoldID = holdReceipt(ready).HoldID
			if _, _, err := store.AdvanceCanary(ctx, ready, retry); err != nil {
				t.Fatal(err)
			}
			retried, err = store.ClaimCanaryCachePreparation(ctx)
			if err != nil || retried.DeploymentID != ready {
				t.Fatalf("second retry claim = %+v, %v", retried, err)
			}
			capture(retried)
			assertSplit(ready)
			dep, _, err := store.AdvanceCanary(ctx, ready, final)
			if err != nil || dep.TrafficPercent != 100 || dep.RolloutState != "complete" {
				t.Fatalf("prepared cutover = %+v, %v, receipt %+v", dep, err, readPreparation(ready))
			}
			outcome, err := store.CanaryCachePreparation(ctx, dep)
			if err != nil || outcome.State != "prepared" || outcome.ReadyAt == nil || outcome.CutoverAt == nil {
				t.Fatalf("prepared timeline = %+v, %v", outcome, err)
			}
			published, err := store.GetCacheDeploymentPublication(ctx, appID, ready)
			if err != nil || published.PreparedAt.IsZero() || published.CutoverAt.IsZero() || published.WokeApp {
				t.Fatalf("prepared publication = %+v, %v", published, err)
			}
			replacement = ready

			warm := newCanary()
			enterFinalStage(warm)
			capture(prestage(warm))
			beforeChecks := readPreparation(warm)
			if beforeChecks.State != "ready" || !beforeChecks.Prestaged || beforeChecks.ChecksPassedAt != nil ||
				beforeChecks.FreshUntil == nil || beforeChecks.ReadyAt == nil {
				t.Fatalf("prestaged receipt before checks = %+v", beforeChecks)
			}
			checksPending := final
			checksPending.RequireCanaryStageElapsed = true
			checksPending.CanaryStageDuration = time.Hour
			if _, _, err := store.AdvanceCanary(ctx, warm, checksPending); !errors.Is(err, state.ErrCanaryStageNotElapsed) {
				t.Fatalf("prestaging bypassed the final-stage dwell: %v", err)
			}
			assertSplit(warm)
			dep, _, err = store.AdvanceCanary(ctx, warm, final)
			if err != nil || dep.TrafficPercent != 100 {
				t.Fatalf("prestaged release cutover = %+v, %v, receipt %+v", dep, err, readPreparation(warm))
			}
			if got := readPreparation(warm); got.State != "prepared" || !got.Prestaged || got.ChecksPassedAt == nil ||
				got.ReadyAt == nil || got.ReadyAt.After(*got.ChecksPassedAt) || got.CutoverAt == nil ||
				got.CutoverAt.Before(*got.ChecksPassedAt) {
				t.Fatalf("prestaged cutover receipt = %+v", got)
			}
			replacement = warm

			operatorFallback := newCanary()
			enterFinalStage(operatorFallback)
			oldWork := prestage(operatorFallback)
			capture(oldWork)
			if _, err := pool.Exec(ctx, `UPDATE canary_cache_preparations
				SET fresh_until = clock_timestamp() - interval '1 second' WHERE deployment_id = $1`, operatorFallback); err != nil {
				t.Fatal(err)
			}
			fallbackWork := queueFinal(operatorFallback, final)
			if got := readPreparation(operatorFallback); got.Prestaged || got.HoldID != "" || got.ChecksPassedAt == nil ||
				fallbackWork.AttemptID == oldWork.AttemptID {
				t.Fatalf("expired prestage did not request a fresh guarded attempt: %+v", got)
			}
			assertSplit(operatorFallback)
			capture(fallbackWork)
			if _, err := pool.Exec(ctx, `UPDATE canary_cache_preparations
				SET fresh_until = clock_timestamp() - interval '1 second' WHERE deployment_id = $1`, operatorFallback); err != nil {
				t.Fatal(err)
			}
			if _, _, err := store.AdvanceCanary(ctx, operatorFallback, final); !errors.Is(err, state.ErrCanaryCachePreparing) {
				t.Fatalf("expired preparation did not hold: %v", err)
			}
			assertSplit(operatorFallback)
			receipt = holdReceipt(operatorFallback)
			if receipt.FreshUntil == nil || !strings.Contains(receipt.Detail, "expired at") {
				t.Fatalf("expired preparation = %+v", receipt)
			}
			notices := checkNotices(operatorFallback, "expired at")
			if claimed, err := store.ClaimCacheRefreshFailureNotice(ctx, notices[0].ID); err != nil || !claimed {
				t.Fatalf("hold notice claim = %t, %v", claimed, err)
			}
			if claimed, err := store.ClaimCacheRefreshFailureNotice(ctx, notices[0].ID); err != nil || claimed {
				t.Fatalf("duplicate hold notice claim = %t, %v", claimed, err)
			}
			var fallbackReceipt api.CanaryCachePreparation
			choice := choose(receipt.HoldID, api.CanaryCacheRecoveryRefresh, &fallbackReceipt)
			if _, _, err := store.AdvanceCanary(ctx, operatorFallback, choice); err != nil ||
				fallbackReceipt.State != "failed" || fallbackReceipt.HoldID != "" || fallbackReceipt.RecoveryAction != api.CanaryCacheRecoveryRefresh {
				t.Fatalf("regular refresh choice = %+v, %v", fallbackReceipt, err)
			}
			assertSplit(operatorFallback)
			for _, n := range notices[1:] {
				if claimed, err := store.ClaimCacheRefreshFailureNotice(ctx, n.ID); err != nil || claimed {
					t.Fatalf("resolved hold notice claim = %t, %v", claimed, err)
				}
			}
			if _, _, err := store.AdvanceCanary(ctx, operatorFallback, choice); !errors.Is(err, state.ErrCanaryCacheHoldChanged) {
				t.Fatalf("duplicate fallback was not refused: %v", err)
			}
			if _, _, err := store.AdvanceCanary(ctx, operatorFallback, final); !errors.Is(err, state.ErrCanaryCachePreparing) {
				t.Fatalf("manual advance applied the selected fallback: %v", err)
			}
			worker := final
			worker.RequireSafeReleaseLease = true
			if _, _, err := store.AdvanceCanary(ctx, operatorFallback, worker); !errors.Is(err, state.ErrSafeReleaseLeaseUnavailable) {
				t.Fatalf("unleased worker applied fallback: %v", err)
			}
			if err := store.StampSafeReleaseWorkerLease(ctx, time.Minute); err != nil {
				t.Fatal(err)
			}
			worker.RequireCanaryStageElapsed = true
			worker.CanaryStageDuration = time.Hour
			if _, _, err := store.AdvanceCanary(ctx, operatorFallback, worker); !errors.Is(err, state.ErrCanaryStageNotElapsed) {
				t.Fatalf("worker skipped the configured dwell: %v", err)
			}
			assertSplit(operatorFallback)
			worker.RequireCanaryStageElapsed = false
			dep, _, err = store.AdvanceCanary(ctx, operatorFallback, worker)
			if err != nil || dep.TrafficPercent != 100 {
				t.Fatalf("guarded worker cutover = %+v, %v", dep, err)
			}
			outcome, err = store.CanaryCachePreparation(ctx, dep)
			if err != nil || outcome.State != "regular_refresh" || outcome.Policy != "hold" ||
				outcome.RecoveryAction != api.CanaryCacheRecoveryRefresh || outcome.CutoverAt == nil ||
				outcome.HeldAt == nil || !outcome.CutoverAt.After(*outcome.HeldAt) {
				t.Fatalf("operator fallback timeline = %+v, %v", outcome, err)
			}
			queue()
			if published, err := store.GetCacheDeploymentPublication(ctx, appID, operatorFallback); err != nil || !published.PreparedAt.IsZero() {
				t.Fatalf("operator fallback published a stale batch: %+v, %v", published, err)
			}
			replacement = operatorFallback

			savePlan(api.CanaryCachePolicyRegularRefresh)
			fallback := newCanary()
			enterFinalStage(fallback)
			capture(queueFinal(fallback, final))
			if _, err := store.CreateResponseCachePurge(ctx, appID, rule.MatchPath, ""); err != nil {
				t.Fatal(err)
			}
			if _, _, err := store.AdvanceCanary(ctx, fallback, final); !errors.Is(err, state.ErrCanaryCachePreparing) {
				t.Fatalf("purged preparation published: %v", err)
			}
			assertSplit(fallback)
			dep, _, err = store.AdvanceCanary(ctx, fallback, final)
			if err != nil || dep.TrafficPercent != 100 {
				t.Fatalf("regular refresh cutover = %+v, %v", dep, err)
			}
			outcome, err = store.CanaryCachePreparation(ctx, dep)
			if err != nil || outcome.State != "regular_refresh" || outcome.CutoverAt == nil || outcome.Detail == "" {
				t.Fatalf("regular refresh timeline = %+v, %v", outcome, err)
			}
			queue()
			if published, err := store.GetCacheDeploymentPublication(ctx, appID, fallback); err != nil || !published.PreparedAt.IsZero() {
				t.Fatalf("fallback published a stale batch: %+v, %v", published, err)
			}
			replacement = fallback

			legacy := newCanary()
			enterFinalStage(legacy)
			if _, err := pool.Exec(ctx, "UPDATE deployments SET canary_step = 2 WHERE id = $1", legacy); err != nil {
				t.Fatal(err)
			}
			dep, _, err = store.AdvanceCanary(ctx, legacy, state.CanaryAdvanceParams{ExpectedStep: 2, TrafficPercent: 100})
			if err != nil || dep.TrafficPercent != 100 {
				t.Fatalf("legacy terminal sentinel could not complete: %+v, %v", dep, err)
			}
			if _, err := store.CanaryCachePreparation(ctx, dep); !errors.Is(err, state.ErrNotFound) {
				t.Fatalf("legacy terminal sentinel queued preparation: %v", err)
			}
			replacement = legacy
			total, heldCount, err := store.CanaryCacheFinalStepStats(ctx)
			if err != nil || total != totalBefore+4 || heldCount != heldBefore+2 {
				t.Fatalf("final-step cohort counts = %d total and %d held, %v", total, heldCount, err)
			}
		}) {
			return
		}
		if !t.Run("rollback restores only its exact fresh snapshot then falls back after purge", func(t *testing.T) {
			const maxAge = api.ResponseCacheMaxAgeMaxSeconds
			rule, err := store.CreateEdgeRule(ctx, state.CreateEdgeRuleParams{
				AppID: appID, AccountID: accountID, MatchHost: "@app", MatchPath: "/api/rollback-pricing", Enabled: true,
				Kind: state.EdgeRuleKindCache, Action: state.EdgeRuleAction{Cache: &state.EdgeRuleCacheAction{MaxAgeSeconds: maxAge}},
			})
			if err != nil {
				t.Fatal(err)
			}
			routes := []state.ResponseCachePublicationRoute{{RuleID: rule.ID, Path: rule.MatchPath, RuleUpdatedAt: rule.UpdatedAt}}
			plan := api.CacheDeployPlan{Enabled: true, Host: initial.Host, RetainPrevious: true}
			if err := store.SaveCacheDeployPlan(ctx, appID, plan, routes); err != nil {
				t.Fatal(err)
			}
			report := func(revision int64) {
				t.Helper()
				for _, peer := range []state.GatewayTrafficEpoch{first, second} {
					if err := store.ReportGatewayTrafficRuntime(ctx, peer, state.GatewayTrafficFeatures{RateCounterMode: "local", RetryCounterMode: "local"}); err != nil {
						t.Fatal(err)
					}
					if err := store.ReportGatewayPolicyProgress(ctx, peer, state.GatewayPolicyCachePurge, revision); err != nil {
						t.Fatal(err)
					}
					if err := store.AcknowledgeCachePublication(ctx, peer, revision); err != nil {
						t.Fatal(err)
					}
					if err := store.ReportCachePublicationSupport(ctx, peer); err != nil {
						t.Fatal(err)
					}
				}
			}
			publish := func(deployment string, prepared bool) (state.ResponseCachePublication, time.Time) {
				t.Helper()
				queue()
				p, err := store.ClaimResponseCachePublication(ctx)
				if err != nil || p.TargetDeploymentID != deployment {
					t.Fatalf("queued release = %+v, %v", p, err)
				}
				captured := time.Now().UTC().Truncate(time.Microsecond)
				expires := captured.Add(time.Duration(maxAge) * time.Second)
				version, productionHost := state.CachePublicationRecordVersion, ""
				if prepared {
					expires = captured.Add(time.Minute)
					version, productionHost = state.CachePublicationProductionRecordVersion, plan.Host
				}
				data, err := json.Marshal(map[string]any{
					"version": version, "stored_at": captured, "production_host": productionHost, "status_code": 200, "served_deployment_id": deployment, "fresh_until": expires,
					"revalidate_until": expires, "error_until": expires, "body": []byte("pricing"),
					"rule_action": state.EdgeRuleCacheAction{MaxAgeSeconds: maxAge},
					"key": map[string]string{"AppID": appID, "DeploymentID": deployment, "RuleID": rule.ID,
						"Method": "GET", "NormalizedPath": rule.MatchPath},
				})
				if err != nil {
					t.Fatal(err)
				}
				cache := gateway.NewResponseCache()
				if err := cache.ApplyPublication(appID, 1, data); err != nil || cache.Len() != 1 {
					t.Fatalf("source record must be acceptable to the gateway before rollback: %v", err)
				}
				if err := store.CompleteResponseCachePublication(ctx, p, data, expires, expires, false); err != nil {
					t.Fatal(err)
				}
				p, err = store.GetCacheDeploymentPublication(ctx, appID, deployment)
				if err != nil || p.State != "publishing" {
					t.Fatalf("published release = %+v, %v", p, err)
				}
				report(p.Revision)
				if _, err := pool.Exec(ctx, "UPDATE response_cache_publications SET created_at = now() - interval '11 seconds' WHERE id = $1", p.ID); err != nil {
					t.Fatal(err)
				}
				return p, expires
			}
			latest, err := store.LatestResponseCachePurgeID(ctx)
			if err != nil {
				t.Fatal(err)
			}
			report(latest)
			target, newer := newDeployment("production", 0, "rolling_out"), newDeployment("production", 0, "rolling_out")
			promote(replacement, target)
			source, originalExpiry := publish(target, false)
			promote(target, newer)
			replaced, preparedExpiry := publish(newer, true)
			rollback := func(from string) state.RollbackRecord {
				t.Helper()
				op, err := store.RecordRollbackRequest(ctx, state.RollbackRecord{AccountID: accountID, AppID: appID,
					Scope: "production", FromDeploymentID: from, TargetDeploymentID: target, Trigger: "manual"})
				if err != nil {
					t.Fatal(err)
				}
				queue()
				if p, applies, err := store.GetRollbackCachePublication(ctx, appID, op.ID); err != nil || applies || p.ID != "" {
					t.Fatalf("cache work before rollback cutover = %+v, %v, %v", p, applies, err)
				}
				promote(from, target)
				if p, applies, err := store.GetRollbackCachePublication(ctx, appID, op.ID); err != nil || !applies || p.ID != "" {
					t.Fatalf("pending rollback cache = %+v, %v, %v", p, applies, err)
				}
				return op
			}

			op := rollback(newer)
			queue()
			queue()
			p, applies, err := store.GetRollbackCachePublication(ctx, appID, op.ID)
			if err != nil || !applies || p.State != "publishing" || p.TargetDeploymentID != target ||
				p.RollbackOperationID != op.ID || p.RestoredFromReceiptID != source.ID || p.WokeApp ||
				p.Revision <= replaced.Revision || !p.FreshUntil.Equal(originalExpiry) {
				t.Fatalf("restored rollback = %+v, %v, %v", p, applies, err)
			}
			isPublication, data, err := store.CachePublicationForRevision(ctx, p.Revision)
			var record struct {
				Deployment string `json:"served_deployment_id"`
				Host       string `json:"production_host"`
			}
			if err != nil || !isPublication || json.Unmarshal(data, &record) != nil || record.Deployment != target || record.Host != plan.Host {
				t.Fatalf("restored record = %+v, %v, %s", record, err, data)
			}
			if err := gateway.NewResponseCache().ApplyPublication(appID, p.Revision, data); err != nil {
				t.Errorf("gateway could not apply the ordinary publication restored by rollback: %v", err)
			}
			report(p.Revision)
			confirmed, _, err := store.GetRollbackCachePublication(ctx, appID, op.ID)
			if err != nil || confirmed.ID != p.ID || confirmed.State != "active" {
				t.Fatalf("confirmed rollback = %+v, %v", confirmed, err)
			}

			// Checked operations share admission. If their restored copy
			// expires before confirmation, the same receipt requeues.
			checkedID := uuid.NewString()
			checked := api.RollbackOperation{ID: checkedID, AppID: appID, Scope: "production", TargetDeploymentID: newer,
				CurrentDeploymentID: target, Status: "complete", CreatedAt: time.Now().UTC()}
			promote(target, newer)
			var completed time.Time
			if err := pool.QueryRow(ctx, "SELECT rollout_completed_at FROM deployments WHERE id = $1", newer).Scan(&completed); err != nil {
				t.Fatal(err)
			}
			checked.CompletedAt, checked.UpdatedAt = &completed, completed
			checkReceipt, err := json.Marshal(checked)
			if err != nil {
				t.Fatal(err)
			}
			if _, err := pool.Exec(ctx, `INSERT INTO deployment_rollback_operations
				(id,app_id,scope,target_deployment_id,current_deployment_id,status,receipt)
				VALUES ($1,$2,'production',$3,$4,'complete',$5)`, checkedID, appID, newer, target, checkReceipt); err != nil {
				t.Fatal(err)
			}
			unrelated := makeCacheRule("/api/rollback-catalog")
			request, err := store.CreateResponseCachePublication(ctx, state.ResponseCachePublication{
				AppID: appID, RuleID: unrelated.ID, RuleUpdatedAt: unrelated.UpdatedAt, Host: plan.Host, Path: unrelated.MatchPath,
			})
			if err != nil {
				t.Fatal(err)
			}
			independent, err := store.ClaimResponseCachePublication(ctx)
			if err != nil || independent.ID != request.ID {
				t.Fatalf("claimed an unexpected publication: %+v, %v", independent, err)
			}
			queue()
			staged, applies, err := store.GetRollbackCachePublication(ctx, appID, checkedID)
			if err != nil || !applies || staged.State != "publishing" || staged.RestoredFromReceiptID != replaced.ID {
				t.Fatalf("checked rollback cache = %+v, %v, %v", staged, applies, err)
			}
			_, restoredPrepared, err := store.CachePublicationForRevision(ctx, staged.Revision)
			var restoredRecord struct {
				StoredAt time.Time `json:"stored_at"`
			}
			if err != nil || json.Unmarshal(restoredPrepared, &restoredRecord) != nil {
				t.Fatalf("read restored prepared record: %v", err)
			}
			if want := preparedExpiry.Add(-time.Minute); !restoredRecord.StoredAt.Equal(want) {
				t.Errorf("rollback changed the prepared response's capture time from %s to %s", want, restoredRecord.StoredAt)
			}
			// Older scoped revisions were identified solely by their publication receipt.
			if _, err := pool.Exec(ctx, `UPDATE response_cache_purge_change_log SET is_publication = false WHERE id = $1`, staged.Revision); err != nil {
				t.Fatal(err)
			}
			if _, err := pool.Exec(ctx, `UPDATE response_cache_publications
				SET fresh_until = now() - interval '1 second' WHERE id = $1`, staged.ID); err != nil {
				t.Fatal(err)
			}
			queue()
			refresh, applies, err := store.GetRollbackCachePublication(ctx, appID, checkedID)
			if err != nil || !applies || refresh.ID != staged.ID || refresh.State != "queued" || refresh.Revision != 0 ||
				refresh.RestoredFromReceiptID != "" || refresh.AllowWake {
				t.Fatalf("expired restore fallback = %+v, %v, %v", refresh, applies, err)
			}
			changes, err := store.ListResponseCachePurgesAfter(ctx, staged.Revision-1, 8)
			if err != nil || len(changes) < 1 || changes[0].ID != staged.Revision || !changes[0].Publication {
				t.Errorf("expired rollback revision lost its publication marker: %+v, %v", changes, err)
			}
			deadline := time.Now().Add(time.Minute)
			if err := store.CompleteResponseCachePublication(ctx, independent, []byte("catalog"), deadline, deadline, false); err != nil {
				t.Fatalf("the expired rollback invalidated an unrelated publication: %v", err)
			}
			expired, err := store.ClaimResponseCachePublication(ctx)
			if err != nil || expired.ID != refresh.ID || expired.TargetDeploymentID != newer {
				t.Fatalf("checked rollback fallback job = %+v, %v", expired, err)
			}
			if err := store.SetResponseCachePublicationOutcome(ctx, expired, "failed", "response_ineligible", false); err != nil {
				t.Fatal(err)
			}

			other := newDeployment("production", 0, "rolling_out")
			promote(newer, other)
			purge, err := store.CreateResponseCachePurge(ctx, appID, rule.MatchPath, "")
			if err != nil {
				t.Fatal(err)
			}
			report(purge)
			again := rollback(other)
			queue()
			queued, applies, err := store.GetRollbackCachePublication(ctx, appID, again.ID)
			if err != nil || !applies || queued.ID == p.ID || queued.State != "queued" || queued.RestoredFromReceiptID != "" ||
				queued.Revision != 0 || queued.AllowWake || !queued.CutoverAt.After(p.CutoverAt) {
				t.Fatalf("rollback after purge = %+v, %v, %v", queued, applies, err)
			}
			if current, err := store.CacheDeployPublicationCurrent(ctx, p); err != nil || current {
				t.Fatalf("old rollback still current = %v, %v", current, err)
			}
			job, err := store.ClaimResponseCachePublication(ctx)
			if err != nil || job.ID != queued.ID || job.TargetDeploymentID != target {
				t.Fatalf("rollback fallback job = %+v, %v", job, err)
			}
			if err := store.SetResponseCachePublicationOutcome(ctx, job, "failed", "response_ineligible", false); err != nil {
				t.Fatal(err)
			}
			if restored, refreshed, failed, err := store.RollbackCacheOutcomes(ctx); err != nil || restored != 1 || refreshed != 0 || failed != 2 {
				t.Fatalf("rollback outcome counts = %d restored, %d refreshed, %d failed, %v", restored, refreshed, failed, err)
			}
			replacement = target
		}) {
			return
		}
		if err := store.SaveCacheDeployPlan(ctx, appID, api.CacheDeployPlan{}, nil); err != nil {
			t.Fatal(err)
		}
		disabled := newDeployment("production", 0, "rolling_out")
		promote(replacement, disabled)
		queue()
		noJob(disabled)
	})
}
