package apidserver_test

import (
	"context"
	"net/http"
	"net/url"
	"slices"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/apid/apidserver"
	"github.com/onebox-faas/faas/pkg/cursor"
	"github.com/onebox-faas/faas/pkg/state"
)

// MemStore retains rule set versions. The mutation ledger used by this
// endpoint is a PostgreSQL capability.
type projectGatewayLedgerFixture struct {
	*state.MemStore // teststorecheck:allow exposes optional release history and gateway evidence readers
	edits           []state.EdgeRuleChange
	last            state.ProjectReleaseGatewayEditQuery
	prunedVersion   int
	gateways        []state.ServingGatewayControlPlaneState
	gatewayReads    int
	coverage        api.ProjectReleaseImpactEvidence
}

func (f *projectGatewayLedgerFixture) ListProjectReleaseGatewayEdits(_ context.Context, q state.ProjectReleaseGatewayEditQuery) (state.ProjectReleaseGatewayEditHistory, error) {
	f.last = q
	through := q.Through
	if through.IsZero() {
		through = q.Target.RecordedAt
	}
	var result []state.EdgeRuleChange
	for _, edit := range f.edits {
		if !slices.Contains(q.AppIDs, edit.AppID) || !edit.CreatedAt.After(q.Baseline.RecordedAt) || edit.CreatedAt.After(through) {
			continue
		}
		if !q.BeforeAt.IsZero() && (edit.CreatedAt.After(q.BeforeAt) || edit.CreatedAt.Equal(q.BeforeAt) && edit.ID >= q.BeforeID) {
			continue
		}
		result = append(result, edit)
	}
	coverage := f.coverage
	if coverage == "" {
		coverage = api.ProjectReleaseImpactComplete
	}
	return state.ProjectReleaseGatewayEditHistory{Edits: result, Coverage: coverage}, nil
}

func (f *projectGatewayLedgerFixture) ListServingGatewayControlPlaneStates(_ context.Context) ([]state.ServingGatewayControlPlaneState, error) {
	f.gatewayReads++
	return f.gateways, nil
}

func (f *projectGatewayLedgerFixture) GetEdgeRuleSetVersion(ctx context.Context, appID string, version int) (state.EdgeRuleSetVersion, error) {
	if version == f.prunedVersion {
		return state.EdgeRuleSetVersion{}, state.ErrNotFound
	}
	return f.MemStore.GetEdgeRuleSetVersion(ctx, appID, version)
}

func TestProjectReleaseTimelineReviewsGatewayEditsWithoutWorkloadChanges(t *testing.T) {
	ctx := t.Context()
	e := apidserver.Setup(t, api.PlanPro)
	store, acct := *e.Store(), *e.Acct()
	project, err := store.CreateProject(ctx, state.Project{AccountID: acct.ID, Slug: "timeline-gateway"})
	if err != nil {
		t.Fatal(err)
	}
	env, err := store.ProjectEnvironmentBySlug(ctx, acct.ID, project.ID, "production")
	if err != nil {
		t.Fatal(err)
	}
	app, err := store.CreateApp(ctx, state.App{AccountID: acct.ID, ProjectID: project.ID, Slug: "payments", Status: state.AppActive,
		Manifest: state.AppManifest{RevisionPinTTLSeconds: 3600}})
	if err != nil {
		t.Fatal(err)
	}
	dep, err := store.CreateDeployment(ctx, state.Deployment{AppID: app.ID, Scope: env.Slug, ImageDigest: "sha256:timeline-gateway"})
	if err != nil {
		t.Fatal(err)
	}
	if err := store.MarkDeploymentLive(ctx, dep.ID); err != nil {
		t.Fatal(err)
	}
	activate := func() {
		t.Helper()
		if _, err := store.PublishProjectReleaseSet(ctx, acct.ID, project.ID, env.Slug, 1800,
			[]state.ProjectReleaseMember{{AppID: app.ID, DeploymentID: dep.ID}}); err != nil {
			t.Fatal(err)
		}
	}
	action := func(rate float64) state.EdgeRuleAction {
		return state.EdgeRuleAction{Kind: state.EdgeRuleKindThrottle,
			Throttle: &state.EdgeRuleThrottleAction{RequestsPerSecond: rate, Burst: 5, KeyBy: "ip"}}
	}
	const privateHost = "private.history.example"
	rule, err := store.CreateEdgeRule(ctx, state.CreateEdgeRuleParams{AccountID: acct.ID, AppID: app.ID,
		MatchHost: privateHost, MatchPath: "/payments", Enabled: true, Kind: state.EdgeRuleKindThrottle, Action: action(100)})
	if err != nil {
		t.Fatal(err)
	}
	fixture := &projectGatewayLedgerFixture{MemStore: store}
	activate()
	for i, rate := range []float64{20, 100} {
		next := action(rate)
		edited, err := store.UpdateEdgeRule(ctx, rule.ID, state.UpdateEdgeRuleParams{Action: &next})
		if err != nil {
			t.Fatal(err)
		}
		fixture.edits = append(fixture.edits, state.EdgeRuleChange{ID: int64(i + 1),
			AppID: app.ID, RuleID: rule.ID, Operation: "updated", MatchHosts: []string{privateHost}, CreatedAt: edited.UpdatedAt,
			PolicyBatchID: int64(i + 1), PolicyBeforeVersion: i + 1, PolicyAfterVersion: i + 2})
	}
	slices.Reverse(fixture.edits)
	activate()

	// The same workload revision serves both activations. Fresh gateway reports
	// are classified against the edit ID and the database clock.
	at := time.Now().UTC().Add(time.Minute)
	fixture.gateways = []state.ServingGatewayControlPlaneState{
		{NodeName: "private-gateway-caught-up", DatabaseNow: at, LastEdgeRuleChangeID: 2, EdgeRulesObservedAt: at},
		{NodeName: "private-gateway-behind", DatabaseNow: at, LastEdgeRuleChangeID: 1, EdgeRulesObservedAt: at},
		{NodeName: "private-gateway-stale", DatabaseNow: at, LastEdgeRuleChangeID: 2, EdgeRulesObservedAt: at.Add(-2 * api.TrafficRuntimeObservationFreshness)},
		{NodeName: "private-gateway-missing", DatabaseNow: at},
		{NodeName: "private-gateway-future", DatabaseNow: at, LastEdgeRuleChangeID: 2, EdgeRulesObservedAt: at.Add(time.Second)},
	}
	path := "/v1/projects/" + project.Slug + "/environments/production/release-sets/activations"
	var history api.ProjectReleaseActivationPage
	if rec := guardDo(t, e, http.MethodGet, path, nil, &history); rec.Code != http.StatusOK || len(history.Items) != 2 {
		t.Fatalf("activation history = %d %s", rec.Code, rec.Body)
	}
	pair := path + "/" + history.Items[0].ID + "?against_activation=" + history.Items[1].ID
	read := func(query string) api.ProjectReleaseActivationDiff {
		t.Helper()
		var diff api.ProjectReleaseActivationDiff
		rec := guardDo(t, e, http.MethodGet, pair+query, nil, &diff)
		if rec.Code != http.StatusOK || strings.Contains(rec.Body.String(), privateHost) ||
			strings.Contains(rec.Body.String(), "private-gateway-") ||
			strings.Contains(rec.Body.String(), `"match_host":`) || strings.Contains(rec.Body.String(), `"action":`) {
			t.Fatalf("review response = %d %s", rec.Code, rec.Body)
		}
		return diff
	}
	unsupported := read("&impact_timeline=true").ImpactTimeline
	if unsupported == nil || unsupported.GatewayEdits == nil || unsupported.GatewayEdits.Coverage != api.ProjectReleaseImpactUnavailable {
		t.Fatalf("unsupported history = %+v", unsupported)
	}
	*(*e.S()).Store() = fixture
	if plain := read(""); plain.ImpactTimeline != nil {
		t.Fatalf("plain activation diff includes opt-in history: %+v", plain)
	}
	review := read("&impact_timeline=true")
	page := review.ImpactTimeline.GatewayEdits
	if len(review.Workloads) != 0 || page == nil || page.Coverage != api.ProjectReleaseImpactComplete ||
		len(page.Items) != 2 || len(page.PolicyBatches) != 2 || page.NextBefore != "" {
		t.Fatalf("gateway edits for an unchanged workload = %+v", review)
	}
	for i, item := range page.Items {
		if item.RuleID != rule.ID || item.AppID != app.ID || item.AppSlug != app.Slug ||
			item.Operation != "updated" || item.ID != strconv.Itoa(2-i) || !item.RecordedAt.Equal(fixture.edits[i].CreatedAt) {
			t.Fatalf("gateway edit %d = %+v", i, item)
		}
	}
	checkRollout := func(edit api.ProjectReleaseGatewayEdit, caughtUp, behind int) {
		t.Helper()
		rollout := edit.Rollout
		if rollout == nil || rollout.Status != api.ProjectReleaseGatewayRolloutObserved ||
			rollout.ObservedAt == nil || !rollout.ObservedAt.Equal(at) || rollout.Serving != 5 ||
			rollout.CaughtUp != caughtUp || rollout.Behind != behind || rollout.Unknown != 3 {
			t.Fatalf("gateway rollout for edit %s = %+v", edit.ID, rollout)
		}
	}
	checkRollout(page.Items[0], 1, 1)
	checkRollout(page.Items[1], 2, 0)
	if fixture.gatewayReads != 1 {
		t.Fatalf("gateway roster read %d times for one page", fixture.gatewayReads)
	}
	fixture.gateways[1].LastEdgeRuleChangeID = 2
	live := read("&change_timeline=true&change_kind=gateway").ChangeTimeline
	if live == nil || len(live.Items) != 2 || live.Items[0].Gateway == nil || len(live.GatewayPolicies) != 2 ||
		live.Items[0].Gateway.PolicyBatchID != page.Items[0].PolicyBatchID {
		t.Fatalf("gateway rollout in the change timeline = %+v", live)
	}
	checkRollout(*live.Items[0].Gateway, 2, 0)
	if fixture.gatewayReads != 2 {
		t.Fatalf("gateway roster read %d times across two pages", fixture.gatewayReads)
	}
	rates := [][2]float64{{20, 100}, {100, 20}}
	for i, batch := range page.PolicyBatches {
		if batch.ID != page.Items[i].PolicyBatchID || batch.AppID != app.ID ||
			batch.BeforeVersion != 2-i || batch.AfterVersion != 3-i || batch.Diff.Status != api.ReleaseDiffRoutePolicyComplete ||
			len(batch.Diff.Changes) != 1 || batch.Diff.Changes[0].RuleID != rule.ID {
			t.Fatalf("policy batch %d = %+v", i, batch)
		}
		change := batch.Diff.Changes[0]
		if change.Before == nil || change.After == nil || change.Before.RequestsPerSecond == nil || change.After.RequestsPerSecond == nil ||
			*change.Before.RequestsPerSecond != rates[i][0] || *change.After.RequestsPerSecond != rates[i][1] {
			t.Fatalf("policy rates %d = %+v", i, change)
		}
	}
	if fixture.last.AccountID != acct.ID || fixture.last.ProjectID != project.ID || fixture.last.EnvironmentID != env.ID ||
		!slices.Equal(fixture.last.AppIDs, []string{app.ID}) {
		t.Fatalf("gateway edit scope = %+v", fixture.last)
	}
	key := cursor.Encode(cursor.Key{CreatedAt: page.Items[0].RecordedAt, ID: page.Items[0].ID})
	continuation := "&gateway_before=" + url.QueryEscape(key)
	older := read("&impact_timeline=true" + continuation).ImpactTimeline
	if len(older.Items) != 0 || older.FlagPublications != nil || len(older.GatewayEdits.Items) != 1 ||
		older.GatewayEdits.Items[0].ID != "1" {
		t.Fatalf("gateway continuation = %+v", older)
	}
	checkRollout(older.GatewayEdits.Items[0], 2, 0)
	fixture.gateways = nil
	fixture.prunedVersion = 2
	missing := read("&impact_timeline=true").ImpactTimeline.GatewayEdits
	if len(missing.Items) != 2 || len(missing.PolicyBatches) != 2 || missing.Coverage != api.ProjectReleaseImpactComplete ||
		missing.PolicyBatches[0].Diff.Status != api.ReleaseDiffRoutePolicyUnavailable ||
		missing.Items[0].Rollout == nil || missing.Items[0].Rollout.Status != api.ProjectReleaseGatewayRolloutUnavailable {
		t.Fatalf("pruned policy details = %+v", missing)
	}
	fixture.edits[1].PolicyBatchID = 0
	legacy := read("&impact_timeline=true").ImpactTimeline.GatewayEdits
	if len(legacy.Items) != 2 || legacy.Items[1].PolicyBatchID != "" || len(legacy.PolicyBatches) != 1 {
		t.Fatalf("legacy gateway history = %+v", legacy)
	}
	for _, invalid := range []string{continuation, "&impact_timeline=true&gateway_before=broken", "&impact_timeline=true&flag_before=2" + continuation} {
		if rec := guardDo(t, e, http.MethodGet, pair+invalid, nil, nil); rec.Code != http.StatusBadRequest {
			t.Fatalf("invalid cursor %s = %d %s", invalid, rec.Code, rec.Body)
		}
	}
}
