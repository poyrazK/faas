package apidserver_test

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/url"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/apid/apidserver"
	"github.com/onebox-faas/faas/pkg/cursor"
	"github.com/onebox-faas/faas/pkg/flags"
	"github.com/onebox-faas/faas/pkg/platformflags"
	"github.com/onebox-faas/faas/pkg/state"
	"github.com/onebox-faas/faas/pkg/state/statetest"
)

type projectSinceActivationLedgerFixture struct {
	*projectGatewayLedgerFixture
	sealedUnavailable   bool
	sealedReads         int
	snapshotUnavailable bool
	missingWorkloadID   string
	omitWorkloads       bool
}

func (f *projectSinceActivationLedgerFixture) ProjectReleaseActivationMembers(ctx context.Context, accountID, projectID, environment, activationID string) (map[string]string, error) {
	members, err := f.MemStore.ProjectReleaseActivationMembers(ctx, accountID, projectID, environment, activationID)
	if err == nil && members != nil && f.missingWorkloadID != "" {
		members[f.missingWorkloadID] = f.missingWorkloadID
	}
	return members, err
}

func (f *projectSinceActivationLedgerFixture) AppsForProject(ctx context.Context, accountID, projectID string) ([]state.App, error) {
	if f.omitWorkloads {
		return nil, nil
	}
	return f.MemStore.AppsForProject(ctx, accountID, projectID)
}

func TestProjectReleaseChangesSinceActivationAfterDeactivation(t *testing.T) {
	ctx := t.Context()
	e := apidserver.Setup(t, api.PlanPro)
	store, account := *e.Store(), *e.Acct()
	project, err := store.CreateProject(ctx, state.Project{AccountID: account.ID, Slug: "review-deactivation"})
	if err != nil {
		t.Fatal(err)
	}
	app, err := store.CreateApp(ctx, state.App{AccountID: account.ID, ProjectID: project.ID, Slug: "checkout",
		Status: state.AppActive, Manifest: state.AppManifest{RevisionPinTTLSeconds: 3600}})
	if err != nil {
		t.Fatal(err)
	}
	create := func(digest string, dark bool) state.Deployment {
		t.Helper()
		dep, err := store.CreateDeployment(ctx, state.Deployment{
			AppID: app.ID, Scope: "production", ImageDigest: "sha256:" + digest, TrafficPercentExplicit: dark,
		})
		if err == nil {
			if dark {
				err = store.MarkDeploymentLiveDark(ctx, dep.ID)
			} else {
				err = store.MarkDeploymentLive(ctx, dep.ID)
			}
		}
		if err != nil {
			t.Fatal(err)
		}
		return dep
	}
	fallback := []state.ProjectReleaseMember{{AppID: app.ID, DeploymentID: create("fallback", false).ID}}
	members := []state.ProjectReleaseMember{{AppID: app.ID, DeploymentID: create("graph", true).ID}}
	graph, err := store.PublishProjectReleaseSetIfActive(ctx, account.ID, project.ID, "production", "", fallback, 1800, members)
	if err != nil {
		t.Fatal(err)
	}
	base := "/v1/projects/" + project.Slug + "/environments/production/release-sets/activations"
	var history api.ProjectReleaseActivationPage
	if rec := guardDo(t, e, http.MethodGet, base, nil, &history); rec.Code != http.StatusOK || len(history.Items) != 1 {
		t.Fatalf("activation history = %d %s", rec.Code, rec.Body)
	}
	path := base + "/" + history.Items[0].ID + "?change_timeline=true&since_activation=true&change_kind=config"
	var first api.ProjectReleaseActivationDiff
	if rec := guardDo(t, e, http.MethodGet, path, nil, &first); rec.Code != http.StatusOK ||
		first.ChangeTimeline == nil || first.ChangeTimeline.Through == nil {
		t.Fatalf("initial review = %d %s", rec.Code, rec.Body)
	}
	if err := store.DeactivateProjectReleaseSetIfActive(ctx, account.ID, project.ID, "production", graph.ID, fallback); err != nil {
		t.Fatal(err)
	}
	pinned := path + "&change_through=" + url.QueryEscape(first.ChangeTimeline.Through.Format(time.RFC3339Nano))
	if rec := guardDo(t, e, http.MethodGet, pinned, nil, &first); rec.Code != http.StatusOK {
		t.Fatalf("review pinned before deactivation = %d %s", rec.Code, rec.Body)
	}
	after := path + "&change_through=" + url.QueryEscape(time.Now().UTC().Format(time.RFC3339Nano))
	if rec := e.Do(t, http.MethodGet, after, nil, nil); rec.Code != http.StatusConflict {
		t.Fatalf("cutoff after deactivation = %d %s, want conflict", rec.Code, rec.Body)
	}
}

func (f *projectSinceActivationLedgerFixture) ProjectEnvironmentConfigAt(ctx context.Context, env state.ProjectEnvironment,
	at time.Time) (state.ProjectEnvironmentConfig, error) {
	if f.snapshotUnavailable {
		return state.ProjectEnvironmentConfig{}, state.ErrNotFound
	}
	return f.MemStore.ProjectEnvironmentConfigAt(ctx, env, at)
}

func (f *projectSinceActivationLedgerFixture) ListProjectEnvironmentSecretChanges(ctx context.Context, env state.ProjectEnvironment,
	after, through time.Time, before cursor.Key, limit int) (time.Time, []api.ProjectReleaseSealedVariableChange, error) {
	f.sealedReads++
	if f.sealedUnavailable {
		return time.Time{}, nil, state.ErrNotFound
	}
	return f.MemStore.ListProjectEnvironmentSecretChanges(ctx, env, after, through, before, limit)
}

func (f *projectSinceActivationLedgerFixture) ProjectEnvironmentSecretReleaseSummary(ctx context.Context, env state.ProjectEnvironment,
	after, through time.Time) (api.ProjectReleaseSealedVariableSummary, error) {
	if f.sealedUnavailable {
		return api.ProjectReleaseSealedVariableSummary{}, state.ErrNotFound
	}
	return f.MemStore.ProjectEnvironmentSecretReleaseSummary(ctx, env, after, through)
}

func TestProjectReleaseChangesSinceOneActivation(t *testing.T) {
	ctx := t.Context()
	e := apidserver.Setup(t, api.PlanPro)
	(*e.S()).EnablePlatformFlagForAll(platformflags.CustomerFlags)
	store, acct := *e.Store(), *e.Acct()
	project, err := store.CreateProject(ctx, state.Project{AccountID: acct.ID, Slug: "changes-since"})
	if err != nil {
		t.Fatal(err)
	}
	env, err := store.ProjectEnvironmentBySlug(ctx, acct.ID, project.ID, "production")
	if err != nil {
		t.Fatal(err)
	}
	app, err := store.CreateApp(ctx, state.App{AccountID: acct.ID, ProjectID: project.ID, Slug: "checkout",
		Status: state.AppActive, Manifest: state.AppManifest{RevisionPinTTLSeconds: 3600}})
	if err != nil {
		t.Fatal(err)
	}
	dep, err := store.CreateDeployment(ctx, state.Deployment{AppID: app.ID, Scope: "production", ImageDigest: "sha256:changes-since"})
	if err != nil {
		t.Fatal(err)
	}
	if err := store.MarkDeploymentLive(ctx, dep.ID); err != nil {
		t.Fatal(err)
	}
	if _, err := store.CreateApp(ctx, state.App{AccountID: acct.ID, ProjectID: project.ID, Slug: "outside-graph", Status: state.AppActive,
		PreviewOfSlug: app.Slug}); err != nil {
		t.Fatal(err)
	}
	activate := func() {
		t.Helper()
		if _, err := store.PublishProjectReleaseSet(ctx, acct.ID, project.ID, "production", 1800,
			[]state.ProjectReleaseMember{{AppID: app.ID, DeploymentID: dep.ID}}); err != nil {
			t.Fatal(err)
		}
	}
	const privateHost = "private.changes-since.example"
	action := func(rate float64) state.EdgeRuleAction {
		return state.EdgeRuleAction{Kind: state.EdgeRuleKindThrottle,
			Throttle: &state.EdgeRuleThrottleAction{RequestsPerSecond: rate, Burst: 5, KeyBy: "ip"}}
	}
	rule, err := store.CreateEdgeRule(ctx, state.CreateEdgeRuleParams{AccountID: acct.ID, AppID: app.ID,
		MatchHost: privateHost, MatchPath: "/checkout", Enabled: true, Kind: state.EdgeRuleKindThrottle, Action: action(100)})
	if err != nil {
		t.Fatal(err)
	}
	flagScope := state.FeatureFlagScope{AccountID: acct.ID, ProjectID: project.ID, EnvironmentID: env.ID}
	const privateRule = "fixture-private-rule"
	publishFlag := func(expected, restore int64, basisPoints int) {
		t.Helper()
		if _, err := store.UpdateFeatureFlags(ctx, state.FeatureFlagUpdate{Scope: flagScope, Actor: acct.ID,
			ExpectedVersion: expected, RestoreVersion: restore, Config: flags.Config{Flags: []flags.Flag{{
				Key: "checkout", Enabled: true, Default: false,
				Rules: []flags.Rule{{ID: privateRule, Value: true, Rollout: &basisPoints}},
			}}}}); err != nil {
			t.Fatal(err)
		}
	}
	writeSealed := func(key, hash string) {
		t.Helper()
		if _, err := store.SetProjectEnvironmentSecret(ctx, state.ProjectEnvironmentSecret{
			AccountID: acct.ID, ProjectID: project.ID, EnvironmentSlug: env.Slug, Key: key,
			Ciphertext: []byte("private-fixture-envelope"), Kid: "private-fixture-kid", ValueHash: hash,
		}, 10); err != nil {
			t.Fatal(err)
		}
	}
	const credentialKey = "CHECKOUT_CREDENTIAL"
	publishFlag(0, 0, 1000)
	writeSealed(credentialKey, "private-fixture-original-hash")
	activate()
	base := "/v1/projects/" + project.Slug + "/environments/production/release-sets/activations"
	var history api.ProjectReleaseActivationPage
	if rec := guardDo(t, e, http.MethodGet, base, nil, &history); rec.Code != http.StatusOK || len(history.Items) != 1 {
		t.Fatalf("only activation = %d %s", rec.Code, rec.Body)
	}
	anchor := history.Items[0]
	initial, err := store.RuntimeAppValuesForDeployment(ctx, acct.ID, app.ID, dep.ID)
	if err != nil || initial.ProjectConfig == nil || initial.ProjectConfig.Version != 0 {
		t.Fatalf("initial boot config = %+v %v", initial.ProjectConfig, err)
	}
	instance, err := store.CreateInstanceWithMode(ctx, app.ID, dep.ID, string(state.StateColdBooting), 128, state.DefaultLocalNodeName, "", string(state.InstanceModeService))
	if err != nil {
		t.Fatal(err)
	}
	if _, err := store.PublishInstanceRuntimeWithConfig(ctx, instance.ID, string(state.StateColdBooting), "fixture", "10.0.0.2", 1000,
		instance.WakeID, state.RuntimeConfigInputs{Scope: initial.Scope, Boundary: time.Now().UTC(), ProjectConfig: initial.ProjectConfig}); err != nil {
		t.Fatal(err)
	}
	publish := func(version int) {
		t.Helper()
		doc, hash, err := api.NormalizeProjectEnvironmentConfig([]byte(fmt.Sprintf(`{"CHECKOUT_TIMEOUT_MS":"private-fixture-%d"}`, version)))
		if err != nil {
			t.Fatal(err)
		}
		if _, err := store.CreateProjectEnvironmentConfigVersion(ctx, state.ProjectEnvironmentConfig{
			AccountID: acct.ID, ProjectID: project.ID, EnvironmentSlug: "production", Values: doc, ConfigHash: hash,
		}); err != nil {
			t.Fatal(err)
		}
	}
	publish(1)
	publishFlag(1, 0, 2500)
	publishFlag(2, 1, 1000)
	writeSealed(credentialKey, "private-fixture-rotated-hash")
	writeSealed(credentialKey, "private-fixture-second-rotation-hash")
	const temporaryKey = "TEMPORARY_CREDENTIAL"
	writeSealed(temporaryKey, "private-fixture-temporary-hash")
	if err := store.DeleteProjectEnvironmentSecret(ctx, acct.ID, project.ID, env.Slug, temporaryKey); err != nil {
		t.Fatal(err)
	}
	updateRate := func(rate float64, id int64, version int) state.EdgeRuleChange {
		t.Helper()
		nextAction := action(rate)
		edit, err := store.UpdateEdgeRule(ctx, rule.ID, state.UpdateEdgeRuleParams{Action: &nextAction})
		if err != nil {
			t.Fatal(err)
		}
		return state.EdgeRuleChange{ID: id, AppID: app.ID, RuleID: rule.ID, Operation: "updated", CreatedAt: edit.UpdatedAt,
			PolicyBatchID: id, PolicyBeforeVersion: version - 1, PolicyAfterVersion: version}
	}
	firstEdit := updateRate(20, 8, 2)
	lastEdit := updateRate(60, 9, 3)
	at := time.Now().UTC()
	fixture := &projectSinceActivationLedgerFixture{projectGatewayLedgerFixture: &projectGatewayLedgerFixture{MemStore: store,
		edits: []state.EdgeRuleChange{lastEdit, firstEdit},
		gateways: []state.ServingGatewayControlPlaneState{
			{DatabaseNow: at, LastEdgeRuleChangeID: 9, EdgeRulesObservedAt: at},
			{DatabaseNow: at, LastEdgeRuleChangeID: 8, EdgeRulesObservedAt: at},
		}}}
	*(*e.S()).Store() = statetest.NewMem(fixture)

	token, tokenHash, err := api.GenerateAPIKey()
	if err != nil {
		t.Fatal(err)
	}
	if _, err := store.CreateAPIKey(ctx, acct.ID, tokenHash, "release-reviewer", []string{api.ScopeAppsRead}); err != nil {
		t.Fatal(err)
	}
	viewer := map[string]string{"Authorization": "Bearer " + token}
	path := base + "/" + anchor.ID + "?change_timeline=true&since_activation=true"
	readDiff := func(extra string) api.ProjectReleaseActivationDiff {
		t.Helper()
		var result api.ProjectReleaseActivationDiff
		rec := e.Do(t, http.MethodGet, path+extra, nil, viewer)
		if err := json.Unmarshal(rec.Body.Bytes(), &result); err != nil || rec.Code != http.StatusOK ||
			result.Activation.ID != anchor.ID || result.AgainstActivation != nil ||
			result.ChangeTimeline == nil || result.ChangeTimeline.Through == nil ||
			strings.Contains(rec.Body.String(), privateHost) || strings.Contains(rec.Body.String(), "private-fixture-") ||
			strings.Contains(rec.Body.String(), privateRule) || strings.Contains(rec.Body.String(), `"ciphertext"`) ||
			strings.Contains(rec.Body.String(), `"value_hash"`) {
			t.Fatalf("changes since activation = %d %s", rec.Code, rec.Body)
		}
		return result
	}
	read := func(extra string) *api.ProjectReleaseChangeTimeline {
		t.Helper()
		return readDiff(extra).ChangeTimeline
	}
	checkGatewayNet := func(net *api.ProjectReleaseGatewayPolicyDiff, version int, rate float64) {
		t.Helper()
		if net == nil || net.Coverage != api.ProjectReleaseImpactComplete || len(net.Workloads) != 1 {
			t.Fatalf("gateway policy comparison = %+v", net)
		}
		row := net.Workloads[0]
		if row.AppID != app.ID || row.AppSlug != app.Slug || row.BaselineVersion != 1 || row.TargetVersion != version ||
			row.Diff.Status != api.ReleaseDiffRoutePolicyComplete || row.Diff.ChangeCount != 1 || len(row.Diff.Changes) != 1 {
			t.Fatalf("gateway workload comparison = %+v", row)
		}
		rule := row.Diff.Changes[0]
		if rule.Before == nil || rule.Before.RequestsPerSecond == nil || *rule.Before.RequestsPerSecond != 100 ||
			rule.After == nil || rule.After.RequestsPerSecond == nil || *rule.After.RequestsPerSecond != rate {
			t.Fatalf("gateway rate comparison = %+v", rule)
		}
	}
	checkSealedSummary := func(summary *api.ProjectReleaseSealedVariableSummary, rotations, keys int64) {
		t.Helper()
		if summary == nil || summary.Coverage != api.ProjectReleaseImpactComplete || summary.RecordingStartedAt == nil ||
			summary.KeyCount != keys || int64(len(summary.Items)) != keys {
			t.Fatalf("sealed variable summary = %+v", summary)
		}
		if !slices.ContainsFunc(summary.Items, func(item api.ProjectReleaseSealedVariableActivity) bool {
			return item.Key == credentialKey && item.Rotations == rotations && item.LatestOperation == "rotated" &&
				item.Lifecycle == "" && item.LatestRecordedAt.After(anchor.RecordedAt)
		}) || !slices.ContainsFunc(summary.Items, func(item api.ProjectReleaseSealedVariableActivity) bool {
			return item.Key == temporaryKey && item.Lifecycle == "added_then_removed" && item.Additions == 1 &&
				item.Removals == 1 && item.LatestOperation == "removed"
		}) {
			t.Fatalf("sealed variable activities = %+v", summary.Items)
		}
	}
	initialDiff := readDiff("")
	checkGatewayNet(initialDiff.GatewayPolicy, 3, 60)
	checkSealedSummary(initialDiff.SealedVariables, 2, 2)
	first := initialDiff.ChangeTimeline
	changes := []api.ProjectReleaseEnvironmentConfigChange{{Key: "CHECKOUT_TIMEOUT_MS", Kind: "added"}}
	if net := initialDiff.EnvironmentConfig; net == nil || net.Coverage != api.ProjectReleaseImpactComplete ||
		net.Baseline == nil || net.Baseline.Version != 0 || net.Target == nil || net.Target.Version != 1 ||
		!slices.Equal(net.Changes, changes) {
		t.Fatalf("net configuration changes = %+v", net)
	}
	if net := initialDiff.FeatureFlags; net == nil || net.Status != api.ReleaseDiffFeatureFlagsComplete ||
		net.Baseline.Version == nil || *net.Baseline.Version != 1 || net.Target.Version == nil || *net.Target.Version != 3 ||
		net.ChangeCount != 0 || len(net.Changes) != 0 || net.EnvironmentSettingsChanged {
		t.Fatalf("net flag changes after restoration = %+v", net)
	}
	const sealedChanges = 4
	const initialChanges = 5 + sealedChanges
	if len(first.Items) != initialChanges || len(first.Sources) != 5 || len(first.GatewayPolicies) != 2 {
		t.Fatalf("initial changes = %+v", first)
	}
	var gateway *api.ProjectReleaseGatewayEdit
	var config *api.ProjectReleaseConfigPublication
	var flagVersions []*api.ProjectReleaseFlagPublication
	var sealed *api.ProjectReleaseSealedVariableChange
	for _, event := range first.Items {
		if event.Gateway != nil && gateway == nil {
			gateway = event.Gateway
		}
		if event.Config != nil {
			config = event.Config
		}
		if event.Flag != nil {
			flagVersions = append(flagVersions, event.Flag)
		}
		if event.Sealed != nil && event.Sealed.Key == credentialKey && sealed == nil {
			sealed = event.Sealed
		}
	}
	if gateway == nil || gateway.Rollout == nil || gateway.Rollout.CaughtUp != 1 || gateway.Rollout.Behind != 1 ||
		gateway.PolicyBatchID != first.GatewayPolicies[0].ID || first.GatewayPolicies[0].Diff.Status != api.ReleaseDiffRoutePolicyComplete ||
		config == nil || config.Version != 1 || !slices.Equal(config.Changes, changes) {
		t.Fatalf("gateway and config evidence = %+v %+v", gateway, config)
	}
	if sealed == nil || sealed.Key != credentialKey || sealed.Operation != "rotated" || !sealed.RecordedAt.After(anchor.RecordedAt) {
		t.Fatalf("sealed rotation = %+v", sealed)
	}
	if len(flagVersions) != 2 || flagVersions[0].Version != 3 || flagVersions[0].RestoredFrom != 1 || flagVersions[1].Version != 2 {
		t.Fatalf("flag publications = %+v", flagVersions)
	}
	for i, pair := range [][2]int{{2500, 1000}, {1000, 2500}} {
		pub := flagVersions[i]
		if pub.Diff.Status != api.ReleaseDiffFeatureFlagsComplete || len(pub.Diff.Changes) != 1 || len(pub.Diff.Changes[0].Rollouts) != 1 {
			t.Fatalf("flag diff = %+v", pub)
		}
		rollout := pub.Diff.Changes[0].Rollouts[0]
		if rollout.BaselineBasisPoints != pair[0] || rollout.TargetBasisPoints != pair[1] {
			t.Fatalf("flag rollout = %+v", rollout)
		}
	}
	if adoption := first.RuntimeConfigAdoption; adoption == nil || adoption.LatestVersion == nil || *adoption.LatestVersion != 1 ||
		len(adoption.Workloads) != 1 || adoption.Workloads[0].Behind != 1 {
		t.Fatalf("current config adoption = %+v", adoption)
	}
	if fixture.last.Baseline.ID != anchor.ID || fixture.last.Target.ID != anchor.ID || !fixture.last.Through.Equal(*first.Through) {
		t.Fatalf("gateway query did not keep the anchor and cutoff: %+v", fixture.last)
	}
	pinned := "&change_through=" + url.QueryEscape(first.Through.Format(time.RFC3339Nano))
	fixture.missingWorkloadID = uuid.NewString()
	fixture.coverage = api.ProjectReleaseImpactPartial
	partial := readDiff(pinned)
	if policy := partial.GatewayPolicy; policy == nil || policy.Coverage != api.ProjectReleaseImpactPartial || len(policy.Workloads) != 1 {
		t.Fatalf("gateway comparison with one omitted workload = %+v", policy)
	}
	checkGatewaySource := func(diff api.ProjectReleaseActivationDiff, coverage api.ProjectReleaseImpactEvidence) {
		t.Helper()
		if !slices.ContainsFunc(diff.ChangeTimeline.Sources, func(source api.ProjectReleaseChangeSource) bool {
			return source.Kind == api.ProjectReleaseChangeGateway && source.Coverage == coverage
		}) {
			t.Fatalf("gateway timeline coverage = %+v, want %s", diff.ChangeTimeline.Sources, coverage)
		}
	}
	checkGatewaySource(partial, api.ProjectReleaseImpactPartial)
	fixture.omitWorkloads = true
	fixture.coverage = api.ProjectReleaseImpactUnavailable
	unavailable := readDiff(pinned)
	if policy := unavailable.GatewayPolicy; policy == nil || policy.Coverage != api.ProjectReleaseImpactUnavailable || len(policy.Workloads) != 0 {
		t.Fatalf("gateway comparison without readable workloads = %+v", policy)
	}
	checkGatewaySource(unavailable, api.ProjectReleaseImpactUnavailable)
	fixture.missingWorkloadID = ""
	fixture.omitWorkloads = false
	fixture.coverage = ""
	fixture.prunedVersion = 1
	unavailablePolicy := readDiff(pinned)
	if net := unavailablePolicy.GatewayPolicy; net == nil || net.Coverage != api.ProjectReleaseImpactUnavailable ||
		len(net.Workloads) != 1 || net.Workloads[0].Diff.Status != api.ReleaseDiffRoutePolicyUnavailable ||
		len(unavailablePolicy.ChangeTimeline.Items) != initialChanges {
		t.Fatalf("gateway snapshot loss hid the timeline: %+v", unavailablePolicy)
	}
	fixture.prunedVersion = 0
	fixture.snapshotUnavailable = true
	unavailableDiff := readDiff(pinned)
	if net := unavailableDiff.EnvironmentConfig; net == nil || net.Coverage != api.ProjectReleaseImpactUnavailable ||
		len(unavailableDiff.ChangeTimeline.Items) != initialChanges || unavailableDiff.FeatureFlags == nil ||
		unavailableDiff.FeatureFlags.Status != api.ReleaseDiffFeatureFlagsComplete {
		t.Fatalf("configuration snapshot loss hid other evidence: %+v", unavailableDiff)
	}
	fixture.snapshotUnavailable = false
	if page := read(pinned + "&change_kind=sealed"); len(page.Items) != sealedChanges ||
		!slices.ContainsFunc(page.Items, func(event api.ProjectReleaseChangeEvent) bool {
			return event.Sealed != nil && event.Sealed.ID == sealed.ID
		}) {
		t.Fatalf("sealed filter = %+v", page)
	}
	sealedReads := fixture.sealedReads
	if page := read(pinned + "&change_kind=flag"); len(page.Items) != 2 || page.Items[0].Flag == nil || fixture.sealedReads != sealedReads {
		t.Fatalf("flag filter = %+v", page)
	}
	fixture.sealedUnavailable = true
	sealedUnavailableDiff := readDiff(pinned)
	if page := sealedUnavailableDiff.ChangeTimeline; len(page.Items) != initialChanges-sealedChanges ||
		sealedUnavailableDiff.SealedVariables == nil || sealedUnavailableDiff.SealedVariables.Coverage != api.ProjectReleaseImpactUnavailable ||
		!slices.ContainsFunc(page.Items, func(event api.ProjectReleaseChangeEvent) bool {
			return event.Flag != nil
		}) || !slices.ContainsFunc(page.Sources, func(source api.ProjectReleaseChangeSource) bool {
		return source.Kind == api.ProjectReleaseChangeSealed && source.Coverage == api.ProjectReleaseImpactUnavailable
	}) {
		t.Fatalf("flag and sealed evidence with unavailable journal = %+v", page)
	}
	fixture.sealedUnavailable = false
	for version := 2; version <= api.ProjectActivationInterveningPageSize+1; version++ {
		publish(version)
	}
	fixedDiff := readDiff(pinned + "&change_kind=config")
	if old := fixedDiff.ChangeTimeline; len(old.Items) != 1 || !old.Through.Equal(*first.Through) ||
		fixedDiff.EnvironmentConfig == nil || fixedDiff.EnvironmentConfig.Target == nil || fixedDiff.EnvironmentConfig.Target.Version != 1 ||
		fixedDiff.FeatureFlags == nil || fixedDiff.FeatureFlags.Target.Version == nil || *fixedDiff.FeatureFlags.Target.Version != 3 {
		t.Fatalf("pinned comparison changed: %+v", fixedDiff)
	}
	page := read("")
	if len(page.Items) != api.ProjectActivationInterveningPageSize || page.NextBefore == "" || !page.Through.After(*first.Through) {
		t.Fatalf("refreshed first page = %+v", page)
	}
	publish(api.ProjectActivationInterveningPageSize + 2)
	publishFlag(3, 0, 7500)
	writeSealed(credentialKey, "private-fixture-third-rotation-hash")
	writeSealed("LATE_CREDENTIAL", "private-fixture-late-hash")
	fixture.edits = append([]state.EdgeRuleChange{updateRate(80, 10, 4)}, fixture.edits...)
	olderArg := "&change_before=" + url.QueryEscape(page.NextBefore)
	continuation := readDiff(olderArg)
	checkGatewayNet(continuation.GatewayPolicy, 3, 60)
	checkSealedSummary(continuation.SealedVariables, 2, 2)
	if older := continuation.ChangeTimeline; len(older.Items) != initialChanges || !older.Through.Equal(*page.Through) ||
		continuation.EnvironmentConfig == nil || continuation.EnvironmentConfig.Target == nil ||
		continuation.EnvironmentConfig.Target.Version != api.ProjectActivationInterveningPageSize+1 ||
		continuation.FeatureFlags == nil || continuation.FeatureFlags.Target.Version == nil || *continuation.FeatureFlags.Target.Version != 3 ||
		!slices.ContainsFunc(older.Items, func(event api.ProjectReleaseChangeEvent) bool {
			return event.Flag != nil && event.Flag.RestoredFrom == 1
		}) || !slices.ContainsFunc(older.Items, func(event api.ProjectReleaseChangeEvent) bool {
		return event.Sealed != nil && event.Sealed.ID == sealed.ID
	}) {
		t.Fatalf("continuation changed the window: %+v", older)
	}
	pinnedAndFiltered := readDiff(pinned + "&change_kind=sealed")
	checkGatewayNet(pinnedAndFiltered.GatewayPolicy, 3, 60)
	checkSealedSummary(pinnedAndFiltered.SealedVariables, 2, 2)
	refreshedDiff := readDiff("&change_kind=flag")
	checkGatewayNet(refreshedDiff.GatewayPolicy, 4, 80)
	checkSealedSummary(refreshedDiff.SealedVariables, 3, 3)
	if refreshed := refreshedDiff.ChangeTimeline; len(refreshed.Items) != 3 || refreshed.Items[0].Flag == nil || refreshed.Items[0].Flag.Version != 4 ||
		refreshedDiff.FeatureFlags == nil || refreshedDiff.FeatureFlags.Target.Version == nil || *refreshedDiff.FeatureFlags.Target.Version != 4 ||
		refreshedDiff.FeatureFlags.ChangeCount != 1 {
		t.Fatalf("refreshed flag window = %+v", refreshed)
	}

	// Restoring the base rate leaves a net change in the saved enforcement settings.
	originalAction := action(100)
	mode := api.EdgeRuleModeLog
	expiration := time.Now().UTC().Add(time.Hour)
	expiry := &expiration
	edited, err := store.UpdateEdgeRule(ctx, rule.ID, state.UpdateEdgeRuleParams{
		Action: &originalAction, Mode: &mode, ExpiresAt: &expiry,
		Match: &api.EdgeRuleMatchExpr{Field: "header:x-segment", Op: "eq", Value: "private-fixture-segment"},
	})
	if err != nil {
		t.Fatal(err)
	}
	fixture.edits = append([]state.EdgeRuleChange{{
		ID: 11, AppID: app.ID, RuleID: rule.ID, Operation: "updated", MatchHosts: []string{privateHost},
		CreatedAt: edited.UpdatedAt, PolicyBatchID: 11, PolicyBeforeVersion: 4, PolicyAfterVersion: 5,
	}}, fixture.edits...)
	policyDiff := readDiff("&change_kind=gateway")
	checkGatewayNet(policyDiff.GatewayPolicy, 5, 100)
	fields := []string{"mode", "expires_at", "match_expression"}
	if change := policyDiff.GatewayPolicy.Workloads[0].Diff.Changes[0]; !slices.Equal(change.ChangedFields, fields) {
		t.Fatalf("net gateway enforcement changes = %+v", change)
	}
	batches := policyDiff.ChangeTimeline.GatewayPolicies
	if len(batches) == 0 || len(batches[0].Diff.Changes) != 1 ||
		!slices.Equal(batches[0].Diff.Changes[0].ChangedFields, append(fields, "action")) {
		t.Fatalf("gateway edit batch omitted enforcement changes: %+v", batches)
	}
	for _, invalid := range []string{olderArg + pinned, olderArg + "&change_kind=gateway", "&change_kind=activation", "&against_activation=" + anchor.ID} {
		if rec := guardDo(t, e, http.MethodGet, path+invalid, nil, nil); rec.Code != http.StatusBadRequest {
			t.Fatalf("invalid window = %d %s", rec.Code, rec.Body)
		}
	}
	activate()
	if older := read(olderArg); !older.Through.Equal(*page.Through) || len(older.Items) != initialChanges {
		t.Fatalf("continuation moved after a newer activation: %+v", older)
	}
	if rec := guardDo(t, e, http.MethodGet, path, nil, nil); rec.Code != http.StatusConflict {
		t.Fatalf("an inactive anchor accepted a fresh window: %d %s", rec.Code, rec.Body)
	}
}
