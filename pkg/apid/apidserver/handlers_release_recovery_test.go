package apidserver_test

import (
	"encoding/json"
	"net/http"
	"net/url"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/apid/apidserver"
	"github.com/onebox-faas/faas/pkg/apid/insights"
	"github.com/onebox-faas/faas/pkg/cursor"
	"github.com/onebox-faas/faas/pkg/platformflags"
	"github.com/onebox-faas/faas/pkg/state"
)

func TestReleaseRecoveryHTTPTracksCaptureAndFix(t *testing.T) {
	e := apidserver.Setup(t, api.PlanPro)
	(*e.S()).EnablePlatformFlagForAll(platformflags.ProductAnalytics)
	(*e.S()).EnablePlatformFlagForAll(platformflags.SavedInsights)
	ctx := t.Context()
	store, accountID := *e.Store(), e.Acct().ID
	project, err := store.CreateProject(ctx, state.Project{AccountID: accountID, Slug: "shop"})
	if err != nil {
		t.Fatal(err)
	}
	env, err := store.ProjectEnvironmentBySlug(ctx, accountID, project.ID, "production")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := store.CreateProjectEnvironment(ctx, state.ProjectEnvironment{AccountID: accountID, ProjectID: project.ID, Slug: "staging"}); err != nil {
		t.Fatal(err)
	}
	customer, _, err := store.CreatePlatformTenant(ctx, accountID, "checkout-customer", "Checkout Customer", 10)
	if err != nil {
		t.Fatal(err)
	}
	track := func(events ...state.FlagConversionEvent) {
		t.Helper()
		out, err := store.IngestFlagEvents(ctx, state.FlagEventIngest{
			Scope:     state.FeatureFlagScope{AccountID: accountID, ProjectID: project.ID, EnvironmentID: env.ID},
			Analytics: true, Quota: 100, MaxNames: 10, MaxPropertyKeys: 10, Now: time.Now(), Events: events,
		})
		if err != nil || out.Accepted != len(events) {
			t.Fatalf("seed events: %+v, %v", out, err)
		}
	}
	now := time.Now().UTC().Truncate(time.Microsecond)
	activation := api.ProjectReleaseActivation{ID: uuid.NewString(), ReleaseID: uuid.NewString(), RecordedAt: now.Add(-72 * time.Hour)}
	track(state.FlagConversionEvent{CustomerID: customer.ID, Name: "checkout", At: activation.RecordedAt.Add(time.Hour)},
		state.FlagConversionEvent{CustomerID: customer.ID, Name: "retry_payment", At: activation.RecordedAt.Add(90 * time.Minute)})
	funnel := api.InsightFunnelRequest{Window: "1h", Steps: []api.InsightStepRequest{{Event: "checkout"}, {Event: "paid"}}}
	evidence, err := insights.CompareSavedFunnelRelease(ctx, store, env.ID, activation,
		api.InsightFunnelPeriodRequest{Funnel: funnel, RangeDays: 1, SegmentProperty: "device"}, 30, now)
	if err != nil {
		t.Fatal(err)
	}
	review := api.AnalyticsReleaseReview{
		AnalyticsReleaseReviewSummary: api.AnalyticsReleaseReviewSummary{
			ID: uuid.NewString(), ReportName: "Checkout", Kind: api.AnalyticsReviewFunnelReleaseComparison,
			ReleaseID: activation.ReleaseID, CreatedAt: now,
		},
		Query: &funnel, ReportKey: "checkout", RequestedFrom: evidence.Comparison.Previous.From,
		ReleaseComparison: &api.FunnelReleaseComparisonEvidence{InsightFunnelReleaseComparison: evidence, EvaluatedAt: now},
	}
	if err := store.SaveFunnelReleaseReview(ctx, env.ID, review); err != nil {
		t.Fatal(err)
	}
	base := "/v1/projects/shop/environments/production/insights/release-reviews/" + review.ID + "/recoveries"
	capture := map[string]any{"name": "Checkout retries", "event": "retry_payment", "step": 1, "expected_accounts": 2}
	res := e.Do(t, http.MethodPost, base, capture, nil)
	apidserver.AssertProblem(t, res, http.StatusConflict, "release_recovery_membership_changed")
	capture["expected_accounts"] = 1
	res = e.Do(t, http.MethodPost, base, capture, nil)
	var recovery insights.ReleaseRecovery
	if err := json.Unmarshal(res.Body.Bytes(), &recovery); err != nil || res.Code != http.StatusCreated || recovery.Fix != nil ||
		recovery.Accounts != 1 || recovery.RecoveryEvent != "paid" || recovery.ReviewID != review.ID {
		t.Fatalf("capture = %d %s", res.Code, res.Body.String())
	}
	res = e.Do(t, http.MethodGet, base, nil, nil)
	var list struct{ Recoveries []insights.ReleaseRecovery }
	if err := json.Unmarshal(res.Body.Bytes(), &list); err != nil || res.Code != http.StatusOK ||
		len(list.Recoveries) != 1 || list.Recoveries[0].ID != recovery.ID {
		t.Fatalf("list = %d %s", res.Code, res.Body.String())
	}
	app, err := store.CreateApp(ctx, state.App{AccountID: accountID, ProjectID: project.ID, Slug: "checkout", Status: state.AppActive,
		Manifest: state.AppManifest{RevisionPinTTLSeconds: 3600}})
	if err != nil {
		t.Fatal(err)
	}
	dep, err := store.CreateDeployment(ctx, state.Deployment{AppID: app.ID, Scope: env.Slug, ImageDigest: "sha256:checkout-fix",
		Kind: state.DeploymentKindImage, TrafficPercentExplicit: true})
	if err != nil {
		t.Fatal(err)
	}
	if err := store.MarkDeploymentLive(ctx, dep.ID); err != nil {
		t.Fatal(err)
	}
	if _, err := store.PublishProjectReleaseSet(ctx, accountID, project.ID, env.Slug, 1800,
		[]state.ProjectReleaseMember{{AppID: app.ID, DeploymentID: dep.ID}}); err != nil {
		t.Fatal(err)
	}
	activations, err := store.ListProjectReleaseActivationEvents(ctx, accountID, project.ID, env.Slug, cursor.Key{}, 1)
	if err != nil || len(activations) != 1 {
		t.Fatalf("fix activations = %+v, %v", activations, err)
	}
	fix := activations[0]
	path := base + "/" + recovery.ID
	res = e.Do(t, http.MethodGet, path+"?validation_activation_id="+fix.ID, nil, nil)
	var preview insights.ReleaseRecoveryDetail
	if err := json.Unmarshal(res.Body.Bytes(), &preview); err != nil || res.Code != http.StatusOK || preview.ValidationSetup == nil ||
		preview.ValidationSetup.WindowDays != 1 || len(preview.ValidationSetup.Options) != 3 || !preview.ValidationSetup.Options[1].Available ||
		!preview.ValidationSetup.Options[1].ReadyAt.Equal(fix.RecordedAt.Add(73*time.Hour)) {
		t.Fatalf("validation setup = %d %s", res.Code, res.Body.String())
	}
	res = e.Do(t, http.MethodPut, path+"/fix", map[string]any{"activation_id": fix.ID, "validation_window_days": 2}, nil)
	if res.Code != http.StatusBadRequest {
		t.Fatalf("invalid window = %d %s", res.Code, res.Body.String())
	}
	target := api.ReleaseRecoveryValidationTarget{DropOffReductionBPS: 500, MinAccounts: 100}
	res = e.Do(t, http.MethodPut, path+"/fix", map[string]any{
		"activation_id": fix.ID, "validation_target": api.ReleaseRecoveryValidationTarget{DropOffReductionBPS: 500},
	}, nil)
	if res.Code != http.StatusBadRequest {
		t.Fatalf("invalid target = %d %s", res.Code, res.Body.String())
	}
	res = e.Do(t, http.MethodPut, path+"/fix", map[string]any{"activation_id": fix.ID, "validation_target": target, "validation_window_days": 3}, nil)
	if err := json.Unmarshal(res.Body.Bytes(), &recovery); err != nil || res.Code != http.StatusOK || recovery.Fix == nil || recovery.Fix.ID != fix.ID ||
		recovery.ValidationWindowDays != 3 || recovery.ValidationTarget == nil || *recovery.ValidationTarget != target {
		t.Fatalf("set fix = %d %s", res.Code, res.Body.String())
	}
	track(state.FlagConversionEvent{CustomerID: customer.ID, Name: "paid", At: fix.RecordedAt})
	res = e.Do(t, http.MethodGet, path, nil, nil)
	var detail insights.ReleaseRecoveryDetail
	if err := json.Unmarshal(res.Body.Bytes(), &detail); err != nil || res.Code != http.StatusOK || detail.Progress == nil ||
		detail.Progress.Status != "tracking" || detail.Progress.Counts == nil || detail.Progress.Counts.Recovered != 1 {
		t.Fatalf("recovery details = %d %s", res.Code, res.Body.String())
	}
	if schedule := detail.ValidationSchedule; schedule == nil || schedule.Status != "scheduled" || schedule.ReadyAt == nil ||
		!schedule.ReadyAt.Equal(fix.RecordedAt.Add(73*time.Hour)) {
		t.Fatalf("unstarted validation schedule = %+v", schedule)
	}
	query := url.Values{"activation_id": {fix.ID}, "observed_until": {detail.Progress.ObservedUntil.Format(time.RFC3339Nano)}, "outcome": {"recovered"}}
	res = e.Do(t, http.MethodGet, path+"/accounts?"+query.Encode(), nil, nil)
	var page insights.ReleaseRecoveryAccountsPage
	if err := json.Unmarshal(res.Body.Bytes(), &page); err != nil || res.Code != http.StatusOK || page.Total != 1 || len(page.Accounts) != 1 ||
		page.Accounts[0].CustomerID != customer.ID || page.Accounts[0].RecoveredAt == nil || !page.Accounts[0].RecoveredAt.Equal(fix.RecordedAt) {
		t.Fatalf("recovered accounts = %d %s", res.Code, res.Body.String())
	}
	query.Set("outcome", "remaining")
	res = e.Do(t, http.MethodGet, path+"/accounts?"+query.Encode(), nil, nil)
	if err := json.Unmarshal(res.Body.Bytes(), &page); err != nil || res.Code != http.StatusOK || page.Total != 0 || len(page.Accounts) != 0 {
		t.Fatalf("remaining accounts = %d %s", res.Code, res.Body.String())
	}
	query.Set("activation_id", uuid.NewString())
	res = e.Do(t, http.MethodGet, path+"/accounts?"+query.Encode(), nil, nil)
	apidserver.AssertProblem(t, res, http.StatusConflict, "release_recovery_fix_changed")
	foreign := "/v1/projects/shop/environments/staging/insights/release-reviews/" + review.ID + "/recoveries/" + recovery.ID
	if res := e.Do(t, http.MethodGet, foreign, nil, nil); res.Code != http.StatusNotFound {
		t.Fatalf("cross-environment recovery = %d %s", res.Code, res.Body.String())
	}
	if res := e.Do(t, http.MethodGet, foreign+"/accounts?"+query.Encode(), nil, nil); res.Code != http.StatusNotFound {
		t.Fatalf("cross-environment recovery accounts = %d %s", res.Code, res.Body.String())
	}
	validationPath := path + "/validation"
	res = e.Do(t, http.MethodPost, validationPath, map[string]string{"activation_id": fix.ID}, nil)
	var pending struct {
		ReadyAt time.Time `json:"ready_at"`
	}
	if err := json.Unmarshal(res.Body.Bytes(), &pending); err != nil || res.Code != http.StatusAccepted || !pending.ReadyAt.Equal(fix.RecordedAt.Add(73*time.Hour)) {
		t.Fatalf("pending fix validation = %d %s", res.Code, res.Body.String())
	}
	legacy := insights.ReleaseRecoveryValidation{
		Before: insights.ReleaseRecoveryValidationPeriod{
			From: fix.RecordedAt.Add(-73 * time.Hour), Until: fix.RecordedAt.Add(-time.Hour), ReachedStep: 100, HitPath: 10,
		},
		After: insights.ReleaseRecoveryValidationPeriod{
			From: fix.RecordedAt, Until: fix.RecordedAt.Add(72 * time.Hour), ReachedStep: 100, HitPath: 10,
		},
		ObservationUntil: pending.ReadyAt, SavedAt: pending.ReadyAt,
	}
	legacyJSON, err := json.Marshal(legacy)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := store.SaveReleaseRecoveryValidation(ctx, env.ID, review.ID, recovery.ID, fix.ID, 3, legacyJSON); err != nil {
		t.Fatal(err)
	}
	mature := api.ProjectReleaseActivation{ID: uuid.NewString(), ReleaseID: uuid.NewString(), RecordedAt: now.Add(-40 * time.Hour)}
	entrant, _, err := store.CreatePlatformTenant(ctx, accountID, "validation-entrant", "Validation entrant", 10)
	if err != nil {
		t.Fatal(err)
	}
	affected, _, err := store.CreatePlatformTenant(ctx, accountID, "affected-entrant", "Affected entrant", 10)
	if err != nil {
		t.Fatal(err)
	}
	properties := map[string]string{"device": "desktop"}
	track(
		state.FlagConversionEvent{CustomerID: entrant.ID, Name: "checkout", At: mature.RecordedAt.Add(-27 * time.Hour), Properties: properties},
		state.FlagConversionEvent{CustomerID: entrant.ID, Name: "retry_payment", At: mature.RecordedAt.Add(-26*time.Hour - 30*time.Minute)},
		state.FlagConversionEvent{CustomerID: entrant.ID, Name: "paid", At: mature.RecordedAt.Add(-25 * time.Hour)},
		state.FlagConversionEvent{CustomerID: entrant.ID, Name: "checkout", At: mature.RecordedAt.Add(-2 * time.Hour), Properties: properties},
		state.FlagConversionEvent{CustomerID: entrant.ID, Name: "retry_payment", At: mature.RecordedAt.Add(-90 * time.Minute)},
		state.FlagConversionEvent{CustomerID: entrant.ID, Name: "checkout", At: mature.RecordedAt.Add(time.Hour), Properties: properties},
		state.FlagConversionEvent{CustomerID: entrant.ID, Name: "paid", At: mature.RecordedAt.Add(90 * time.Minute)},
		state.FlagConversionEvent{CustomerID: affected.ID, Name: "checkout", At: mature.RecordedAt.Add(2 * time.Hour), Properties: properties},
		state.FlagConversionEvent{CustomerID: affected.ID, Name: "retry_payment", At: mature.RecordedAt.Add(150 * time.Minute)},
	)
	if _, err := store.SetReleaseRecoveryFix(ctx, env.ID, review.ID, recovery.ID, mature, &state.ReleaseRecoveryFixSettings{Target: &state.ReleaseRecoveryTargetChange{Target: &target}}); err != nil {
		t.Fatal(err)
	}
	res = e.Do(t, http.MethodPost, validationPath, map[string]string{"activation_id": fix.ID}, nil)
	apidserver.AssertProblem(t, res, http.StatusConflict, "release_recovery_fix_changed")
	res = e.Do(t, http.MethodPost, validationPath, map[string]string{"activation_id": mature.ID}, nil)
	var validation insights.ReleaseRecoveryValidation
	if err := json.Unmarshal(res.Body.Bytes(), &validation); err != nil || res.Code != http.StatusOK || validation.SavedAt.IsZero() || validation.ReleaseID != mature.ReleaseID ||
		!validation.After.From.Equal(mature.RecordedAt) || !validation.ObservationUntil.Equal(mature.RecordedAt.Add(25*time.Hour)) {
		t.Fatalf("saved fix validation = %d %s", res.Code, res.Body.String())
	}
	if validation.Segments == nil || validation.Segments.Property != "device" || len(validation.Segments.Rows) != 1 {
		t.Fatalf("saved segment breakdown = %d %s", res.Code, res.Body.String())
	}
	desktop := validation.Segments.Rows[0]
	if desktop.Filter.Value == nil || *desktop.Filter.Value != "desktop" || desktop.Before.HitPath != 1 ||
		desktop.Before.ReachedStep != 1 || desktop.After.ReachedStep != 2 || desktop.After.HitPath != 1 ||
		desktop.DropOffChangePP == nil || *desktop.DropOffChangePP != -50 {
		t.Fatalf("desktop validation = %+v", desktop)
	}
	res = e.Do(t, http.MethodGet, path, nil, nil)
	if err := json.Unmarshal(res.Body.Bytes(), &detail); err != nil || res.Code != http.StatusOK || detail.Validation == nil || !detail.Validation.SavedAt.Equal(validation.SavedAt) ||
		detail.Validation.Segments == nil || len(detail.Validation.Segments.Rows) != 1 {
		t.Fatalf("linked fix validation = %d %s", res.Code, res.Body.String())
	}
	if schedule := detail.ValidationSchedule; schedule == nil || schedule.Status != "ready" {
		t.Fatalf("saved validation schedule = %+v", schedule)
	}
	if detail.ValidationAssessment == nil || detail.ValidationAssessment.Status != insights.ReleaseRecoveryInsufficientData {
		t.Fatalf("saved target assessment = %+v", detail.ValidationAssessment)
	}
	if detail.ValidationWindowDays != 1 {
		t.Fatalf("legacy validation window = %d", detail.ValidationWindowDays)
	}
	if detail.Fix == nil || detail.Fix.ID != mature.ID || len(detail.ValidationHistory) != 1 {
		t.Fatalf("current fix and past attempts = %d %s", res.Code, res.Body.String())
	}
	previous := detail.ValidationHistory[0]
	if previous.ActivationID != fix.ID || previous.WindowDays != 3 || previous.Validation.ReleaseID != fix.ReleaseID ||
		previous.Validation.After != legacy.After || previous.Validation.Segments != nil || previous.Target == nil || *previous.Target != target ||
		previous.Assessment == nil || previous.Assessment.Status != insights.ReleaseRecoveryTargetMissed {
		t.Fatalf("hydrated previous fix = %+v", previous)
	}
	accountQuery := url.Values{"activation_id": {mature.ID}, "segment_index": {"0"}}
	validationAccounts := validationPath + "/accounts?" + accountQuery.Encode()
	res = e.Do(t, http.MethodGet, validationAccounts, nil, nil)
	var affectedPage insights.FunnelAccountsPage
	if err := json.Unmarshal(res.Body.Bytes(), &affectedPage); err != nil || res.Code != http.StatusOK || affectedPage.Total != 1 || len(affectedPage.Accounts) != 1 ||
		affectedPage.Accounts[0].CustomerID != affected.ID || affectedPage.Accounts[0].Name != affected.Name ||
		affectedPage.Accounts[0].NextEvent == nil || affectedPage.Accounts[0].NextEvent.Event != "retry_payment" {
		t.Fatalf("saved comparison accounts = %d %s", res.Code, res.Body.String())
	}
	if res := e.Do(t, http.MethodGet, foreign+"/validation/accounts?"+accountQuery.Encode(), nil, nil); res.Code != http.StatusNotFound {
		t.Fatalf("cross-environment validation accounts = %d %s", res.Code, res.Body.String())
	}
	accountQuery.Set("follow_up_days", "1")
	comparisonPath := validationPath + "/retention?" + accountQuery.Encode()
	res = e.Do(t, http.MethodGet, comparisonPath, nil, nil)
	var comparison insights.ReleaseRecoveryValidationRetention
	if err := json.Unmarshal(res.Body.Bytes(), &comparison); err != nil || res.Code != http.StatusOK ||
		comparison.Before.Eligible != 1 || comparison.Before.Returned != 1 || comparison.After.Eligible != 1 || comparison.After.Returned != 0 ||
		comparison.Overlap != 0 || comparison.GapPP == nil || *comparison.GapPP != -100 || !comparison.FullPreFixBaseline || comparison.BeforeCrossesFix ||
		!comparison.Before.Until.Equal(mature.RecordedAt.Add(-25*time.Hour)) {
		t.Fatalf("fix retention comparison = %d %s", res.Code, res.Body.String())
	}
	if res := e.Do(t, http.MethodGet, foreign+"/validation/retention?"+accountQuery.Encode(), nil, nil); res.Code != http.StatusNotFound {
		t.Fatalf("cross-environment fix retention = %d %s", res.Code, res.Body.String())
	}
	snapshotPath := validationPath + "/retention/snapshot?" + accountQuery.Encode()
	if res := e.Do(t, http.MethodGet, snapshotPath, nil, nil); res.Code != http.StatusNotFound {
		t.Fatalf("comparison without a snapshot = %d %s", res.Code, res.Body.String())
	}
	captureBody := map[string]any{"as_of": comparison.AsOf, "save_hash": comparison.SaveHash}
	res = e.Do(t, http.MethodPut, snapshotPath, captureBody, nil)
	var retentionSnapshot insights.ReleaseRecoveryRetentionSnapshot
	if err := json.Unmarshal(res.Body.Bytes(), &retentionSnapshot); err != nil || res.Code != http.StatusOK || retentionSnapshot.CapturedAt.IsZero() ||
		retentionSnapshot.GapPP == nil || *retentionSnapshot.GapPP != -100 || !retentionSnapshot.FullPreFixBaseline {
		t.Fatalf("save fix retention comparison = %d %s", res.Code, res.Body.String())
	}
	if res := e.Do(t, http.MethodPut, foreign+"/validation/retention/snapshot?"+accountQuery.Encode(), captureBody, nil); res.Code != http.StatusNotFound {
		t.Fatalf("cross-environment retention snapshot write = %d %s", res.Code, res.Body.String())
	}
	res = e.Do(t, http.MethodPut, validationPath+"/retention/schedule?"+accountQuery.Encode(), nil, nil)
	var scheduled state.ReleaseRetentionCapture
	if err := json.Unmarshal(res.Body.Bytes(), &scheduled); err != nil || res.Code != http.StatusOK ||
		scheduled.Status != state.ReleaseRetentionReady || !scheduled.ReadyAt.Equal(retentionSnapshot.CapturedAt) {
		t.Fatalf("schedule an already saved comparison = %d %s", res.Code, res.Body.String())
	}
	legacySnapshot := retentionSnapshot
	legacySnapshot.FollowUpDays, legacySnapshot.FullPreFixBaseline, legacySnapshot.BeforeCrossesFix = 3, false, true
	legacySnapshot.Before.From, legacySnapshot.Before.Until = validation.Before.From, validation.Before.Until
	legacyRaw, err := json.Marshal(legacySnapshot)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := store.SaveReleaseRecoveryRetentionSnapshot(ctx, env.ID, review.ID, recovery.ID, mature.ID, 0, 3, legacyRaw); err != nil {
		t.Fatal(err)
	}
	accountQuery.Set("follow_up_days", "3")
	res = e.Do(t, http.MethodGet, validationPath+"/retention/snapshot?"+accountQuery.Encode(), nil, nil)
	var reopenedLegacy insights.ReleaseRecoveryRetentionSnapshot
	if err := json.Unmarshal(res.Body.Bytes(), &reopenedLegacy); err != nil || res.Code != http.StatusOK || reopenedLegacy.FullPreFixBaseline ||
		!reopenedLegacy.BeforeCrossesFix || !reopenedLegacy.Before.From.Equal(legacySnapshot.Before.From) || !reopenedLegacy.Before.Until.Equal(legacySnapshot.Before.Until) {
		t.Fatalf("reopen original baseline = %d %s", res.Code, res.Body.String())
	}
	res = e.Do(t, http.MethodGet, validationPath+"/retention?"+accountQuery.Encode(), nil, nil)
	var liveWithLegacy insights.ReleaseRecoveryValidationRetention
	if err := json.Unmarshal(res.Body.Bytes(), &liveWithLegacy); err != nil || res.Code != http.StatusOK || !liveWithLegacy.FullPreFixBaseline ||
		!liveWithLegacy.SavedBaselineDiffers || liveWithLegacy.CapturedAt == nil || !liveWithLegacy.CapturedAt.Equal(legacySnapshot.CapturedAt) ||
		liveWithLegacy.SaveHash != "" {
		t.Fatalf("live comparison with original baseline saved = %d %s", res.Code, res.Body.String())
	}
	accountQuery.Set("follow_up_days", "7")
	schedulePath := validationPath + "/retention/schedule?" + accountQuery.Encode()
	invalidTarget := map[string]any{"target": state.ReleaseRetentionTarget{ImprovementBPS: 500, MinAccounts: 0}}
	if res := e.Do(t, http.MethodPut, schedulePath, invalidTarget, nil); res.Code != http.StatusBadRequest {
		t.Fatalf("schedule invalid retention target = %d %s", res.Code, res.Body.String())
	}
	retentionTarget := state.ReleaseRetentionTarget{ImprovementBPS: 500, MinAccounts: 50}
	for _, requestedTarget := range []state.ReleaseRetentionTarget{retentionTarget, {ImprovementBPS: 600, MinAccounts: 70}} {
		res = e.Do(t, http.MethodPut, schedulePath, map[string]any{"target": requestedTarget}, nil)
		if err := json.Unmarshal(res.Body.Bytes(), &scheduled); err != nil || res.Code != http.StatusOK || scheduled.Status != state.ReleaseRetentionScheduled ||
			scheduled.ActivationID != mature.ID || scheduled.Segment != 0 || scheduled.Days != 7 ||
			!scheduled.ReadyAt.Equal(mature.RecordedAt.Add(150*time.Minute+7*24*time.Hour)) || scheduled.Target == nil || *scheduled.Target != retentionTarget {
			t.Fatalf("schedule an incomplete comparison = %d %s", res.Code, res.Body.String())
		}
	}
	if res := e.Do(t, http.MethodPut, foreign+"/validation/retention/schedule?"+accountQuery.Encode(), nil, nil); res.Code != http.StatusNotFound {
		t.Fatalf("cross-environment retention schedule = %d %s", res.Code, res.Body.String())
	}
	res = e.Do(t, http.MethodGet, path, nil, nil)
	if err := json.Unmarshal(res.Body.Bytes(), &detail); err != nil || res.Code != http.StatusOK ||
		len(detail.RetentionCaptures) != 1 || detail.RetentionCaptures[0].Target == nil || *detail.RetentionCaptures[0].Target != retentionTarget ||
		detail.RetentionCaptures[0].Status != scheduled.Status || !detail.RetentionCaptures[0].ReadyAt.Equal(scheduled.ReadyAt) {
		t.Fatalf("reopen queued retention capture = %d %s", res.Code, res.Body.String())
	}
	accountQuery.Set("follow_up_days", "1")
	boardsPath := "/v1/projects/shop/environments/production/insights/dashboards"
	res = e.Do(t, http.MethodPost, boardsPath, map[string]string{"name": "Fix retention"}, nil)
	var board api.AnalyticsDashboard
	if err := json.Unmarshal(res.Body.Bytes(), &board); err != nil || res.Code != http.StatusCreated {
		t.Fatalf("create retention dashboard = %d %s", res.Code, res.Body.String())
	}
	segment := 0
	fixCard := api.AnalyticsDashboardFixRetention{
		Review: review.ID, Recovery: recovery.ID, Activation: mature.ID, Segment: &segment, FollowUpDays: 7,
	}
	cards := []api.AnalyticsDashboardCard{{FixRetention: &fixCard}}
	boardPath := boardsPath + "/" + board.ID
	if res := e.Do(t, http.MethodPut, boardPath, api.AnalyticsDashboardUpdateRequest{Revision: board.Revision, Cards: &cards}, nil); res.Code != http.StatusUnprocessableEntity {
		t.Fatalf("pin comparison without capture = %d %s", res.Code, res.Body.String())
	}
	fixCard.FollowUpDays = 1
	res = e.Do(t, http.MethodPut, boardPath, api.AnalyticsDashboardUpdateRequest{Revision: board.Revision, Cards: &cards}, nil)
	if err := json.Unmarshal(res.Body.Bytes(), &board); err != nil || res.Code != http.StatusOK ||
		len(board.Cards) != 1 || board.Cards[0].FixRetention == nil || board.Cards[0].FixRetention.Activation != mature.ID || len(board.ReportKeys) != 0 {
		t.Fatalf("pin fix retention comparison = %d %s", res.Code, res.Body.String())
	}
	res = e.Do(t, http.MethodPut, boardPath, api.AnalyticsDashboardUpdateRequest{Revision: board.Revision, ReportKeys: []string{}}, nil)
	if err := json.Unmarshal(res.Body.Bytes(), &board); err != nil || res.Code != http.StatusOK || len(board.Cards) != 1 {
		t.Fatalf("report-only update discarded comparison = %d %s", res.Code, res.Body.String())
	}
	res = e.Do(t, http.MethodPut, path+"/fix", map[string]string{"activation_id": fix.ID}, nil)
	if res.Code != http.StatusOK {
		t.Fatalf("reselect prior fix = %d %s", res.Code, res.Body.String())
	}
	if res := e.Do(t, http.MethodGet, validationAccounts, nil, nil); res.Code != http.StatusOK {
		t.Fatalf("history validation accounts = %d %s", res.Code, res.Body.String())
	}
	cohortPath := validationPath + "/accounts/cohort"
	body := map[string]any{"activation_id": mature.ID, "segment_index": 0, "name": "Desktop follow-up"}
	res = e.Do(t, http.MethodPost, cohortPath, body, nil)
	var saved api.InsightSavedAccountCohort
	if err := json.Unmarshal(res.Body.Bytes(), &saved); err != nil || res.Code != http.StatusCreated ||
		saved.Name != "Desktop follow-up" || saved.Accounts != 1 || saved.Source.Funnel.From == nil || !saved.Source.Funnel.From.Equal(validation.After.From) {
		t.Fatalf("saved follow-up cohort = %d %s", res.Code, res.Body.String())
	}
	provenance := saved.Source.FixValidation
	if provenance == nil || provenance.ReviewID != review.ID || provenance.RecoveryID != recovery.ID || provenance.ActivationID != mature.ID ||
		provenance.ReleaseID != mature.ReleaseID || provenance.Segment.Value == nil || *provenance.Segment.Value != "desktop" ||
		!provenance.ObservationUntil.Equal(validation.ObservationUntil) {
		t.Fatalf("follow-up cohort source = %+v", provenance)
	}
	entries, err := store.AnalyticsEntriesFromSavedCohort(ctx, state.AnalyticsMatch{
		EnvironmentID: env.ID, Name: "checkout", From: validation.After.From, Until: validation.After.Until,
	}, saved.ID, 10)
	if err != nil || len(entries) != 1 || entries[0].Unit.CustomerID != affected.ID {
		t.Fatalf("saved cohort entrants = %+v, %v", entries, err)
	}
	res = e.Do(t, http.MethodGet, "/v1/projects/shop/environments/production/insights/saved-cohorts", nil, nil)
	var snapshots api.InsightSavedAccountCohortList
	if err := json.Unmarshal(res.Body.Bytes(), &snapshots); err != nil || res.Code != http.StatusOK || len(snapshots.Cohorts) != 2 ||
		snapshots.Cohorts[0].ID != saved.ID || snapshots.Cohorts[0].Source.FixValidation == nil {
		t.Fatalf("follow-up snapshot missing from cohorts = %d %s", res.Code, res.Body.String())
	}
	track(state.FlagConversionEvent{CustomerID: affected.ID, Name: "paid", At: mature.RecordedAt.Add(160 * time.Minute)})
	res = e.Do(t, http.MethodGet, snapshotPath, nil, nil)
	if err := json.Unmarshal(res.Body.Bytes(), &retentionSnapshot); err != nil || res.Code != http.StatusOK ||
		retentionSnapshot.GapPP == nil || *retentionSnapshot.GapPP != -100 {
		t.Fatalf("saved retention replayed changed events = %d %s", res.Code, res.Body.String())
	}
	res = e.Do(t, http.MethodGet, boardsPath, nil, nil)
	var boards api.AnalyticsDashboardList
	if err := json.Unmarshal(res.Body.Bytes(), &boards); err != nil || res.Code != http.StatusOK || len(boards.Dashboards) != 1 || len(boards.Dashboards[0].Cards) != 1 {
		t.Fatalf("reopen dashboard with fix retention = %d %s", res.Code, res.Body.String())
	}
	emptyCards := []api.AnalyticsDashboardCard{}
	res = e.Do(t, http.MethodPut, boardPath, api.AnalyticsDashboardUpdateRequest{Revision: board.Revision, Cards: &emptyCards}, nil)
	board.Cards = nil
	if err := json.Unmarshal(res.Body.Bytes(), &board); err != nil || res.Code != http.StatusOK || len(board.Cards) != 0 {
		t.Fatalf("unpin fix retention comparison = %d %s", res.Code, res.Body.String())
	}
	res = e.Do(t, http.MethodGet, validationAccounts, nil, nil)
	apidserver.AssertProblem(t, res, http.StatusConflict, "release_recovery_validation_accounts_changed")
	body["name"] = "Stale follow-up"
	res = e.Do(t, http.MethodPost, cohortPath, body, nil)
	apidserver.AssertProblem(t, res, http.StatusConflict, "release_recovery_validation_accounts_changed")
	cohorts, err := store.ListSavedAccountCohorts(ctx, env.ID)
	if err != nil || len(cohorts) != 2 {
		t.Fatalf("stale capture created a cohort: %+v, %v", cohorts, err)
	}
}
