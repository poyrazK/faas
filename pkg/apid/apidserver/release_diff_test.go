package apidserver_test

import (
	"context"
	"net/http"
	"net/url"
	"reflect"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/apid/apidserver"
	"github.com/onebox-faas/faas/pkg/flags"
	"github.com/onebox-faas/faas/pkg/openapidiff"
	"github.com/onebox-faas/faas/pkg/platformflags"
	"github.com/onebox-faas/faas/pkg/state"
)

func TestReleaseDiffUsesCommittedProjectActivations(t *testing.T) {
	ctx := t.Context()
	e := apidserver.Setup(t, api.PlanPro)
	(*e.S()).EnablePlatformFlagForAll(platformflags.CustomerFlags)
	store, account := *e.Store(), *e.Acct()
	project, err := store.CreateProject(ctx, state.Project{AccountID: account.ID, Slug: "graph-diff"})
	if err != nil {
		t.Fatal(err)
	}
	env, err := store.ProjectEnvironmentBySlug(ctx, account.ID, project.ID, "production")
	if err != nil {
		t.Fatal(err)
	}
	app, err := store.CreateApp(ctx, state.App{AccountID: account.ID, ProjectID: project.ID, Slug: "graph-diff-api", Status: state.AppActive,
		Manifest: state.AppManifest{RevisionPinTTLSeconds: 3600}})
	if err != nil {
		t.Fatal(err)
	}
	deploy := func(dark bool) state.Deployment {
		t.Helper()
		dep, err := store.CreateDeployment(ctx, state.Deployment{AppID: app.ID, Scope: "production", ImageDigest: "sha256:graph-diff", TrafficPercentExplicit: dark})
		if err != nil {
			t.Fatal(err)
		}
		if err := store.MarkDeploymentLive(ctx, dep.ID); err != nil {
			t.Fatal(err)
		}
		return dep
	}
	activate := func(dep state.Deployment) state.ProjectReleaseSet {
		t.Helper()
		release, err := store.PublishProjectReleaseSet(ctx, account.ID, project.ID, "production", 1800,
			[]state.ProjectReleaseMember{{AppID: app.ID, DeploymentID: dep.ID}})
		if err != nil {
			t.Fatal(err)
		}
		return release
	}
	publishFlags := func(prior int64, rollout int) {
		t.Helper()
		_, err := store.UpdateFeatureFlags(ctx, state.FeatureFlagUpdate{
			Scope: state.FeatureFlagScope{AccountID: account.ID, ProjectID: project.ID, EnvironmentID: env.ID},
			Actor: account.ID, ExpectedVersion: prior, Config: flags.Config{
				Flags: []flags.Flag{{Key: "checkout", Enabled: true, Default: false, Rules: []flags.Rule{{ID: "ramp", Value: true, Rollout: &rollout}}}},
			},
		})
		if err != nil {
			t.Fatal(err)
		}
	}
	publishFlags(0, 1000)
	stable := deploy(false)
	first := activate(stable)
	staged := deploy(true)
	candidate := deploy(true)
	pendingBeforeActivation := deploy(true)
	publishFlags(1, 5000)
	second := activate(candidate)
	publishFlags(2, 1000)
	restored := activate(stable)
	publishFlags(3, 7500)
	reactivated := activate(candidate)
	read := func(depID, activationID string) api.ReleaseDiff {
		t.Helper()
		path := "/v1/deployments/" + depID + "/diff"
		if activationID != "" {
			path += "?activation=" + activationID
		}
		var out api.ReleaseDiff
		if rec := guardDo(t, e, http.MethodGet, path, nil, &out); rec.Code != http.StatusOK {
			t.Fatalf("read %s: %d %s", path, rec.Code, rec.Body)
		}
		return out
	}
	diff := read(candidate.ID, "")
	if diff.From == nil || diff.From.DeploymentID != stable.ID || diff.Baseline == nil ||
		diff.Baseline.Source != api.ReleaseDiffRecordedAtProjectActivation || diff.Baseline.ProjectActivation == nil ||
		diff.Baseline.ProjectActivation.PreviousReleaseID != first.ID || diff.Baseline.ProjectActivation.ReleaseID != second.ID ||
		diff.Baseline.EnteredAtFullTraffic {
		t.Fatalf("exact graph baseline missing: %+v", diff)
	}
	checkFlags := func(diff api.ReleaseDiff, before, after int64) {
		t.Helper()
		f := diff.FeatureFlags
		if f == nil || f.Status != api.ReleaseDiffFeatureFlagsComplete || f.Baseline.Version == nil ||
			*f.Baseline.Version != before || f.Target.Version == nil || *f.Target.Version != after {
			t.Fatalf("wrong pinned graph flag bundles: %+v", f)
		}
	}
	checkFlags(diff, 1, 2)
	rollback := read(stable.ID, restored.ID)
	if rollback.From == nil || rollback.From.DeploymentID != candidate.ID || rollback.Baseline == nil || rollback.Baseline.ProjectActivation == nil ||
		rollback.Baseline.ProjectActivation.ReleaseID != restored.ID ||
		rollback.Baseline.ProjectActivation.PreviousActivationID != diff.Baseline.ProjectActivation.ID {
		t.Fatalf("rollback activation did not use the departed graph: %+v", rollback)
	}
	checkFlags(rollback, 2, 3)
	checkFlags(read(candidate.ID, reactivated.ID), 3, 4)
	pendingAfterActivation := deploy(true)
	for _, pair := range []struct{ target, baseline state.Deployment }{
		{pendingBeforeActivation, stable},
		{pendingAfterActivation, candidate},
	} {
		inferred := read(pair.target.ID, "")
		if inferred.From == nil || inferred.From.DeploymentID != pair.baseline.ID || inferred.Baseline == nil ||
			inferred.Baseline.Source != api.ReleaseDiffInferredFromHistory {
			t.Fatalf("inferred baseline for %s should be %s: %+v", pair.target.ID, pair.baseline.ID, inferred)
		}
	}
	historyPath := "/v1/deployments/" + candidate.ID + "/diff/activations?limit=1"
	var newest, older api.ReleaseDiffActivationPage
	if rec := guardDo(t, e, http.MethodGet, historyPath, nil, &newest); rec.Code != http.StatusOK ||
		newest.Target.DeploymentID != candidate.ID || len(newest.Items) != 1 || newest.NextAfter == "" ||
		!newest.Items[0].Reactivation || newest.Items[0].Activation.ReleaseID != reactivated.ID ||
		newest.Items[0].Baseline == nil || newest.Items[0].Baseline.DeploymentID != stable.ID {
		t.Fatalf("wrong first activation page: %d %s", rec.Code, rec.Body)
	}
	if rec := guardDo(t, e, http.MethodGet, historyPath+"&after="+url.QueryEscape(newest.NextAfter), nil, &older); rec.Code != http.StatusOK ||
		len(older.Items) != 1 || older.NextAfter != "" || older.Items[0].Reactivation ||
		older.Items[0].Activation.ID != diff.Baseline.ProjectActivation.ID {
		t.Fatalf("wrong second activation page: %d %s", rec.Code, rec.Body)
	}
	if rec := guardDo(t, e, http.MethodGet, historyPath+"&after=invalid", nil, nil); rec.Code != http.StatusBadRequest {
		t.Fatalf("invalid activation cursor was accepted: %d %s", rec.Code, rec.Body)
	}
	if rec := guardDo(t, e, http.MethodGet, "/v1/deployments/"+staged.ID+"/diff/activations", nil, nil); rec.Code != http.StatusOK ||
		!strings.Contains(rec.Body.String(), `"items":[]`) {
		t.Fatalf("staged deployment acquired an activation: %d %s", rec.Code, rec.Body)
	}
	if old := read(stable.ID, ""); old.Baseline == nil || old.Baseline.Source != api.ReleaseDiffRecordedAtFirstTraffic {
		t.Fatalf("rollback replaced the first recorded receipt: %+v", old)
	}
	if rec := guardDo(t, e, http.MethodGet, "/v1/deployments/"+staged.ID+"/diff?activation="+second.ID, nil, nil); rec.Code != http.StatusNotFound {
		t.Fatalf("unrelated stage exposed an activation: %d %s", rec.Code, rec.Body)
	}
}

func TestReleaseDiffReopensActivationAfterBaselinePruning(t *testing.T) {
	ctx := t.Context()
	e := apidserver.Setup(t, api.PlanPro)
	store, account := *e.Store(), *e.Acct()
	project, err := store.CreateProject(ctx, state.Project{AccountID: account.ID, Slug: "retained-diffs"})
	if err != nil {
		t.Fatal(err)
	}
	app, err := store.CreateApp(ctx, state.App{
		AccountID: account.ID, ProjectID: project.ID, Slug: "retained-api", Status: state.AppActive,
		Manifest: state.AppManifest{RevisionPinTTLSeconds: 3600},
	})
	if err != nil {
		t.Fatal(err)
	}
	node, err := store.CreateComputeNode(ctx, state.ComputeNode{
		Name: "retained-diffs", TargetURL: "unix:///tmp/retained-diffs.sock", VPCPUs: 8, MemMB: 4096,
		MaxConcurrency: 16, Lifecycle: state.NodeLifecycleActive, LastHeartbeatAt: time.Now(),
	})
	if err != nil {
		t.Fatal(err)
	}
	deploy := func(image, fingerprint, databaseID string, port int) (state.Deployment, state.ProjectReleaseSet) {
		t.Helper()
		d, err := store.CreateDeployment(ctx, state.Deployment{
			AppID: app.ID, Scope: "production", ImageDigest: image, Kind: state.DeploymentKindImage,
			TrafficPercentExplicit: true, OverridePort: port,
		})
		if err != nil {
			t.Fatal(err)
		}
		instance, err := store.CreateInstance(ctx, app.ID, d.ID, string(state.StateColdBooting), 256, node.ID, "")
		if err != nil {
			t.Fatal(err)
		}
		values, err := store.RuntimeAppValuesForDeployment(ctx, account.ID, app.ID, d.ID)
		if err != nil {
			t.Fatal(err)
		}
		fence, err := state.NewRuntimeAppConfigFence(values)
		if err != nil {
			t.Fatal(err)
		}
		if _, err := store.PublishOwnedInstanceRuntime(ctx, state.RuntimeInstancePublication{
			AccountID: account.ID, AppID: app.ID, InstanceID: instance.ID, NodeID: node.ID, WakeID: instance.WakeID,
			ExpectedState: instance.State, Netns: "retained-" + instance.ID, HostIP: "10.100.0.8",
			GuestUID: 20008, Fence: fence.SecretFence, ConfigFence: fence,
			ReleaseConfig: &state.DeploymentRuntimeConfig{
				Variables: map[string]state.DeploymentRuntimeConfigEntry{"MODE": {
					Origin: api.ReleaseDiffAppConfig, Fingerprint: fingerprint,
				}},
				Secrets: map[string]state.DeploymentRuntimeConfigEntry{},
				Postgres: state.ReleasePostgresBindings{"DB_MAIN": {
					DatabaseID: databaseID, Access: "read_write", BindingID: "00000000-0000-4000-8000-000000000003",
					CredentialGeneration: 1,
				}},
			},
		}); err != nil {
			t.Fatal(err)
		}
		if err := store.MarkDeploymentLive(ctx, d.ID); err != nil {
			t.Fatal(err)
		}
		graph, err := store.PublishProjectReleaseSet(ctx, account.ID, project.ID, "production", 1800,
			[]state.ProjectReleaseMember{{AppID: app.ID, DeploymentID: d.ID}})
		if err != nil {
			t.Fatal(err)
		}
		return d, graph
	}
	beforeToken, afterToken := strings.Repeat("a", 64), strings.Repeat("b", 64)
	const oldDatabase = "00000000-0000-4000-8000-000000000001"
	const newDatabase = "00000000-0000-4000-8000-000000000002"
	baseline, _ := deploy("sha256:before", beforeToken, oldDatabase, 8000)
	target, graph := deploy("sha256:after", afterToken, newDatabase, 8001)
	path := "/v1/deployments/" + target.ID + "/diff"
	read := func() api.ReleaseDiff {
		t.Helper()
		var out api.ReleaseDiff
		rec := guardDo(t, e, http.MethodGet, path+"?activation="+graph.ID, nil, &out)
		if rec.Code != http.StatusOK || strings.Contains(rec.Body.String(), beforeToken) || strings.Contains(rec.Body.String(), afterToken) {
			t.Fatalf("read activation diff = %d %s", rec.Code, rec.Body)
		}
		return out
	}
	full := read()
	if full.From == nil || full.From.DeploymentID != baseline.ID || !full.Code.ImageChanged || len(full.Runtime) != 1 ||
		!full.Config.Known || len(full.Config.Variables) != 1 || full.Config.Variables[0].Change != api.ReleaseDiffChanged {
		t.Fatalf("missing original changes: %+v", full)
	}
	historyPath := "/v1/projects/" + project.Slug + "/environments/production/release-sets/activations"
	var activations api.ProjectReleaseActivationPage
	if rec := guardDo(t, e, http.MethodGet, historyPath+"?limit=1", nil, &activations); rec.Code != http.StatusOK ||
		len(activations.Items) != 1 || activations.Items[0].ReleaseID != graph.ID {
		t.Fatalf("activation history = %d %s", rec.Code, rec.Body)
	}
	review := func() *api.ProjectReleaseActivationImpact {
		t.Helper()
		var diff api.ProjectReleaseActivationDiff
		reviewPath := historyPath + "/" + activations.Items[0].ID + "?impact=true"
		if rec := guardDo(t, e, http.MethodGet, reviewPath, nil, &diff); rec.Code != http.StatusOK ||
			diff.Impact == nil || len(diff.Impact.Workloads) != 1 {
			t.Fatalf("impact review = %d %s", rec.Code, rec.Body)
		}
		return diff.Impact
	}
	impact := review()
	if row := impact.Workloads[0]; impact.FindingCount != 1 || row.Coverage.RuntimePostgres != api.ProjectReleaseImpactComplete ||
		len(row.PostgresSwitches) != 1 || row.PostgresSwitches[0].From.DatabaseID != oldDatabase || row.PostgresSwitches[0].To.DatabaseID != newDatabase {
		t.Fatalf("PostgreSQL review = %+v, workload = %+v", impact, row)
	}
	if err := store.UpdateDeploymentStatus(ctx, baseline.ID, state.DeploySuperseded, ""); err != nil {
		t.Fatal(err)
	}
	if err := store.ClearDeployment(ctx, baseline.ID, "test"); err != nil {
		t.Fatal(err)
	}
	impact = review()
	if row := impact.Workloads[0]; impact.FindingCount != 0 || impact.Coverage != api.ProjectReleaseImpactPartial ||
		row.Coverage.RuntimePostgres != api.ProjectReleaseImpactPartial || len(row.PostgresSwitches) != 0 {
		t.Fatalf("pruned PostgreSQL review = %+v, workload = %+v", impact, row)
	}
	retained := read()
	if retained.From != nil || retained.RetainedBaseline == nil || retained.RetainedBaseline.Release.DeploymentID != baseline.ID ||
		!slices.Contains(retained.RetainedBaseline.RuntimeFields, "port") ||
		!slices.Contains(retained.RetainedBaseline.UnavailableSections, "api_contract") || retained.Dependencies.Known ||
		!reflect.DeepEqual(retained.Code, full.Code) || !reflect.DeepEqual(retained.Runtime, full.Runtime) ||
		!reflect.DeepEqual(retained.Config, full.Config) {
		t.Fatalf("the reopened activation lost verified changes: %+v", retained)
	}
	var page api.ReleaseDiffActivationPage
	if rec := guardDo(t, e, http.MethodGet, path+"/activations", nil, &page); rec.Code != http.StatusOK ||
		len(page.Items) != 1 || !page.Items[0].BaselineRetained || page.Items[0].BaselineStatus != api.ReleaseDiffActivationBaselineUnavailable {
		t.Fatalf("retained history = %d %s", rec.Code, rec.Body)
	}
}

func TestReleaseDiffUsesFeatureFlagsCapturedAtFirstTraffic(t *testing.T) {
	ctx := t.Context()
	e := apidserver.Setup(t, api.PlanPro)
	(*e.S()).EnablePlatformFlagForAll(platformflags.CustomerFlags)
	store, account := *e.Store(), *e.Acct()
	project, err := store.CreateProject(ctx, state.Project{AccountID: account.ID, Slug: "flag-diff", ScanSource: state.ProjectScanSourceCompose})
	if err != nil {
		t.Fatal(err)
	}
	app, err := store.CreateApp(ctx, state.App{AccountID: account.ID, ProjectID: project.ID, Slug: "flag-diff-api", Status: state.AppActive})
	if err != nil {
		t.Fatal(err)
	}
	env, err := store.ProjectEnvironmentBySlug(ctx, account.ID, project.ID, "production")
	if err != nil {
		t.Fatal(err)
	}
	scope := state.FeatureFlagScope{AccountID: account.ID, ProjectID: project.ID, EnvironmentID: env.ID}
	deploy := func(staged bool) state.Deployment {
		t.Helper()
		dep, err := store.CreateDeployment(ctx, state.Deployment{AppID: app.ID, Kind: state.DeploymentKindImage, ImageDigest: "sha256:same-image", TrafficPercentExplicit: staged})
		if err != nil {
			t.Fatal(err)
		}
		if err := store.MarkDeploymentLive(ctx, dep.ID); err != nil {
			t.Fatal(err)
		}
		return dep
	}
	update := func(prior int64, rollout int, targeted string) {
		t.Helper()
		cfg := flags.Config{Flags: []flags.Flag{{Key: "new_checkout", Enabled: true, Default: false, Rules: []flags.Rule{{
			ID: "checkout-ramp", Rollout: &rollout, Value: true, Attributes: []flags.Condition{{
				Attribute: "app.segment", Op: flags.OpIn, Values: []string{targeted},
			}},
		}}}}}
		if _, err := store.UpdateFeatureFlags(ctx, state.FeatureFlagUpdate{Scope: scope, ExpectedVersion: prior, Config: cfg, Actor: account.ID}); err != nil {
			t.Fatal(err)
		}
	}
	empty := deploy(false)
	update(0, 1000, "private-first-segment")
	baseline, target := deploy(false), deploy(true)
	update(1, 5000, "private-second-segment")
	if _, err := store.UpdateDeploymentTraffic(ctx, target.ID, 10); err != nil {
		t.Fatal(err)
	}
	update(2, 7500, "private-current-segment")
	legacy := deploy(true)
	read := func(against string) api.ReleaseDiff {
		t.Helper()
		var diff api.ReleaseDiff
		rec := guardDo(t, e, http.MethodGet, "/v1/deployments/"+target.ID+"/diff?against="+against, nil, &diff)
		if rec.Code != http.StatusOK || diff.From == nil || diff.From.DeploymentID != against || diff.FeatureFlags == nil {
			t.Fatalf("flag comparison failed: %d %s", rec.Code, rec.Body.String())
		}
		if strings.Contains(rec.Body.String(), "private-") || strings.Contains(rec.Body.String(), "checkout-ramp") {
			t.Fatalf("comparison returned private rule details: %s", rec.Body.String())
		}
		return diff
	}
	diff := read(baseline.ID)
	f := diff.FeatureFlags
	if f.Status != api.ReleaseDiffFeatureFlagsComplete || f.Baseline.Version == nil || *f.Baseline.Version != 1 ||
		f.Target.Version == nil || *f.Target.Version != 2 || f.Target.CapturedAt == "" || len(f.Changes) != 1 ||
		len(f.Changes[0].Rollouts) != 1 || f.Changes[0].Rollouts[0].BaselineBasisPoints != 1000 ||
		f.Changes[0].Rollouts[0].TargetBasisPoints != 5000 || !strings.Contains(diff.Summary, "1 feature flag change") {
		t.Fatalf("wrong flag versions or changes: %+v", f)
	}
	f = read(empty.ID).FeatureFlags
	if f.Status != api.ReleaseDiffFeatureFlagsComplete || f.Baseline.Version == nil || *f.Baseline.Version != 0 ||
		len(f.Changes) != 1 || f.Changes[0].Change != api.ReleaseDiffAdded {
		t.Fatalf("recorded empty version should compare: %+v", f)
	}
	f = read(legacy.ID).FeatureFlags
	if f.Status != api.ReleaseDiffFeatureFlagsUnavailable || f.Baseline.Version != nil || f.ChangeCount != 0 {
		t.Fatalf("missing history should be unavailable: %+v", f)
	}
}

func TestReleaseDiffUsesCapturedGatewayPolicyForTheSelectedPair(t *testing.T) {
	ctx := t.Context()
	e := apidserver.Setup(t, api.PlanPro)
	store := *e.Store()
	app := apidserver.CreateApp(t, e, "diff-gateway")
	deploy := func(live bool) state.Deployment {
		t.Helper()
		d, err := store.CreateDeployment(ctx, state.Deployment{AppID: app.ID, ImageDigest: "sha256:same-image"})
		if err != nil {
			t.Fatal(err)
		}
		if live {
			if err := store.MarkDeploymentLive(ctx, d.ID); err != nil {
				t.Fatal(err)
			}
		}
		return d
	}
	setRate := func(rate float64) state.EdgeRuleAction {
		return state.EdgeRuleAction{Kind: state.EdgeRuleKindThrottle,
			Throttle: &state.EdgeRuleThrottleAction{RequestsPerSecond: rate, Burst: 5, KeyBy: "ip"}}
	}
	rule, err := store.CreateEdgeRule(ctx, state.CreateEdgeRuleParams{
		AccountID: app.AccountID, AppID: app.ID, MatchHost: "private.policy.example", MatchPath: "/checkout",
		MatchMethods: []string{"POST"}, MatchHeaders: map[string]string{"X-Private": "private-filter"},
		Enabled: true, Kind: state.EdgeRuleKindThrottle, Action: setRate(2),
	})
	if err != nil {
		t.Fatal(err)
	}
	base := deploy(true)
	updateRate := func(rate float64) {
		t.Helper()
		action := setRate(rate)
		if _, err := store.UpdateEdgeRule(ctx, rule.ID, state.UpdateEdgeRuleParams{Action: &action}); err != nil {
			t.Fatal(err)
		}
	}
	updateRate(1)
	other, target, legacy := deploy(true), deploy(true), deploy(false)
	updateRate(17)
	read := func(baseline string) api.ReleaseDiff {
		t.Helper()
		var diff api.ReleaseDiff
		rec := guardDo(t, e, http.MethodGet, "/v1/deployments/"+target.ID+"/diff?against="+baseline, nil, &diff)
		if rec.Code != http.StatusOK || diff.From == nil || diff.From.DeploymentID != baseline || diff.RoutePolicy == nil {
			t.Fatalf("release diff = %d %s", rec.Code, rec.Body)
		}
		for _, hidden := range []string{"private.policy.example", "private-filter", "X-Private", `"key_by"`, `"action":`} {
			if strings.Contains(rec.Body.String(), hidden) {
				t.Fatalf("release diff returned %s", hidden)
			}
		}
		return diff
	}
	diff := read(base.ID)
	policy := diff.RoutePolicy
	if policy.Status != api.ReleaseDiffRoutePolicyComplete || policy.ChangeCount != 1 || len(policy.Changes) != 1 ||
		policy.Baseline.CapturedAt == "" || policy.Target.CapturedAt == "" || !strings.Contains(diff.Summary, "1 gateway policy change") {
		t.Fatalf("captured gateway diff = %+v", policy)
	}
	change := policy.Changes[0]
	if change.RuleID != rule.ID || change.Before == nil || change.After == nil || change.Before.RequestsPerSecond == nil || change.After.RequestsPerSecond == nil ||
		*change.Before.RequestsPerSecond != 2 || *change.After.RequestsPerSecond != 1 || change.After.MatchPath != "/checkout" {
		t.Fatalf("rate changed after capture: %+v", change)
	}
	if policy := read(other.ID).RoutePolicy; policy.Status != api.ReleaseDiffRoutePolicyComplete || policy.ChangeCount != 0 {
		t.Fatalf("same policy should be unchanged: %+v", policy)
	}
	if policy := read(legacy.ID).RoutePolicy; policy.Status != api.ReleaseDiffRoutePolicyUnavailable || policy.ChangeCount != 0 ||
		policy.Baseline.CapturedAt != "" || policy.Target.CapturedAt == "" {
		t.Fatalf("missing history should be unavailable: %+v", policy)
	}
}

func TestReleaseDiffAPIContractUsesOnlyTheSelectedPair(t *testing.T) {
	ctx := t.Context()
	e := apidserver.Setup(t, api.PlanPro)
	store := *e.Store()
	app := apidserver.CreateApp(t, e, "diff-contract")
	deploy := func(digest string) state.Deployment {
		t.Helper()
		d, err := store.CreateDeployment(ctx, state.Deployment{AppID: app.ID, ImageDigest: digest})
		if err != nil {
			t.Fatal(err)
		}
		return d
	}
	base, target, other := deploy("sha256:base"), deploy("sha256:target"), deploy("sha256:other")
	before := []byte(`{"openapi":"3.1.0","paths":{"/legacy":{"get":{"responses":{"204":{"description":"ok"}}}},"/orders":{"post":{"responses":{"204":{"description":"ok"}}}}}}`)
	after := []byte(`{"openapi":"3.1.0","paths":{"/orders":{"post":{"parameters":[{"name":"currency","in":"query","required":true,"schema":{"type":"string","example":"private-input-example"}}],"responses":{"204":{"description":"ok"}}}}}}`)
	putDoc := func(d state.Deployment, doc []byte, truncated bool) {
		t.Helper()
		if err := store.UpsertDeploymentOpenAPIDoc(ctx, d.ID, app.AccountID, app.ID, doc, state.OpenAPIDocSourceManualUpload, truncated); err != nil {
			t.Fatal(err)
		}
	}
	putDoc(base, before, false)
	putDoc(target, after, false)
	putDoc(other, after, false)
	for _, pair := range []struct {
		d   state.Deployment
		doc []byte
	}{{base, before}, {target, after}} {
		snap, _, err := openapidiff.SnapshotFromDocument(pair.d.ID, app.ID, api.DefaultEnvScope, pair.doc, nil)
		if err != nil {
			t.Fatal(err)
		}
		if err := store.UpdateDeploymentOpenAPISnapshot(ctx, snap); err != nil {
			t.Fatal(err)
		}
	}
	read := func(against string) api.ReleaseDiff {
		t.Helper()
		var diff api.ReleaseDiff
		rec := guardDo(t, e, http.MethodGet, "/v1/deployments/"+target.ID+"/diff?against="+against, nil, &diff)
		if rec.Code != http.StatusOK || diff.From == nil || diff.From.DeploymentID != against || diff.APIContract == nil || strings.Contains(rec.Body.String(), "private-input-example") {
			t.Fatalf("diff = %d %s", rec.Code, rec.Body)
		}
		return diff
	}
	diff := read(base.ID)
	if contract := diff.APIContract; contract.Status != api.ReleaseDiffContractComplete || contract.BreakingCount != 2 ||
		contract.Baseline.Source != api.ReleaseDiffContractDocument || !strings.Contains(diff.Summary, "2 breaking API changes") {
		t.Fatalf("wrong document comparison: %+v", contract)
	}
	if contract := read(other.ID).APIContract; contract.Status != api.ReleaseDiffContractComplete || contract.BreakingCount != 0 {
		t.Fatalf("explicit baseline did not select its document: %+v", contract)
	}
	putDoc(other, before, false)
	_, updated, err := store.GetDeploymentOpenAPIDoc(ctx, other.ID, app.AccountID)
	if err != nil {
		t.Fatal(err)
	}
	if contract := read(other.ID).APIContract; contract.Status != api.ReleaseDiffContractComplete || contract.BreakingCount != 2 ||
		contract.Baseline.CapturedAt != updated.UpdatedAt.UTC().Format(time.RFC3339Nano) ||
		contract.Baseline.CapturedAt == updated.CapturedAt.UTC().Format(time.RFC3339Nano) {
		t.Fatalf("replacement document did not report its own observation time: %+v", contract)
	}
	putDoc(target, after, true)
	if contract := read(base.ID).APIContract; contract.Status != api.ReleaseDiffContractPartial || contract.RequestStatus != api.ReleaseDiffContractUnavailable ||
		contract.Baseline.Source != api.ReleaseDiffContractSnapshot || contract.Target.Source != api.ReleaseDiffContractSnapshot || contract.BreakingCount != 1 {
		t.Fatalf("truncated document should fall back to matching snapshots: %+v", contract)
	}
	if contract := read(other.ID).APIContract; contract.Status != api.ReleaseDiffContractUnavailable || contract.BreakingCount != 0 {
		t.Fatalf("different evidence types presented as comparable: %+v", contract)
	}
}

// adr: 20261021101117 — the release diff compares with the release that
// served before, by config key, never by value.
func TestReleaseDiffComparesWithTheReleaseThatServedBefore(t *testing.T) {
	ctx := context.Background()
	e := apidserver.Setup(t, api.PlanPro)
	store := *e.Store()
	app, err := store.CreateApp(ctx, state.App{AccountID: (*e.Acct()).ID, Slug: "diff-app"})
	if err != nil {
		t.Fatal(err)
	}
	setEnv := func(key, value string) {
		t.Helper()
		if rec := e.Do(t, http.MethodPut, "/v1/apps/diff-app/env/"+key, api.PutAppEnvRequest{Value: value}, nil); rec.Code >= 300 {
			t.Fatalf("set %s = %d %s", key, rec.Code, rec.Body)
		}
	}
	deploy := func(digest, commit string, at time.Time, live bool) state.Deployment {
		t.Helper()
		d, err := store.CreateDeployment(ctx, state.Deployment{AppID: app.ID, ImageDigest: digest, CommitSHA: commit,
			SourceURL: "https://github.com/acme/shop", Handler: "index.handler", ReleaseCommand: []string{"node", "migrate.mjs"}, CreatedAt: at})
		if err != nil {
			t.Fatal(err)
		}
		if live {
			if err := store.MarkDeploymentLive(ctx, d.ID); err != nil {
				t.Fatal(err)
			}
		}
		return d
	}
	setEnv("KEEP", "kept-value")
	setEnv("EDIT", "first-value")
	served := deploy("sha256:served", strings.Repeat("a", 40), time.Now().UTC(), true)
	time.Sleep(10 * time.Millisecond)
	setEnv("EDIT", "second-value")
	setEnv("NEW", "new-value")
	failed := deploy("sha256:failed", strings.Repeat("b", 40), time.Now().UTC().Add(time.Second), false)
	if err := store.UpdateDeploymentStatus(ctx, failed.ID, state.DeployFailed, "build failed"); err != nil {
		t.Fatal(err)
	}
	candidate := deploy("sha256:candidate", strings.Repeat("c", 40), time.Now().UTC().Add(2*time.Second), false)

	var diff api.ReleaseDiff
	rec := guardDo(t, e, http.MethodGet, "/v1/deployments/"+candidate.ID+"/diff", nil, &diff)
	if rec.Code != http.StatusOK || diff.From == nil || diff.From.DeploymentID != served.ID ||
		diff.Baseline == nil || diff.Baseline.Source != api.ReleaseDiffInferredFromHistory {
		t.Fatalf("diff = %d %s", rec.Code, rec.Body)
	}
	if !diff.Code.Changed || !diff.Code.ImageChanged || !strings.HasPrefix(diff.Code.CompareURL, "https://github.com/acme/shop/compare/") {
		t.Fatalf("code = %+v", diff.Code)
	}
	keys := map[string]string{}
	for _, k := range diff.Config.Variables {
		keys[k.Key] = k.Change
	}
	if !diff.Config.Known || len(keys) != 2 || keys["EDIT"] != api.ReleaseDiffChanged || keys["NEW"] != api.ReleaseDiffAdded {
		t.Fatalf("config = %+v", diff.Config)
	}
	for _, value := range []string{"kept-value", "first-value", "second-value", "new-value"} {
		if strings.Contains(rec.Body.String(), value) {
			t.Fatalf("diff leaked %q: %s", value, rec.Body)
		}
	}
	if diff.Dependencies.Known || diff.Dependencies.Note == "" || diff.Database.Changed || !strings.Contains(diff.Summary, "2 config keys") {
		t.Fatalf("diff = %+v", diff)
	}

	// Compare with an explicit release; a release of another app is not found.
	rec = guardDo(t, e, http.MethodGet, "/v1/deployments/"+candidate.ID+"/diff?against="+failed.ID, nil, &diff)
	if rec.Code != http.StatusOK || diff.From == nil || diff.From.DeploymentID != failed.ID ||
		diff.Baseline == nil || diff.Baseline.Source != api.ReleaseDiffExplicitPair {
		t.Fatalf("against = %d %s", rec.Code, rec.Body)
	}
	apidserver.AssertProblem(t, e.Do(t, http.MethodGet, "/v1/deployments/"+candidate.ID+"/diff?against="+candidate.ID, nil, nil),
		http.StatusBadRequest, api.CodeValidation)
	other, err := store.CreateApp(ctx, state.App{AccountID: (*e.Acct()).ID, Slug: "diff-other"})
	if err != nil {
		t.Fatal(err)
	}
	foreign, err := store.CreateDeployment(ctx, state.Deployment{AppID: other.ID, ImageDigest: "sha256:foreign"})
	if err != nil {
		t.Fatal(err)
	}
	apidserver.AssertProblem(t, e.Do(t, http.MethodGet, "/v1/deployments/"+candidate.ID+"/diff?against="+foreign.ID, nil, nil),
		http.StatusNotFound, api.CodeNotFound)

	// The app's first release has nothing to compare with.
	var first api.ReleaseDiff
	rec = guardDo(t, e, http.MethodGet, "/v1/deployments/"+served.ID+"/diff", nil, &first)
	if rec.Code != http.StatusOK || first.From != nil || first.Baseline == nil ||
		first.Baseline.Source != api.ReleaseDiffRecordedAtFirstTraffic || len(first.Baseline.ServingBefore) != 0 {
		t.Fatalf("first release = %d %s", rec.Code, rec.Body)
	}
}

func TestReleaseDiffUsesRecordedServingBaselineForStagedRelease(t *testing.T) {
	ctx := t.Context()
	e := apidserver.Setup(t, api.PlanPro)
	store := *e.Store()
	app := apidserver.CreateApp(t, e, "diff-first-traffic")
	deploy := func(stage bool) state.Deployment {
		t.Helper()
		d, err := store.CreateDeployment(ctx, state.Deployment{AppID: app.ID, ImageDigest: "sha256:image", TrafficPercentExplicit: stage})
		if err != nil {
			t.Fatal(err)
		}
		if err := store.MarkDeploymentLive(ctx, d.ID); err != nil {
			t.Fatal(err)
		}
		return d
	}
	read := func(id, against string) api.ReleaseDiff {
		t.Helper()
		path := "/v1/deployments/" + id + "/diff"
		if against != "" {
			path += "?against=" + against
		}
		var diff api.ReleaseDiff
		rec := guardDo(t, e, http.MethodGet, path, nil, &diff)
		if rec.Code != http.StatusOK || diff.Baseline == nil {
			t.Fatalf("release comparison = %d %s", rec.Code, rec.Body)
		}
		return diff
	}
	a := deploy(false)
	b := deploy(true)
	c := deploy(true)
	pending := deploy(true)
	if diff := read(b.ID, ""); diff.From == nil || diff.From.DeploymentID != a.ID || diff.Baseline.Source != api.ReleaseDiffInferredFromHistory {
		t.Fatalf("staged comparison = %+v", diff)
	}
	if _, err := store.UpdateDeploymentTraffic(ctx, c.ID, 100, a.ID); err != nil {
		t.Fatal(err)
	}
	if diff := read(pending.ID, ""); diff.From == nil || diff.From.DeploymentID != a.ID || diff.Baseline.Source != api.ReleaseDiffInferredFromHistory {
		t.Fatalf("later promotion changed the pending release baseline: %+v", diff)
	}
	if _, err := store.UpdateDeploymentTraffic(ctx, b.ID, 10, c.ID); err != nil {
		t.Fatal(err)
	}
	if diff := read(b.ID, ""); diff.From == nil || diff.From.DeploymentID != c.ID ||
		diff.Baseline.Source != api.ReleaseDiffRecordedAtFirstTraffic || len(diff.Baseline.ServingBefore) != 1 ||
		diff.Baseline.ServingBefore[0].TrafficPercent != 100 {
		t.Fatalf("first traffic comparison = %+v, baseline = %+v", diff, diff.Baseline)
	}
	if diff := read(b.ID, a.ID); diff.From == nil || diff.From.DeploymentID != a.ID || diff.Baseline.Source != api.ReleaseDiffExplicitPair {
		t.Fatalf("explicit comparison = %+v", diff)
	}
	d := deploy(true)
	if _, err := store.UpdateDeploymentTraffic(ctx, d.ID, 20); err != nil {
		t.Fatal(err)
	}
	diff := read(d.ID, "")
	if diff.From != nil || diff.Baseline.Source != api.ReleaseDiffRecordedAtFirstTraffic ||
		len(diff.Baseline.ServingBefore) != 2 || !strings.Contains(diff.Summary, "multiple releases") {
		t.Fatalf("split comparison = %+v, baseline = %+v", diff, diff.Baseline)
	}
	if got := diff.Baseline.ServingBefore; got[0].DeploymentID != c.ID || got[0].TrafficPercent != 90 || got[1].DeploymentID != b.ID || got[1].TrafficPercent != 10 {
		t.Fatalf("split before first traffic = %+v", got)
	}
}

func TestReleaseDiffReportsRunOutcomesForAnUnchangedCommand(t *testing.T) {
	ctx := t.Context()
	e := apidserver.Setup(t, api.PlanPro)
	store := *e.Store()
	app := apidserver.CreateApp(t, e, "diff-release-task")
	command := []string{"npm", "run", "migrate"}
	deploy := func() state.Deployment {
		t.Helper()
		d, err := store.CreateDeployment(ctx, state.Deployment{AppID: app.ID, Kind: state.DeploymentKindImage,
			ImageDigest: "sha256:same-image", Status: state.DeploySnapshotting, ReleaseCommand: command})
		if err != nil {
			t.Fatal(err)
		}
		if err := store.SetDeploymentRootfs(ctx, d.ID, "/tmp/"+d.ID+".ext4", "apps/diff-release-task/"+d.ID+".ext4", 4096); err != nil {
			t.Fatal(err)
		}
		return d
	}
	finish := func(d state.Deployment, status state.AppTaskStatus, exit int) state.AppTask {
		t.Helper()
		now := time.Now().UTC().Truncate(time.Millisecond)
		task, err := store.CreateAppTask(ctx, state.CreateAppTaskParams{AccountID: app.AccountID, AppID: app.ID,
			DeploymentID: d.ID, Kind: state.AppTaskKindRelease, Command: command, CreatedAt: now})
		if err != nil {
			t.Fatal(err)
		}
		claimed, err := store.ClaimNextAppTask(ctx, "schedd", now, time.Minute)
		if err != nil || claimed.ID != task.ID || claimed.LeaseToken == nil {
			t.Fatalf("claim release task = %s, %v", claimed.ID, err)
		}
		if _, err := store.MarkAppTaskRunning(ctx, task.ID, *claimed.LeaseToken, now); err != nil {
			t.Fatal(err)
		}
		params := state.CompleteAppTaskParams{ID: task.ID, LeaseToken: *claimed.LeaseToken,
			Status: status, ExitCode: &exit, FinishedAt: now.Add(time.Second), StdoutTail: "private-task-output", StderrTail: "private-task-error"}
		if status == state.AppTaskFailed {
			code, message := "nonzero_exit", "private-task-migration-failure"
			params.FailureCode, params.FailureMessage = &code, &message
		}
		finished, err := store.CompleteAppTask(ctx, params)
		if err != nil {
			t.Fatal(err)
		}
		return finished
	}
	read := func(target, baseline string) api.ReleaseDiff {
		t.Helper()
		var diff api.ReleaseDiff
		path := "/v1/deployments/" + target + "/diff?against=" + baseline
		rec := guardDo(t, e, http.MethodGet, path, nil, &diff)
		if rec.Code != http.StatusOK || diff.Database.FromRun == nil || diff.Database.ToRun == nil {
			t.Fatalf("release diff = %d %s", rec.Code, rec.Body)
		}
		if strings.Contains(rec.Body.String(), "private-task-") {
			t.Fatalf("release diff includes private command output: %s", rec.Body)
		}
		return diff
	}

	baseline, target := deploy(), deploy()
	passed := finish(baseline, state.AppTaskSucceeded, 0)
	if err := store.MarkDeploymentLive(ctx, baseline.ID); err != nil {
		t.Fatal(err)
	}
	if got := read(target.ID, baseline.ID).Database.ToRun; got.Status != api.ReleaseDiffRunPending || got.TaskID != "" {
		t.Fatalf("unadmitted target run = %+v", got)
	}
	failed := finish(target, state.AppTaskFailed, 1)
	if _, err := store.SetDeploymentFailed(ctx, target.ID, api.CodeReleaseCommandFailed, "release task failed"); err != nil {
		t.Fatal(err)
	}
	diff := read(target.ID, baseline.ID)
	db := diff.Database
	if db.Changed || db.FromReleaseCommand != "npm run migrate" || db.ToReleaseCommand != db.FromReleaseCommand ||
		db.FromRun.Status != api.ReleaseDiffRunSucceeded || db.FromRun.TaskID != passed.ID ||
		db.ToRun.Status != api.ReleaseDiffRunFailed || db.ToRun.TaskID != failed.ID ||
		db.ToRun.StartedAt != failed.StartedAt.Format(time.RFC3339Nano) || db.ToRun.FinishedAt != failed.FinishedAt.Format(time.RFC3339Nano) ||
		!strings.Contains(diff.Summary, "release task failed") {
		t.Fatalf("command comparison = %+v, runs = %+v → %+v, summary = %q", db, db.FromRun, db.ToRun, diff.Summary)
	}

	legacy := deploy()
	if err := store.MarkDeploymentLive(ctx, legacy.ID); err != nil {
		t.Fatal(err)
	}
	if got := read(target.ID, legacy.ID).Database.FromRun; got.Status != api.ReleaseDiffRunUnavailable || got.TaskID != "" {
		t.Fatalf("missing live run = %+v", got)
	}
}

func TestReleaseDiffFindsPredecessorOutsideRecentHistory(t *testing.T) {
	ctx := context.Background()
	e := apidserver.Setup(t, api.PlanPro)
	store := *e.Store()
	app := apidserver.CreateApp(t, e, "diff-long-history")
	start := time.Now().UTC()
	deploy := func(at time.Time) state.Deployment {
		t.Helper()
		d, err := store.CreateDeployment(ctx, state.Deployment{AppID: app.ID, ImageDigest: "sha256:image", CreatedAt: at})
		if err != nil {
			t.Fatal(err)
		}
		return d
	}
	served := deploy(start)
	if err := store.MarkDeploymentLive(ctx, served.ID); err != nil {
		t.Fatal(err)
	}
	start = time.Now().UTC()
	target := deploy(start)
	for i := 2; i <= 501; i++ {
		deploy(start.Add(time.Duration(i) * time.Second))
	}
	var diff api.ReleaseDiff
	rec := guardDo(t, e, http.MethodGet, "/v1/deployments/"+target.ID+"/diff", nil, &diff)
	if rec.Code != http.StatusOK || diff.From == nil || diff.From.DeploymentID != served.ID {
		t.Fatalf("old release diff = %d %s", rec.Code, rec.Body)
	}
}

func TestReleaseDiffUsesConfigurationFromBothScopes(t *testing.T) {
	ctx := context.Background()
	e := apidserver.Setup(t, api.PlanPro)
	store := *e.Store()
	app := apidserver.CreateApp(t, e, "diff-cross-scope")
	setEnv := func(key, scope, value string) {
		t.Helper()
		rec := e.Do(t, http.MethodPut, "/v1/apps/"+app.Slug+"/env/"+key+"?scope="+scope,
			api.PutAppEnvRequest{Value: value}, nil)
		if rec.Code != http.StatusOK {
			t.Fatalf("set %s in %s = %d %s", key, scope, rec.Code, rec.Body)
		}
	}
	setEnv("LOG_LEVEL", api.DefaultEnvScope, "default-level-value")
	setEnv("LOG_LEVEL", "staging", "staging-level-value")
	setEnv("STAGING_ONLY", "staging", "staging-only-value")
	deploy := func(scope string, at time.Time) state.Deployment {
		t.Helper()
		d, err := store.CreateDeployment(ctx, state.Deployment{
			AppID: app.ID, Scope: scope, ImageDigest: "sha256:image", CreatedAt: at,
		})
		if err != nil {
			t.Fatal(err)
		}
		return d
	}
	now := time.Now().UTC()
	baseline := deploy(api.DefaultEnvScope, now.Add(time.Second))
	target := deploy("staging", now.Add(2*time.Second))
	readDiff := func(baselineID string) api.ReleaseDiff {
		t.Helper()
		var diff api.ReleaseDiff
		rec := guardDo(t, e, http.MethodGet, "/v1/deployments/"+target.ID+"/diff?against="+baselineID, nil, &diff)
		if rec.Code != http.StatusOK || diff.From == nil || diff.From.DeploymentID != baselineID {
			t.Fatalf("cross-scope diff = %d %s", rec.Code, rec.Body)
		}
		if strings.Contains(rec.Body.String(), "-value") {
			t.Fatalf("diff leaked configuration values: %s", rec.Body)
		}
		if diff.Config.FromEvidence == nil || diff.Config.ToEvidence == nil {
			t.Fatalf("configuration evidence is missing: %+v", diff.Config)
		}
		return diff
	}
	diff := readDiff(baseline.ID)
	keys := map[string]string{}
	for _, k := range diff.Config.Variables {
		keys[k.Key] = k.Change
	}
	if !diff.Config.Known || len(keys) != 2 || keys["LOG_LEVEL"] != api.ReleaseDiffChanged || keys["STAGING_ONLY"] != api.ReleaseDiffAdded {
		t.Fatalf("cross-scope config = %+v", diff.Config)
	}
	if diff.Config.FromEvidence.Source != api.ReleaseDiffConfigInferred || diff.Config.FromEvidence.Scope != api.DefaultEnvScope ||
		diff.Config.ToEvidence.Source != api.ReleaseDiffConfigInferred || diff.Config.ToEvidence.Scope != "staging" {
		t.Fatalf("retained configuration revisions lack evidence labels: %+v → %+v", diff.Config.FromEvidence, diff.Config.ToEvidence)
	}
	missing := deploy("preview", now.Add(time.Second))
	diff = readDiff(missing.ID)
	if diff.Config.Known || diff.Config.Note != "config history does not reach the baseline release" ||
		diff.Config.FromEvidence.Source != api.ReleaseDiffConfigUnavailable || diff.Config.ToEvidence.Source != api.ReleaseDiffConfigInferred {
		t.Fatalf("missing baseline config = %+v, evidence = %+v → %+v", diff.Config, diff.Config.FromEvidence, diff.Config.ToEvidence)
	}
}
