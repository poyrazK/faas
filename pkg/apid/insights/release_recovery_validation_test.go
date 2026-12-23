package insights_test

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"reflect"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/apid/insights"
	"github.com/onebox-faas/faas/pkg/savedinsightnotify"
	"github.com/onebox-faas/faas/pkg/state"
)

func TestReleaseRecoveryValidationUsesSavedSegmentAndCompletedWindows(t *testing.T) {
	f := newFixture(t)
	fix := api.ProjectReleaseActivation{ID: uuid.NewString(), ReleaseID: uuid.NewString(), RecordedAt: f.now.Add(-96 * time.Hour)}
	device := "desktop"
	funnel := api.InsightFunnelRequest{Window: "2h", Steps: []api.InsightStepRequest{
		{Event: "started"}, {Event: "checkout"}, {Event: "paid", Where: map[string]string{"plan": "pro"}},
	}}
	segment := api.InsightFunnelPeriodSegment{Filter: api.InsightFunnelSegmentFilter{Property: "device", Kind: "value", Value: &device}}
	review := api.AnalyticsReleaseReview{
		AnalyticsReleaseReviewSummary: api.AnalyticsReleaseReviewSummary{ID: uuid.NewString(), Kind: api.AnalyticsReviewFunnelReleaseComparison},
		Query:                         &funnel, ReleaseComparison: &api.FunnelReleaseComparisonEvidence{InsightFunnelReleaseComparison: api.InsightFunnelReleaseComparison{
			Comparison: api.InsightFunnelPeriodComparison{Segments: &api.InsightFunnelPeriodSegments{Property: "device", Rows: []api.InsightFunnelPeriodSegment{segment}}},
		}},
	}
	path, index := "retry", 0
	source := insights.ReleaseRecoverySource{
		InsightDropOffCohortSource: api.InsightDropOffCohortSource{Funnel: funnel, Step: 2, Event: &path},
		ReleaseRecovery:            &insights.ReleaseRecoveryLink{ReviewID: review.ID, SegmentIndex: &index},
	}
	metadata, err := json.Marshal(source)
	if err != nil {
		t.Fatal(err)
	}
	tracked := f.customer(t, "tracked")
	cohort, err := f.store.CreateSavedAccountCohort(f.ctx, f.scope.AccountID, state.SavedAccountCohort{
		EnvironmentID: f.scope.EnvironmentID, Name: "Checkout recovery", Source: metadata, CapturedAt: fix.RecordedAt.Add(-time.Hour),
	}, []string{tracked}, 10)
	if err != nil {
		t.Fatal(err)
	}
	cohort, err = f.store.SetReleaseRecoveryFix(f.ctx, f.scope.EnvironmentID, review.ID, cohort.ID, fix, nil)
	if err != nil {
		t.Fatal(err)
	}
	target := api.ReleaseRecoveryValidationTarget{DropOffReductionBPS: 5000, MinAccounts: 2}
	criteria := &state.ReleaseRecoveryFixSettings{WindowDays: 3, Target: &state.ReleaseRecoveryTargetChange{Target: &target}}
	cohort, err = f.store.SetReleaseRecoveryFix(f.ctx, f.scope.EnvironmentID, review.ID, cohort.ID, fix, criteria)
	if err != nil {
		t.Fatal(err)
	}
	recovery, _, found, err := insights.ReadReleaseRecovery(cohort, review.ID)
	if err != nil || !found || recovery.ValidationWindowDays != 3 || recovery.ValidationTarget == nil || *recovery.ValidationTarget != target || recovery.ValidationAssessment != nil {
		t.Fatalf("recovery = %+v, %v", recovery, err)
	}
	members, err := f.store.ListReleaseRecoveryMembers(f.ctx, f.scope.EnvironmentID, review.ID, cohort.ID)
	if _, ok := members[tracked]; err != nil || !ok || len(members) != 1 {
		t.Fatalf("members = %+v, %v", members, err)
	}
	readyAt := fix.RecordedAt.Add(74 * time.Hour)
	setup, err := recovery.PreviewValidation(fix, 10, f.now)
	if err != nil || setup.WindowDays != 3 || setup.Locked || len(setup.Options) != 3 ||
		!setup.Options[0].Available || !setup.Options[1].Available || !setup.Options[1].ReadyAt.Equal(readyAt) || setup.Options[2].Available {
		t.Fatalf("retained validation choices = %+v, %v", setup, err)
	}
	_, err = insights.CompareReleaseRecoveryFix(f.ctx, f.store, f.scope.EnvironmentID, review, recovery, members, 30, readyAt.Add(-time.Microsecond))
	var pending *insights.FunnelReleaseNotReady
	if !errors.As(err, &pending) || !pending.ReadyAt.Equal(readyAt) {
		t.Fatalf("readiness = %v, want %v", err, readyAt)
	}
	if _, err := insights.CompareReleaseRecoveryFix(f.ctx, f.store, f.scope.EnvironmentID, review, recovery, members, 5, readyAt); !errors.Is(err, insights.ErrInvalid) {
		t.Fatalf("shortened comparison should be rejected: %v", err)
	}
	seed := func(customer string, at time.Time, device, next, plan string) {
		t.Helper()
		entry := f.ev(customer, "started", f.now.Sub(at), nil)
		entry.Properties = map[string]string{"device": device}
		if next == "" {
			f.track(t, entry)
			return
		}
		outcome := f.ev(customer, next, f.now.Sub(at.Add(20*time.Minute)), nil)
		outcome.Properties = map[string]string{"plan": plan}
		f.track(t, entry, f.ev(customer, "checkout", f.now.Sub(at.Add(10*time.Minute)), nil), outcome)
	}
	before, after := fix.RecordedAt.Add(-4*time.Hour), fix.RecordedAt.Add(30*time.Minute)
	seed(f.customer(t, "prior-hit"), before, device, "retry", "pro")
	seed(f.customer(t, "prior-complete"), before, device, "paid", "pro")
	seed(f.customer(t, "prior-entry"), before, device, "", "")
	seed(f.customer(t, "prior-mobile"), before, "mobile", "paid", "pro")
	seed(f.customer(t, "prior-empty-device"), before, "", "retry", "pro")
	missingDevice := f.customer(t, "prior-missing-device")
	f.track(t, f.ev(missingDevice, "started", f.now.Sub(before), nil), f.ev(missingDevice, "checkout", f.now.Sub(before.Add(time.Minute)), nil))
	seed(f.customer(t, "gap"), fix.RecordedAt.Add(-time.Hour), device, "retry", "pro")
	seed(f.customer(t, "after-complete"), after, device, "paid", "pro")
	seed(f.customer(t, "after-wrong-property"), after, device, "paid", "basic")
	var mobileCustomers []string
	for i := range 27 {
		customer := f.customer(t, fmt.Sprintf("mobile-after-%02d", i))
		mobileCustomers = append(mobileCustomers, customer)
		seed(customer, after, "mobile", "retry", "pro")
	}
	seed(tracked, after, device, "retry", "pro")
	seed(f.customer(t, "second-day-complete"), fix.RecordedAt.Add(48*time.Hour), device, "paid", "pro")
	seed(f.customer(t, "past-entry-window"), fix.RecordedAt.Add(72*time.Hour), device, "retry", "pro")
	result, err := insights.CompareReleaseRecoveryFix(f.ctx, f.store, f.scope.EnvironmentID, review, recovery, members, 30, readyAt)
	wantBefore := insights.ReleaseRecoveryValidationPeriod{
		From: fix.RecordedAt.Add(-74 * time.Hour), Until: fix.RecordedAt.Add(-2 * time.Hour), Entrants: 3, ReachedStep: 2, Completed: 1, HitPath: 1,
	}
	wantAfter := insights.ReleaseRecoveryValidationPeriod{
		From: fix.RecordedAt, Until: fix.RecordedAt.Add(72 * time.Hour), Entrants: 3, ReachedStep: 3, Completed: 2, HitPath: 0,
	}
	if err != nil || result.ReleaseID != fix.ReleaseID || result.Before != wantBefore || result.After != wantAfter || !result.ObservationUntil.Equal(readyAt) || result.Segments != nil {
		t.Fatalf("fix validation = %+v, %v", result, err)
	}
	snapshot, err := json.Marshal(result)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := f.store.SaveReleaseRecoveryValidation(f.ctx, f.scope.EnvironmentID, review.ID, cohort.ID, fix.ID, 1, snapshot); !errors.Is(err, state.ErrNotFound) {
		t.Fatalf("saved one-day comparison after the window changed: %v", err)
	}
	if _, err := f.store.SaveReleaseRecoveryValidation(f.ctx, f.scope.EnvironmentID, review.ID, cohort.ID, fix.ID, 3, snapshot); err != nil {
		t.Fatal(err)
	}
	if stored, err := f.store.SaveReleaseRecoveryValidation(f.ctx, f.scope.EnvironmentID, review.ID, cohort.ID, fix.ID, 3, json.RawMessage(`{}`)); err != nil || !bytes.Equal(stored, snapshot) {
		t.Fatalf("saved validation was replaced: %s, %v", stored, err)
	}
	if _, err := f.store.SetReleaseRecoveryFix(f.ctx, f.scope.EnvironmentID, review.ID, cohort.ID, fix, &state.ReleaseRecoveryFixSettings{Target: &state.ReleaseRecoveryTargetChange{}}); !errors.Is(err, state.ErrReleaseRecoveryValidationTargetLocked) {
		t.Fatalf("removed target after comparison: %v", err)
	}
	if _, err := f.store.SetReleaseRecoveryFix(f.ctx, f.scope.EnvironmentID, review.ID, cohort.ID, fix, criteria); err != nil {
		t.Fatalf("retry with identical settings: %v", err)
	}
	if _, err := f.store.SetReleaseRecoveryFix(f.ctx, f.scope.EnvironmentID, review.ID, cohort.ID, fix, &state.ReleaseRecoveryFixSettings{WindowDays: 7}); !errors.Is(err, state.ErrReleaseRecoveryValidationWindowLocked) {
		t.Fatalf("changed window after comparison: %v", err)
	}
	other := api.ProjectReleaseActivation{ID: uuid.NewString(), ReleaseID: uuid.NewString(), RecordedAt: fix.RecordedAt.Add(time.Hour)}
	otherTarget := api.ReleaseRecoveryValidationTarget{DropOffReductionBPS: 5500, MinAccounts: 3}
	if _, err := f.store.SetReleaseRecoveryFix(f.ctx, f.scope.EnvironmentID, review.ID, cohort.ID, other, &state.ReleaseRecoveryFixSettings{Target: &state.ReleaseRecoveryTargetChange{Target: &otherTarget}}); err != nil {
		t.Fatal(err)
	}
	if _, err := f.store.SaveReleaseRecoveryValidation(f.ctx, f.scope.EnvironmentID, review.ID, cohort.ID, fix.ID, 3, snapshot); !errors.Is(err, state.ErrNotFound) {
		t.Fatalf("saved validation using the stale fix: %v", err)
	}
	cohort, err = f.store.SetReleaseRecoveryFix(f.ctx, f.scope.EnvironmentID, review.ID, cohort.ID, fix, nil)
	if err != nil {
		t.Fatal(err)
	}
	recovery, _, found, err = insights.ReadReleaseRecovery(cohort, review.ID)
	if err != nil || !found || recovery.ValidationWindowDays != 3 || recovery.Validation == nil || recovery.Validation.After != wantAfter {
		t.Fatalf("reopened fix validation = %+v, %v", recovery.Validation, err)
	}
	if recovery.ValidationTarget == nil || *recovery.ValidationTarget != target || recovery.ValidationAssessment == nil || recovery.ValidationAssessment.Status != insights.ReleaseRecoveryTargetMet {
		t.Fatalf("reopened fix target = %+v, assessment = %+v", recovery.ValidationTarget, recovery.ValidationAssessment)
	}

	source.ReleaseRecovery.SegmentIndex = nil
	metadata, err = json.Marshal(source)
	if err != nil {
		t.Fatal(err)
	}
	all, err := f.store.CreateSavedAccountCohort(f.ctx, f.scope.AccountID, state.SavedAccountCohort{
		EnvironmentID: f.scope.EnvironmentID, Name: "Recovery across devices", Source: metadata, CapturedAt: fix.RecordedAt.Add(-time.Hour),
	}, []string{tracked}, 10)
	if err != nil {
		t.Fatal(err)
	}
	all, err = f.store.SetReleaseRecoveryFix(f.ctx, f.scope.EnvironmentID, review.ID, all.ID, fix, criteria)
	if err != nil {
		t.Fatal(err)
	}
	recovery, _, found, err = insights.ReadReleaseRecovery(all, review.ID)
	if err != nil || !found {
		t.Fatalf("all-device recovery = %+v, %v", recovery, err)
	}
	result, err = insights.CompareReleaseRecoveryFix(f.ctx, f.store, f.scope.EnvironmentID, review, recovery, members, 30, readyAt)
	if err != nil || result.Segments == nil || result.Segments.Property != "device" || len(result.Segments.Rows) != 4 {
		t.Fatalf("device breakdown = %+v, %v", result.Segments, err)
	}
	rows := result.Segments.Rows
	mobile, desktop := rows[0], rows[1]
	if mobile.Filter.Value == nil || *mobile.Filter.Value != "mobile" || mobile.DropOffChangePP == nil || *mobile.DropOffChangePP != 100 ||
		mobile.Before != (insights.ReleaseRecoveryValidationSegmentCounts{ReachedStep: 1}) ||
		mobile.After != (insights.ReleaseRecoveryValidationSegmentCounts{ReachedStep: len(mobileCustomers), HitPath: len(mobileCustomers)}) {
		t.Fatalf("mobile outcome = %+v", mobile)
	}
	if desktop.Filter.Value == nil || *desktop.Filter.Value != "desktop" || desktop.DropOffChangePP == nil || *desktop.DropOffChangePP != -50 ||
		desktop.Before != (insights.ReleaseRecoveryValidationSegmentCounts{ReachedStep: 2, HitPath: 1}) ||
		desktop.After != (insights.ReleaseRecoveryValidationSegmentCounts{ReachedStep: 3}) {
		t.Fatalf("desktop outcome = %+v", desktop)
	}
	missing, empty := rows[2], rows[3]
	if missing.Filter.Kind != "missing" || missing.Before.ReachedStep != 1 || missing.DropOffChangePP != nil ||
		empty.Filter.Value == nil || *empty.Filter.Value != "" || empty.Before.HitPath != 1 || empty.DropOffChangePP != nil {
		t.Fatalf("distinct missing and empty buckets = %+v, %+v", missing, empty)
	}
	var beforeTotals, afterTotals insights.ReleaseRecoveryValidationSegmentCounts
	for _, row := range rows {
		beforeTotals.ReachedStep += row.Before.ReachedStep
		beforeTotals.HitPath += row.Before.HitPath
		afterTotals.ReachedStep += row.After.ReachedStep
		afterTotals.HitPath += row.After.HitPath
	}
	if beforeTotals.ReachedStep != result.Before.ReachedStep || beforeTotals.HitPath != result.Before.HitPath ||
		afterTotals.ReachedStep != result.After.ReachedStep || afterTotals.HitPath != result.After.HitPath {
		t.Fatalf("segment totals do not match comparison: %+v, %+v", beforeTotals, afterTotals)
	}
	snapshot, err = json.Marshal(result)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := f.store.SaveReleaseRecoveryValidation(f.ctx, f.scope.EnvironmentID, review.ID, all.ID, fix.ID, 3, snapshot); err != nil {
		t.Fatal(err)
	}
	all, err = f.store.SetReleaseRecoveryFix(f.ctx, f.scope.EnvironmentID, review.ID, all.ID, other, nil)
	if err != nil {
		t.Fatal(err)
	}
	recovery, _, found, err = insights.ReadReleaseRecovery(all, review.ID)
	history := recovery.PreviousValidations()
	if err != nil || !found || len(history) != 1 || !reflect.DeepEqual(history[0].Validation.Segments, result.Segments) {
		t.Fatalf("saved segment history = %+v, %v", history, err)
	}
	req := insights.ReleaseRecoveryValidationAccountsRequest{ActivationID: fix.ID, SegmentIndex: 0}
	page, err := insights.ReleaseRecoveryValidationAccounts(f.ctx, f.store, f.scope.EnvironmentID, review, recovery, req, 30, readyAt)
	if err != nil || page.Total != 27 || len(page.Accounts) != 25 || page.NextCursor == "" || !page.AsOf.Equal(readyAt) {
		t.Fatalf("first historical account page = %+v, %v", page, err)
	}
	req.After = page.NextCursor
	next, err := insights.ReleaseRecoveryValidationAccounts(f.ctx, f.store, f.scope.EnvironmentID, review, recovery, req, 30, readyAt)
	if err != nil || next.Total != page.Total || len(next.Accounts) != 2 || next.NextCursor != "" {
		t.Fatalf("second historical account page = %+v, %v", next, err)
	}
	slices.Sort(mobileCustomers)
	for i, account := range append(page.Accounts, next.Accounts...) {
		if account.CustomerID != mobileCustomers[i] || account.NextEvent == nil || account.NextEvent.Event != "retry" ||
			len(account.Events) != 2 || !account.Events[0].At.Equal(after) || !account.WindowEndsAt.Equal(after.Add(2*time.Hour)) {
			t.Fatalf("historical account %d = %+v", i, account)
		}
	}
	if _, ids, err := insights.CaptureReleaseRecoveryValidationCohort(f.ctx, f.store, f.scope.EnvironmentID, review, recovery, fix.ID, 0, 25, 30, readyAt); !errors.Is(err, insights.ErrInvalid) || len(ids) != 0 {
		t.Fatalf("oversized saved segment: %v, %v", ids, err)
	}
	capture, ids, err := insights.CaptureReleaseRecoveryValidationCohort(f.ctx, f.store, f.scope.EnvironmentID, review, recovery, fix.ID, 0, 30, 30, readyAt)
	slices.Sort(ids)
	if err != nil || !slices.Equal(ids, mobileCustomers) || capture.Funnel.From == nil || capture.Funnel.Until == nil ||
		!capture.Funnel.From.Equal(result.After.From) || !capture.Funnel.Until.Equal(result.After.Until) {
		t.Fatalf("full historical segment capture = %+v, %v, %v", capture, ids, err)
	}
	provenance := capture.FixValidation
	if provenance == nil || provenance.ReviewID != review.ID || provenance.RecoveryID != all.ID || provenance.ActivationID != fix.ID ||
		provenance.ReleaseID != fix.ReleaseID || provenance.Segment.Value == nil || *provenance.Segment.Value != "mobile" ||
		!provenance.ObservationUntil.Equal(readyAt) {
		t.Fatalf("historical capture source = %+v", provenance)
	}
	if _, err := insights.ReleaseRecoveryValidationAccounts(f.ctx, f.store, f.scope.EnvironmentID, review, recovery, req, 30, readyAt.AddDate(0, 0, 31)); !errors.Is(err, insights.ErrArchived) {
		t.Fatalf("expired historical account page: %v", err)
	}
	late := f.ev(mobileCustomers[0], "paid", f.now.Sub(after.Add(40*time.Minute)), nil)
	late.Properties = map[string]string{"plan": "pro"}
	f.track(t, late)
	if page, err := insights.ReleaseRecoveryValidationAccounts(f.ctx, f.store, f.scope.EnvironmentID, review, recovery, req, 30, readyAt); !errors.Is(err, insights.ErrReleaseRecoveryValidationAccountsChanged) || len(page.Accounts) != 0 {
		t.Fatalf("unreconciled historical account page = %+v, %v", page, err)
	}
	if _, ids, err := insights.CaptureReleaseRecoveryValidationCohort(f.ctx, f.store, f.scope.EnvironmentID, review, recovery, fix.ID, 0, 30, 30, readyAt); !errors.Is(err, insights.ErrReleaseRecoveryValidationAccountsChanged) || len(ids) != 0 {
		t.Fatalf("unreconciled historical export: %v, %v", ids, err)
	}
}

func TestReleaseRecoveryValidationRetentionUsesFullyPreFixBaseline(t *testing.T) {
	f := newFixture(t)
	project, err := f.store.CreateProject(f.ctx, state.Project{AccountID: f.scope.AccountID, Slug: "retention-capture"})
	if err != nil {
		t.Fatal(err)
	}
	env, err := f.store.ProjectEnvironmentBySlug(f.ctx, f.scope.AccountID, project.ID, "production")
	if err != nil {
		t.Fatal(err)
	}
	f.scope.ProjectID, f.scope.EnvironmentID = project.ID, env.ID
	fix := api.ProjectReleaseActivation{ID: uuid.NewString(), ReleaseID: uuid.NewString(), RecordedAt: f.now.Add(-96 * time.Hour)}
	funnel := api.InsightFunnelRequest{Window: "1h", Steps: []api.InsightStepRequest{
		{Event: "checkout"}, {Event: "paid", Where: map[string]string{"plan": "pro"}},
	}}
	review := api.AnalyticsReleaseReview{
		AnalyticsReleaseReviewSummary: api.AnalyticsReleaseReviewSummary{ID: uuid.NewString(), Kind: api.AnalyticsReviewFunnelReleaseComparison},
		ReleaseComparison: &api.FunnelReleaseComparisonEvidence{InsightFunnelReleaseComparison: api.InsightFunnelReleaseComparison{
			Comparison: api.InsightFunnelPeriodComparison{Segments: &api.InsightFunnelPeriodSegments{Property: "device"}},
		}},
	}
	if err := f.store.SaveFunnelReleaseReview(f.ctx, env.ID, review); err != nil {
		t.Fatal(err)
	}
	path := "retry"
	metadata, err := json.Marshal(insights.ReleaseRecoverySource{
		InsightDropOffCohortSource: api.InsightDropOffCohortSource{Funnel: funnel, Step: 1, Event: &path},
		ReleaseRecovery:            &insights.ReleaseRecoveryLink{ReviewID: review.ID},
	})
	if err != nil {
		t.Fatal(err)
	}
	tracked := f.customer(t, "original")
	cohort, err := f.store.CreateSavedAccountCohort(f.ctx, f.scope.AccountID, state.SavedAccountCohort{
		EnvironmentID: f.scope.EnvironmentID, Name: "Recovery", Source: metadata, CapturedAt: fix.RecordedAt,
	}, []string{tracked}, 10)
	if err != nil {
		t.Fatal(err)
	}
	cohort, err = f.store.SetReleaseRecoveryFix(f.ctx, f.scope.EnvironmentID, review.ID, cohort.ID, fix, nil)
	if err != nil {
		t.Fatal(err)
	}
	track := func(customer, name string, offset time.Duration, props map[string]string) {
		event := f.ev(customer, name, f.now.Sub(fix.RecordedAt.Add(offset)), nil)
		event.Properties = props
		f.track(t, event)
	}
	entry := func(customer string, offset time.Duration) {
		track(customer, "checkout", offset, map[string]string{"device": "mobile"})
		track(customer, "retry", offset+15*time.Minute, nil)
	}
	overlap, beforeOnly, afterOnly := f.customer(t, "overlap"), f.customer(t, "before"), f.customer(t, "after")
	entry(overlap, -29*time.Hour)
	entry(overlap, -77*time.Hour)
	entry(f.customer(t, "three-day-baseline-only"), -77*time.Hour)
	// The last possible entrant still finishes follow-up before activation.
	track(beforeOnly, "checkout", -25*time.Hour-time.Microsecond, map[string]string{"device": "mobile"})
	track(beforeOnly, "retry", -24*time.Hour-time.Microsecond, nil)
	entry(f.customer(t, "outside-baseline"), -25*time.Hour)
	entry(overlap, -5*time.Hour)
	entry(beforeOnly, -5*time.Hour)
	entry(overlap, 23*time.Hour)
	entry(afterOnly, 23*time.Hour)
	entry(tracked, 23*time.Hour)
	pro := map[string]string{"plan": "pro"}
	track(overlap, "paid", -20*time.Hour, pro)
	track(overlap, "paid", -75*time.Hour, pro)
	track(beforeOnly, "paid", -20*time.Hour, map[string]string{"plan": "basic"})
	track(beforeOnly, "paid", 0, pro)
	track(overlap, "paid", -2*time.Hour, pro)
	track(beforeOnly, "paid", time.Hour, map[string]string{"plan": "basic"})
	track(beforeOnly, "paid", 20*time.Hour, pro)
	track(overlap, "paid", 26*time.Hour, pro)
	track(afterOnly, "paid", 47*time.Hour+15*time.Minute, pro)
	recovery, _, _, err := insights.ReadReleaseRecovery(cohort, review.ID)
	if err != nil {
		t.Fatal(err)
	}
	ready := fix.RecordedAt.Add(25 * time.Hour)
	validation, err := insights.CompareReleaseRecoveryFix(f.ctx, f.store, f.scope.EnvironmentID, review, recovery, map[string]struct{}{tracked: {}}, 30, ready)
	if err != nil || validation.Segments == nil || len(validation.Segments.Rows) != 1 {
		t.Fatalf("validation = %+v, %v", validation, err)
	}
	snapshot, err := json.Marshal(validation)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := f.store.SaveReleaseRecoveryValidation(f.ctx, f.scope.EnvironmentID, review.ID, cohort.ID, fix.ID, 1, snapshot); err != nil {
		t.Fatal(err)
	}
	cohort, err = f.store.SetReleaseRecoveryFix(f.ctx, f.scope.EnvironmentID, review.ID, cohort.ID, fix, nil)
	if err != nil {
		t.Fatal(err)
	}
	recovery, _, _, err = insights.ReadReleaseRecovery(cohort, review.ID)
	if err != nil {
		t.Fatal(err)
	}
	request := insights.ReleaseRecoveryValidationRetentionRequest{ActivationID: fix.ID, FollowUpDays: 1}
	compare := func(at time.Time, retentionDays int) (insights.ReleaseRecoveryValidationRetention, error) {
		return insights.CompareReleaseRecoveryValidationRetention(f.ctx, f.store, f.scope.EnvironmentID, review, recovery, request, retentionDays, at)
	}
	pending, err := compare(ready, 30)
	if err != nil || pending.Before.Eligible != 2 || pending.Before.Returned != 1 || pending.After.Affected != 2 ||
		pending.After.Eligible != 0 || pending.After.Rate != nil || pending.GapPP != nil || pending.Overlap != 1 || pending.SaveHash != "" ||
		!pending.FullPreFixBaseline || pending.BeforeCrossesFix || !pending.Before.From.Equal(fix.RecordedAt.Add(-49*time.Hour)) ||
		!pending.Before.Until.Equal(fix.RecordedAt.Add(-25*time.Hour)) || !pending.After.From.Equal(validation.After.From) {
		t.Fatalf("partial follow-up = %+v, %v", pending, err)
	}
	lastAnchor := fix.RecordedAt.Add(23*time.Hour + 15*time.Minute)
	if !pending.ReadyAt.Equal(lastAnchor.Add(24 * time.Hour)) {
		t.Fatalf("expected capture at %v, got %v", lastAnchor.Add(24*time.Hour), pending.ReadyAt)
	}
	targets := map[int]*state.ReleaseRetentionTarget{
		1: {ImprovementBPS: 500, MinAccounts: 2},
		3: {ImprovementBPS: 5_000, MinAccounts: 2},
	}
	for _, days := range []int{1, 3, 7} {
		job := state.ReleaseRetentionCapture{ActivationID: fix.ID, Days: days, ReadyAt: lastAnchor.AddDate(0, 0, days), Target: targets[days]}
		first, err := f.store.ScheduleReleaseRetentionCapture(f.ctx, env.ID, review.ID, cohort.ID, job)
		if err != nil || first.Status != state.ReleaseRetentionScheduled {
			t.Fatalf("schedule %d-day capture = %+v, %v", days, first, err)
		}
		job.ReadyAt = job.ReadyAt.Add(time.Hour)
		job.Target = &state.ReleaseRetentionTarget{ImprovementBPS: 1, MinAccounts: 1}
		retry, err := f.store.ScheduleReleaseRetentionCapture(f.ctx, env.ID, review.ID, cohort.ID, job)
		if err != nil || !reflect.DeepEqual(first, retry) {
			t.Fatalf("retry changed the scheduled date or target: %+v, %v", retry, err)
		}
	}
	complete, err := compare(f.now, 30)
	if err != nil || complete.ReleaseID != fix.ReleaseID || complete.After.Eligible != 2 || complete.After.Returned != 2 ||
		complete.GapPP == nil || *complete.GapPP != 50 || complete.BeforeCrossesFix || complete.Return.Where["plan"] != "pro" ||
		len(complete.OverlapAccounts) != 1 || complete.OverlapAccounts[0].CustomerID != overlap || complete.SaveHash == "" {
		t.Fatalf("complete follow-up = %+v, %v", complete, err)
	}
	if _, err := compare(f.now, 4); !errors.Is(err, insights.ErrReleaseRecoveryRetentionBaselineArchived) || !errors.Is(err, insights.ErrArchived) {
		t.Fatalf("expired baseline should block the comparison: %v", err)
	}
	request.After = overlap
	next, err := compare(f.now, 30)
	if err != nil || next.Overlap != 1 || len(next.OverlapAccounts) != 0 {
		t.Fatalf("overlap cursor = %+v, %v", next, err)
	}
	if next.SaveHash != complete.SaveHash {
		t.Fatal("pagination changed the aggregate fingerprint")
	}
	request.After, request.AsOf = "", complete.AsOf
	save := func(hash string, retentionDays int, now time.Time) (insights.ReleaseRecoveryRetentionSnapshot, error) {
		return insights.SaveReleaseRecoveryValidationRetention(f.ctx, f.store, f.scope.EnvironmentID, review, recovery, request, hash, retentionDays, now)
	}
	track(beforeOnly, "paid", -21*time.Hour, pro)
	if _, err := save(complete.SaveHash, 30, f.now); !errors.Is(err, insights.ErrReleaseRecoveryRetentionChanged) {
		t.Fatalf("changed aggregate should require a refresh: %v", err)
	}
	refreshed, err := compare(f.now, 30)
	if err != nil || refreshed.Before.Returned != 2 || refreshed.SaveHash == complete.SaveHash {
		t.Fatalf("refreshed comparison = %+v, %v", refreshed, err)
	}
	captured, err := save(refreshed.SaveHash, 30, f.now.Add(time.Minute))
	if err != nil || !captured.CapturedAt.Equal(f.now.Add(time.Minute)) || !reflect.DeepEqual(captured.ReleaseRecoveryRetentionEvidence, refreshed.ReleaseRecoveryRetentionEvidence) {
		t.Fatalf("saved aggregate = %+v, %v", captured, err)
	}
	if !reflect.DeepEqual(captured.Target, targets[1]) || captured.Assessment == nil || captured.Assessment.Status != "target_missed" ||
		captured.Assessment.ObservedImprovementPP == nil || *captured.Assessment.ObservedImprovementPP != 0 {
		t.Fatalf("manual save omitted the scheduled target or its verdict: %+v", captured)
	}
	raw, err := json.Marshal(captured)
	if err != nil || bytes.Contains(raw, []byte(overlap)) {
		t.Fatalf("snapshot should store aggregate overlap only: %v", err)
	}
	// A stale concurrent writer receives the original capture, even with a
	// different save time. Reading a historical fix uses the same record.
	again, err := save(refreshed.SaveHash, 30, f.now.Add(2*time.Minute))
	if err != nil || !reflect.DeepEqual(again, captured) {
		t.Fatalf("retry replaced the first capture: %+v, %v", again, err)
	}
	other := api.ProjectReleaseActivation{ID: uuid.NewString(), ReleaseID: uuid.NewString(), RecordedAt: f.now}
	cohort, err = f.store.SetReleaseRecoveryFix(f.ctx, f.scope.EnvironmentID, review.ID, cohort.ID, other, nil)
	if err != nil {
		t.Fatal(err)
	}
	recovery, _, _, err = insights.ReadReleaseRecovery(cohort, review.ID)
	if err != nil {
		t.Fatal(err)
	}
	history := recovery.PreviousValidations()
	if len(history) != 1 || !reflect.DeepEqual(history[0].Validation.RetentionSnapshots[0][1], captured) {
		t.Fatalf("historical validation lacks its capture: %+v", history)
	}
	again, err = save(refreshed.SaveHash, 4, f.now.AddDate(0, 0, 10))
	if err != nil || !reflect.DeepEqual(again, captured) {
		t.Fatalf("captured result needs expired events: %+v, %v", again, err)
	}
	checkScheduledRetentionCaptures(t, f, review.ID, cohort.ID, fix.ID, lastAnchor.AddDate(0, 0, 3), captured)
	request.AsOf = time.Time{}
	entry(f.customer(t, "late-arriving"), 23*time.Hour)
	if _, err := compare(f.now, 30); !errors.Is(err, insights.ErrReleaseRecoveryValidationAccountsChanged) {
		t.Fatalf("changed saved post-fix segment should block the comparison: %v", err)
	}
}

func checkScheduledRetentionCaptures(t *testing.T, f fixture, reviewID, cohortID, activationID string, readyAt time.Time, manual insights.ReleaseRecoveryRetentionSnapshot) {
	t.Helper()
	clock := readyAt.Add(-time.Microsecond)
	runner := savedinsightnotify.Runner{Store: f.store, Now: func() time.Time { return clock }}
	run := func() []state.ReleaseRetentionCapture {
		t.Helper()
		if err := runner.RunReleaseRecoveryCloseoutsOnce(f.ctx); err != nil {
			t.Fatal(err)
		}
		jobs, err := f.store.ListReleaseRetentionCaptures(f.ctx, f.scope.EnvironmentID, reviewID, cohortID)
		if err != nil || len(jobs) != 3 {
			t.Fatalf("scheduled captures = %+v, %v", jobs, err)
		}
		return jobs
	}
	if jobs := run(); jobs[0].Status != state.ReleaseRetentionReady || jobs[1].Status != state.ReleaseRetentionScheduled {
		t.Fatalf("manual snapshot or capture before its deadline: %+v", jobs)
	}
	clock = readyAt
	if jobs := run(); jobs[1].Status != state.ReleaseRetentionReady {
		t.Fatalf("capture at deadline: %+v", jobs[1])
	}
	clock = manual.After.From.AddDate(0, 0, api.PlanPro.AnalyticsRetentionDays()-1)
	if jobs := run(); jobs[2].Status != state.ReleaseRetentionUnavailable || !strings.Contains(jobs[2].Reason, "fully pre-fix baseline") {
		t.Fatalf("expired evidence: %+v", jobs[2])
	}
	cohorts, err := f.store.ListSavedAccountCohorts(f.ctx, f.scope.EnvironmentID)
	if err != nil || len(cohorts) != 1 {
		t.Fatalf("reopen cohort: %+v, %v", cohorts, err)
	}
	recovery, _, found, err := insights.ReadReleaseRecovery(cohorts[0], reviewID)
	if err != nil || !found {
		t.Fatalf("read recovery: %t, %v", found, err)
	}
	request := insights.ReleaseRecoveryValidationRetentionRequest{ActivationID: activationID, FollowUpDays: 1}
	if snapshot, ok := recovery.RetentionSnapshot(request); !ok || !reflect.DeepEqual(snapshot, manual) {
		t.Fatalf("worker displaced the manual snapshot: %+v", snapshot)
	}
	request.FollowUpDays = 3
	if snapshot, ok := recovery.RetentionSnapshot(request); !ok || !snapshot.CapturedAt.Equal(readyAt) || snapshot.After.Eligible != 2 || snapshot.After.Returned != 2 ||
		!snapshot.FullPreFixBaseline || snapshot.Before.Eligible != 2 || snapshot.Before.Returned != 1 ||
		!snapshot.Before.From.Equal(snapshot.After.From.Add(-97*time.Hour)) || !snapshot.Before.Until.Equal(snapshot.After.From.Add(-73*time.Hour)) ||
		snapshot.Target == nil || snapshot.Target.ImprovementBPS != 5_000 || snapshot.Target.MinAccounts != 2 ||
		snapshot.Assessment == nil || snapshot.Assessment.Status != "target_met" || snapshot.Assessment.ObservedImprovementPP == nil || *snapshot.Assessment.ObservedImprovementPP != 50 {
		t.Fatalf("historical automatic snapshot: %+v", snapshot)
	}
}

func TestReleaseRetentionTargetInsufficientData(t *testing.T) {
	target := state.ReleaseRetentionTarget{ImprovementBPS: 500, MinAccounts: 50}
	small := target.Assess(5, 40, 12, 50)
	if small.Status != "insufficient_data" || small.ObservedImprovementPP == nil || *small.ObservedImprovementPP != 11.5 {
		t.Fatalf("small baseline assessment = %+v", small)
	}
	empty := target.Assess(0, 0, 12, 50)
	if empty.Status != "insufficient_data" || empty.ObservedImprovementPP != nil {
		t.Fatalf("empty baseline assessment = %+v", empty)
	}
}

func TestReleaseRecoveryValidationHistoryPreservesSettings(t *testing.T) {
	now := time.Now().UTC().Truncate(time.Second)
	path := "retry"
	active := api.ProjectReleaseActivation{ID: uuid.NewString(), ReleaseID: uuid.NewString(), RecordedAt: now}
	legacyID, missedID, missedRelease, pendingID := uuid.NewString(), uuid.NewString(), uuid.NewString(), uuid.NewString()
	missedTarget := api.ReleaseRecoveryValidationTarget{DropOffReductionBPS: 500, MinAccounts: 50}
	metadata, err := json.Marshal(insights.ReleaseRecoverySource{
		InsightDropOffCohortSource: api.InsightDropOffCohortSource{
			Event: &path, Step: 1,
			Funnel: api.InsightFunnelRequest{Steps: []api.InsightStepRequest{{Event: "started"}, {Event: "paid"}}},
		},
		ReleaseRecovery: &insights.ReleaseRecoveryLink{
			ReviewID: "review", Fix: &active,
			Validations: map[string]insights.ReleaseRecoveryValidation{
				active.ID: {ReleaseID: active.ReleaseID, SavedAt: now},
				legacyID:  {SavedAt: now.Add(-48 * time.Hour)},
				missedID: {
					ReleaseID: missedRelease, SavedAt: now.Add(-24 * time.Hour),
					Before: insights.ReleaseRecoveryValidationPeriod{ReachedStep: 80, HitPath: 20},
					After:  insights.ReleaseRecoveryValidationPeriod{ReachedStep: 80, HitPath: 18},
				},
			},
			ValidationTargets: map[string]api.ReleaseRecoveryValidationTarget{missedID: missedTarget, pendingID: missedTarget},
			ValidationWindows: map[string]int{missedID: 3, pendingID: 7},
		},
	})
	if err != nil {
		t.Fatal(err)
	}
	recovery, _, found, err := insights.ReadReleaseRecovery(state.SavedAccountCohort{Source: metadata}, "review")
	if err != nil || !found || recovery.Validation == nil || recovery.Validation.ReleaseID != active.ReleaseID {
		t.Fatalf("current fix = %+v, %v", recovery.Fix, err)
	}
	history := recovery.PreviousValidations()
	if len(history) != 2 || history[0].ActivationID != missedID || history[1].ActivationID != legacyID {
		t.Fatalf("saved history = %+v", history)
	}
	missed, legacy := history[0], history[1]
	if missed.WindowDays != 3 || missed.Validation.ReleaseID != missedRelease || missed.Target == nil || *missed.Target != missedTarget ||
		missed.Assessment == nil || missed.Assessment.Status != insights.ReleaseRecoveryTargetMissed || missed.Validation.After.ReachedStep != 80 {
		t.Fatalf("missed fix = %+v", missed)
	}
	if legacy.WindowDays != 1 || legacy.Validation.ReleaseID != "" || legacy.Target != nil || legacy.Assessment != nil {
		t.Fatalf("legacy fix = %+v", legacy)
	}
}

func TestReleaseRecoveryValidationTargetAssessment(t *testing.T) {
	target := api.ReleaseRecoveryValidationTarget{DropOffReductionBPS: 500, MinAccounts: 20}
	for _, tc := range []struct {
		name               string
		beforeHits, before int
		afterHits, after   int
		status             string
		reduction          float64
	}{
		{"exact target", 6, 20, 5, 20, insights.ReleaseRecoveryTargetMet, 5},
		{"below target", 6, 20, 11, 40, insights.ReleaseRecoveryTargetMissed, 2.5},
		{"drop-off increased", 5, 20, 6, 20, insights.ReleaseRecoveryTargetMissed, -5},
		{"before sample too small", 5, 10, 5, 20, insights.ReleaseRecoveryInsufficientData, 25},
		{"after sample too small", 10, 20, 1, 10, insights.ReleaseRecoveryInsufficientData, 40},
		{"rate undefined", 6, 20, 0, 0, insights.ReleaseRecoveryInsufficientData, 0},
	} {
		t.Run(tc.name, func(t *testing.T) {
			result := insights.AssessReleaseRecoveryValidation(insights.ReleaseRecoveryValidation{
				Before: insights.ReleaseRecoveryValidationPeriod{Entrants: 100, ReachedStep: tc.before, HitPath: tc.beforeHits},
				After:  insights.ReleaseRecoveryValidationPeriod{Entrants: 100, ReachedStep: tc.after, HitPath: tc.afterHits},
			}, target)
			if result.Status != tc.status {
				t.Fatalf("status = %s, want %s", result.Status, tc.status)
			}
			if tc.after == 0 {
				if result.ObservedReductionPP != nil {
					t.Fatalf("reduction = %g with no measured accounts", *result.ObservedReductionPP)
				}
			} else if result.ObservedReductionPP == nil || *result.ObservedReductionPP != tc.reduction {
				t.Fatalf("assessment = %+v, want reduction %g", result, tc.reduction)
			}
		})
	}
}
