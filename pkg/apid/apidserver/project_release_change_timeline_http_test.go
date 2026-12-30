package apidserver_test

import (
	"fmt"
	"net/http"
	"net/url"
	"strings"
	"testing"
	"time"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/apid/apidserver"
	"github.com/onebox-faas/faas/pkg/flags"
	"github.com/onebox-faas/faas/pkg/platformflags"
	"github.com/onebox-faas/faas/pkg/state"
	"github.com/onebox-faas/faas/pkg/state/statetest"
)

// ADR-20261021101117: selected activation history uses one sorted cursor for
// authorized sources, including when different kinds share the boundary time.
func TestProjectReleaseChangeTimelinePagesAcrossSources(t *testing.T) {
	ctx := t.Context()
	e := apidserver.Setup(t, api.PlanPro)
	(*e.S()).EnablePlatformFlagForAll(platformflags.CustomerFlags)
	store, acct := *e.Store(), *e.Acct()
	project, err := store.CreateProject(ctx, state.Project{AccountID: acct.ID, Slug: "combined-timeline"})
	if err != nil {
		t.Fatal(err)
	}
	env, err := store.ProjectEnvironmentBySlug(ctx, acct.ID, project.ID, "production")
	if err != nil {
		t.Fatal(err)
	}
	app, err := store.CreateApp(ctx, state.App{AccountID: acct.ID, ProjectID: project.ID, Slug: "checkout", Status: state.AppActive,
		Manifest: state.AppManifest{RevisionPinTTLSeconds: 3600}})
	if err != nil {
		t.Fatal(err)
	}
	createMembers := func() []state.ProjectReleaseMember {
		t.Helper()
		dep, err := store.CreateDeployment(ctx, state.Deployment{AppID: app.ID, Scope: env.Slug, ImageDigest: "sha256:combined-timeline",
			Kind: state.DeploymentKindImage, RootfsKey: "fixture/rootfs", TrafficPercentExplicit: true})
		if err != nil {
			t.Fatal(err)
		}
		if err := store.MarkDeploymentLive(ctx, dep.ID); err != nil {
			t.Fatal(err)
		}
		return []state.ProjectReleaseMember{{AppID: app.ID, DeploymentID: dep.ID}}
	}
	activate := func(members []state.ProjectReleaseMember) state.ProjectReleaseSet {
		t.Helper()
		graph, err := store.PublishProjectReleaseSet(ctx, acct.ID, project.ID, env.Slug, 1800, members)
		if err != nil {
			t.Fatal(err)
		}
		return graph
	}
	setSecret := func(hash string) {
		t.Helper()
		if _, err := store.SetProjectEnvironmentSecret(ctx, state.ProjectEnvironmentSecret{
			AccountID: acct.ID, ProjectID: project.ID, EnvironmentSlug: env.Slug, Key: "CHECKOUT_CREDENTIAL",
			Ciphertext: []byte("fixture-private-envelope"), Kid: "age1fixture", ValueHash: hash,
		}, 10); err != nil {
			t.Fatal(err)
		}
	}
	configure := func(value int, at time.Time) state.ProjectEnvironmentConfig {
		t.Helper()
		document, hash, err := api.NormalizeProjectEnvironmentConfig([]byte(fmt.Sprintf(`{"TIMEOUT_MS":"fixture-private-%d"}`, value)))
		if err != nil {
			t.Fatal(err)
		}
		version, err := store.CreateProjectEnvironmentConfigVersion(ctx, state.ProjectEnvironmentConfig{
			AccountID: acct.ID, ProjectID: project.ID, EnvironmentSlug: env.Slug, Values: document, ConfigHash: hash, CreatedAt: at,
		})
		if err != nil {
			t.Fatal(err)
		}
		return version
	}
	throttle := func(rate float64) state.EdgeRuleAction {
		return state.EdgeRuleAction{Kind: state.EdgeRuleKindThrottle,
			Throttle: &state.EdgeRuleThrottleAction{RequestsPerSecond: rate, Burst: 5, KeyBy: "ip"}}
	}
	rule, err := store.CreateEdgeRule(ctx, state.CreateEdgeRuleParams{AccountID: acct.ID, AppID: app.ID,
		MatchHost: "fixture-private.example", MatchPath: "/checkout", Enabled: true, Kind: state.EdgeRuleKindThrottle, Action: throttle(100)})
	if err != nil {
		t.Fatal(err)
	}

	old, candidate := createMembers(), createMembers()
	setSecret("initial-hash")
	baseline := activate(old)
	if _, err := store.UpdateFeatureFlags(ctx, state.FeatureFlagUpdate{
		Scope: state.FeatureFlagScope{AccountID: acct.ID, ProjectID: project.ID, EnvironmentID: env.ID},
		Actor: acct.ID, Config: flags.Config{Flags: []flags.Flag{{Key: "checkout", Enabled: true, Default: true}}},
	}); err != nil {
		t.Fatal(err)
	}
	configure(1, time.Time{})
	active := activate(candidate)
	setSecret("rotated-hash")
	time.Sleep(time.Millisecond) // Keep the rotation strictly before the gateway/configuration tie.
	nextAction := throttle(20)
	edited, err := store.UpdateEdgeRule(ctx, rule.ID, state.UpdateEdgeRuleParams{Action: &nextAction})
	if err != nil {
		t.Fatal(err)
	}
	tie := configure(2, edited.UpdatedAt)
	time.Sleep(time.Millisecond)
	for i := range api.ProjectActivationInterveningPageSize - 2 {
		configure(i+3, time.Time{})
	}
	zero := int64(0)
	bindingPolicy, err := store.SetBindingReleasePolicy(ctx, acct.ID, app.ID, env.Slug, api.SetBindingReleasePolicyRequest{
		Mode: "enforce", ExpectedRevision: &zero,
	})
	if err != nil {
		t.Fatal(err)
	}
	revision, err := store.ReadBindingPromotionRevision(ctx, acct.ID, app.ID)
	if err != nil {
		t.Fatal(err)
	}
	fences := []state.BindingPromotionFence{{
		AccountID: acct.ID, AppID: app.ID, DeploymentID: old[0].DeploymentID, Scope: env.Slug, Revision: revision,
		ValidUntil: time.Now().Add(time.Minute), PolicyRevision: bindingPolicy.Revision, MaxVerificationAge: time.Minute,
	}}
	if _, err := store.RollbackProjectReleaseWithBindings(ctx, acct.ID, project.ID, env.Slug, active.ID, baseline.ID, 1800, old, fences); err != nil {
		t.Fatal(err)
	}
	fixture := &projectGatewayLedgerFixture{MemStore: store, edits: []state.EdgeRuleChange{{
		ID: 9, AppID: app.ID, RuleID: rule.ID, Operation: "updated", CreatedAt: edited.UpdatedAt,
		PolicyBatchID: 9, PolicyBeforeVersion: 1, PolicyAfterVersion: 2,
	}}}
	*(*e.S()).Store() = statetest.NewMem(fixture)
	path := "/v1/projects/" + project.Slug + "/environments/production/release-sets/activations"
	var history api.ProjectReleaseActivationPage
	if rec := guardDo(t, e, http.MethodGet, path, nil, &history); rec.Code != http.StatusOK || len(history.Items) != 3 {
		t.Fatalf("activation history = %d %s", rec.Code, rec.Body)
	}
	query := path + "/" + history.Items[0].ID + "?against_activation=" + history.Items[2].ID + "&change_timeline=true"
	read := func(params string) *api.ProjectReleaseChangeTimeline {
		t.Helper()
		var diff api.ProjectReleaseActivationDiff
		rec := guardDo(t, e, http.MethodGet, query+params, nil, &diff)
		if rec.Code != http.StatusOK || diff.ChangeTimeline == nil || diff.ImpactTimeline != nil || diff.Intervening != nil {
			t.Fatalf("timeline = %d %s", rec.Code, rec.Body)
		}
		for _, private := range []string{"fixture-private", "rotated-hash", "initial-hash", "ciphertext", "value_hash"} {
			if strings.Contains(rec.Body.String(), private) {
				t.Fatal("timeline exposed private evidence")
			}
		}
		return diff.ChangeTimeline
	}
	first := read("")
	if len(first.Items) != api.ProjectActivationInterveningPageSize || first.NextBefore == "" || len(first.Sources) != 5 {
		t.Fatalf("first timeline page = %+v", first)
	}
	rollback := first.Items[0].Activation
	if rollback == nil || rollback.Activation.RollbackSourceReleaseID != baseline.ID || len(rollback.RestoredWorkloads) != 1 {
		t.Fatalf("rollback evidence = %+v", rollback)
	}
	tail := first.Items[len(first.Items)-1]
	if tail.Kind != api.ProjectReleaseChangeGateway || tail.Gateway.PolicyBatchID != "9" || len(first.GatewayPolicies) != 1 {
		t.Fatalf("gateway boundary = %+v, policies %+v", tail, first.GatewayPolicies)
	}
	policy := first.GatewayPolicies[0].Diff
	if len(policy.Changes) != 1 || policy.Changes[0].After == nil || policy.Changes[0].After.RequestsPerSecond == nil ||
		*policy.Changes[0].After.RequestsPerSecond != 20 {
		t.Fatalf("redacted gateway rate evidence = %+v", policy)
	}
	continuation := "&change_before=" + url.QueryEscape(first.NextBefore)
	second := read(continuation)
	if len(second.Items) != 5 || second.NextBefore != "" || second.Items[0].Config == nil ||
		second.Items[0].Config.Version != tie.Version || !second.Items[0].RecordedAt.Equal(tail.RecordedAt) {
		t.Fatalf("continued same-timestamp change timeline = %+v", second)
	}
	seen := map[string]bool{}
	lastAt := first.Items[0].RecordedAt
	var rotation, flag bool
	for _, item := range append(first.Items, second.Items...) {
		key := string(item.Kind) + ":" + item.ID
		if seen[key] || item.RecordedAt.After(lastAt) {
			t.Fatalf("duplicate or out-of-order event %s", key)
		}
		seen[key], lastAt = true, item.RecordedAt
		rotation = rotation || item.Sealed != nil && item.Sealed.Operation == "rotated" && item.Sealed.Key == "CHECKOUT_CREDENTIAL"
		flag = flag || item.Flag != nil && item.Flag.Diff.Status == api.ReleaseDiffFeatureFlagsComplete && item.Flag.Diff.ChangeCount == 1
	}
	if !rotation || !flag {
		t.Fatalf("expected a verified rotation and flag publication, got rotation=%t flag=%t", rotation, flag)
	}
	filtered := read("&change_kind=sealed")
	if len(filtered.Items) != 1 || filtered.Items[0].Kind != api.ProjectReleaseChangeSealed || filtered.NextBefore != "" || len(filtered.Sources) != 1 {
		t.Fatalf("timeline must filter before pagination: %+v", filtered)
	}
	for _, invalid := range []string{"&change_kind=unknown", "&change_before=invalid", continuation + "&change_kind=sealed", "&intervening_before=invalid"} {
		if rec := guardDo(t, e, http.MethodGet, query+invalid, nil, nil); rec.Code != http.StatusBadRequest {
			t.Fatalf("invalid change timeline request = %d %s", rec.Code, rec.Body)
		}
	}
}
