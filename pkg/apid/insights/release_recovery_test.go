package insights_test

import (
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/apid/insights"
	"github.com/onebox-faas/faas/pkg/state"
)

func TestReleaseRecoveryKeepsCapturedAccountsAndFixWindow(t *testing.T) {
	f := newFixture(t)
	hour := time.Hour
	day := 24 * hour
	sourceAt := f.now.Add(-12 * day)
	fix := api.ProjectReleaseActivation{ID: uuid.NewString(), ReleaseID: uuid.NewString(), RecordedAt: sourceAt.Add(3 * day)}
	activation := api.ProjectReleaseActivation{ID: uuid.NewString(), ReleaseID: uuid.NewString(), RecordedAt: sourceAt}
	recovered, waiting, excluded := f.customer(t, "fixed"), f.customer(t, "waiting"), f.customer(t, "outside")
	event := func(customer, name string, at time.Time, properties map[string]string) state.FlagConversionEvent {
		e := f.ev(customer, name, f.now.Sub(at), nil)
		e.Properties = properties
		return e
	}
	subscription := map[string]string{"product": "subscription"}
	f.track(t,
		event(recovered, "checkout", sourceAt.Add(hour), nil), event(recovered, "retry", sourceAt.Add(2*hour), nil),
		event(waiting, "checkout", sourceAt.Add(hour), nil), event(waiting, "retry", sourceAt.Add(2*hour), nil),
		event(excluded, "checkout", sourceAt.Add(hour), nil), event(excluded, "browse", sourceAt.Add(2*hour), nil),
	)
	query := api.InsightFunnelRequest{Window: "3h", Steps: []api.InsightStepRequest{
		{Event: "checkout"}, {Event: "paid", Where: subscription},
	}}
	captured := sourceAt.Add(2 * day)
	evidence, err := insights.CompareSavedFunnelRelease(f.ctx, f.store, f.scope.EnvironmentID, activation,
		api.InsightFunnelPeriodRequest{Funnel: query, RangeDays: 1}, 30, captured)
	if err != nil {
		t.Fatal(err)
	}
	review := api.AnalyticsReleaseReview{
		AnalyticsReleaseReviewSummary: api.AnalyticsReleaseReviewSummary{
			ID: uuid.NewString(), Kind: api.AnalyticsReviewFunnelReleaseComparison, ReportName: "Checkout",
		},
		Query: &query, ReleaseComparison: &api.FunnelReleaseComparisonEvidence{
			InsightFunnelReleaseComparison: evidence, EvaluatedAt: captured,
		},
	}
	path := "retry"
	req := insights.ReleaseFunnelDropOffRequest{Step: 1}
	source, members, err := insights.CaptureReleaseRecoveryAccounts(f.ctx, f.store, f.scope.EnvironmentID, review, req, &path, 10, 30, captured)
	if err != nil || len(members) != 2 || !slices.Contains(members, recovered) || !slices.Contains(members, waiting) {
		t.Fatalf("capture = %+v, %v", members, err)
	}
	if _, _, err := insights.CaptureReleaseRecoveryAccounts(f.ctx, f.store, f.scope.EnvironmentID, review, req, &path, 1, 30, captured); !errors.Is(err, insights.ErrInvalid) {
		t.Fatalf("capture over the plan size limit = %v", err)
	}
	metadata, err := json.Marshal(source)
	if err != nil {
		t.Fatal(err)
	}
	cohort, err := f.store.CreateSavedAccountCohort(f.ctx, f.scope.AccountID, state.SavedAccountCohort{
		EnvironmentID: f.scope.EnvironmentID, Name: "Retried checkout", Source: metadata, CapturedAt: captured,
	}, members, 10)
	if err != nil {
		t.Fatal(err)
	}
	beforeFix, missedStep, found, err := insights.ReadReleaseRecovery(cohort, review.ID)
	if err != nil || !found || beforeFix.Fix != nil || missedStep.Event != "paid" {
		t.Fatalf("captured recovery = %+v, %+v, %v", beforeFix, missedStep, err)
	}
	if _, err := f.store.SetReleaseRecoveryFix(f.ctx, f.scope.EnvironmentID, uuid.NewString(), cohort.ID, fix, nil); !errors.Is(err, state.ErrNotFound) {
		t.Fatalf("wrong source review = %v", err)
	}
	cohort, err = f.store.SetReleaseRecoveryFix(f.ctx, f.scope.EnvironmentID, review.ID, cohort.ID, fix, nil)
	if err != nil {
		t.Fatal(err)
	}
	recovery, step, found, err := insights.ReadReleaseRecovery(cohort, review.ID)
	if err != nil || !found || recovery.Fix == nil || recovery.Fix.ID != fix.ID || recovery.Accounts != 2 {
		t.Fatalf("configured recovery = %+v, %v", recovery, err)
	}
	f.track(t,
		// Late source events would change a fresh path query.
		event(excluded, "retry", sourceAt.Add(90*time.Minute), nil),
		event(waiting, "paid", sourceAt.Add(150*time.Minute), subscription),
		event(excluded, "paid", fix.RecordedAt.Add(hour), subscription),
		event(waiting, "paid", fix.RecordedAt.Add(-time.Microsecond), subscription),
		event(waiting, "paid", fix.RecordedAt.Add(hour), map[string]string{"product": "one-time"}),
		event(recovered, "paid", fix.RecordedAt.Add(day), subscription),
		event(recovered, "paid", fix.RecordedAt, subscription),
		event(waiting, "paid", fix.RecordedAt.Add(7*day), subscription),
	)
	for _, sample := range []struct {
		now    time.Time
		status string
	}{
		{fix.RecordedAt.Add(2 * day), "tracking"},
		{fix.RecordedAt.Add(7 * day), "complete"},
	} {
		progress, err := insights.EvaluateReleaseRecovery(f.ctx, f.store, f.scope.EnvironmentID, recovery, step, 30, sample.now)
		want := insights.ReleaseRecoveryCounts{Recovered: 1, Remaining: 1}
		if err != nil || progress.Status != sample.status || progress.Counts == nil || *progress.Counts != want ||
			!progress.Until.Equal(fix.RecordedAt.Add(7*day)) || !progress.ObservedUntil.Equal(sample.now) {
			t.Fatalf("%s progress = %+v, %v", sample.status, progress, err)
		}
	}
	progress, err := insights.EvaluateReleaseRecovery(f.ctx, f.store, f.scope.EnvironmentID, recovery, step, 30, fix.RecordedAt.Add(31*day))
	if err != nil || progress.Status != "expired" || progress.Counts != nil {
		t.Fatalf("expired window = %+v, %v", progress, err)
	}
	reqAccounts := insights.ReleaseRecoveryAccountsRequest{
		ActivationID: fix.ID, ObservedUntil: fix.RecordedAt.Add(7 * day), Outcome: "recovered",
	}
	page, err := insights.ReleaseRecoveryAccounts(f.ctx, f.store, f.scope.EnvironmentID, recovery, step, reqAccounts, 30, f.now)
	if err != nil || page.Total != 1 || !page.From.Equal(fix.RecordedAt) || !page.Until.Equal(reqAccounts.ObservedUntil) || len(page.Accounts) != 1 ||
		page.Accounts[0].CustomerID != recovered || page.Accounts[0].Name != "fixed" || page.Accounts[0].RecoveredAt == nil ||
		!page.Accounts[0].RecoveredAt.Equal(fix.RecordedAt) {
		t.Fatalf("recovered accounts = %+v, %v", page, err)
	}
	reqAccounts.Outcome = "remaining"
	page, err = insights.ReleaseRecoveryAccounts(f.ctx, f.store, f.scope.EnvironmentID, recovery, step, reqAccounts, 30, f.now)
	if err != nil || page.Total != 1 || len(page.Accounts) != 1 || page.Accounts[0].CustomerID != waiting || page.Accounts[0].RecoveredAt != nil {
		t.Fatalf("remaining accounts = %+v, %v", page, err)
	}
	if _, err := insights.ReleaseRecoveryAccounts(f.ctx, f.store, f.scope.EnvironmentID, recovery, step, reqAccounts, 1, f.now); !errors.Is(err, insights.ErrArchived) {
		t.Fatalf("expired account window = %v", err)
	}
	reqAccounts.ActivationID = uuid.NewString()
	if _, err := insights.ReleaseRecoveryAccounts(f.ctx, f.store, f.scope.EnvironmentID, recovery, step, reqAccounts, 30, f.now); !errors.Is(err, insights.ErrReleaseRecoveryFixChanged) {
		t.Fatalf("stale fix selection = %v", err)
	}
}

func TestReleaseRecoveryAccountCursorPreservesCutoffAndTotal(t *testing.T) {
	f := newFixture(t)
	review, fix := uuid.NewString(), api.ProjectReleaseActivation{ID: uuid.NewString(), RecordedAt: f.now.Add(-72 * time.Hour)}
	source, err := json.Marshal(insights.ReleaseRecoverySource{ReleaseRecovery: &insights.ReleaseRecoveryLink{ReviewID: review, Fix: &fix}})
	if err != nil {
		t.Fatal(err)
	}
	members := make([]string, 27)
	for i := range members {
		members[i] = f.customer(t, fmt.Sprintf("account-%02d", i))
	}
	slices.Sort(members)
	cohort, err := f.store.CreateSavedAccountCohort(f.ctx, f.scope.AccountID, state.SavedAccountCohort{
		EnvironmentID: f.scope.EnvironmentID, Name: "Checkout", Source: source, CapturedAt: fix.RecordedAt,
	}, members, 10)
	if err != nil {
		t.Fatal(err)
	}
	recovery := insights.ReleaseRecovery{ID: cohort.ID, ReviewID: review, Fix: &fix}
	step := api.InsightStepRequest{Event: "paid"}
	req := insights.ReleaseRecoveryAccountsRequest{Outcome: "remaining", ActivationID: fix.ID, ObservedUntil: f.now.Add(-time.Hour)}
	first, err := insights.ReleaseRecoveryAccounts(f.ctx, f.store, f.scope.EnvironmentID, recovery, step, req, 30, f.now)
	if err != nil || len(first.Accounts) != 25 || first.Total != 27 || first.NextCursor != members[24] {
		t.Fatalf("first page = %+v, %v", first, err)
	}
	f.track(t, f.ev(members[25], "paid", 30*time.Minute, nil))
	req.After = first.NextCursor
	second, err := insights.ReleaseRecoveryAccounts(f.ctx, f.store, f.scope.EnvironmentID, recovery, step, req, 30, f.now)
	if err != nil || len(second.Accounts) != 2 || second.Total != 27 || second.NextCursor != "" ||
		second.Accounts[0].CustomerID != members[25] || second.Accounts[1].CustomerID != members[26] || !second.Until.Equal(first.Until) {
		t.Fatalf("second page = %+v, %v", second, err)
	}
	req.Outcome, req.After, req.ObservedUntil = "recovered", "", f.now
	latest, err := insights.ReleaseRecoveryAccounts(f.ctx, f.store, f.scope.EnvironmentID, recovery, step, req, 30, f.now)
	if err != nil || latest.Total != 1 || len(latest.Accounts) != 1 || latest.Accounts[0].CustomerID != members[25] {
		t.Fatalf("new observation = %+v, %v", latest, err)
	}
}
