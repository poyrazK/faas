package insights_test

import (
	"encoding/json"
	"slices"
	"testing"
	"time"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/apid/insights"
	"github.com/onebox-faas/faas/pkg/state"
)

func TestRetentionFollowUpComparisonsUseMatchingFinalizedWindows(t *testing.T) {
	currentAt := time.Date(2026, 12, 16, 10, 0, 0, 0, time.UTC)
	mobile, desktop := "mobile", "desktop"
	type change func(*api.InsightRetentionFollowUpCohortSource, *api.RetentionFollowUpProgress)
	row := func(id, alert string, from time.Time, edit change, namedValues ...string) state.SavedRetentionAlertFollowUp {
		t.Helper()
		source := api.InsightRetentionFollowUpCohortSource{
			AlertID: alert, AlertAt: from, FollowUpDays: 14, SegmentProperty: "device",
			SegmentKind: "value", SegmentValue: &mobile,
			ReturnStep: api.InsightStepRequest{Event: "paid", Where: map[string]string{"result": "settled"}},
		}
		until := from.AddDate(0, 0, source.FollowUpDays)
		finalized, returned := until.Add(time.Minute), 0
		result := api.RetentionFollowUpProgress{From: from, Until: until, ObservedUntil: until,
			FinalizedAt: &finalized, Status: "complete", Accounts: 80, Returned: &returned}
		if edit != nil {
			edit(&source, &result)
		}
		segments := api.RetentionAlertSegments{Property: "device"}
		for _, name := range namedValues {
			segments.Rows = append(segments.Rows, api.RetentionAlertSegment{Kind: "value", Value: &name})
		}
		snapshot, err := json.Marshal(api.RetentionAlertSnapshot{Segments: &segments})
		if err != nil {
			t.Fatal(err)
		}
		raw, err := json.Marshal(api.InsightSavedAccountCohortSource{RetentionFollowUp: &source})
		if err != nil {
			t.Fatal(err)
		}
		return state.SavedRetentionAlertFollowUp{
			AlertID: alert, Source: raw, AlertSnapshot: snapshot,
			RetentionAlertFollowUp: api.RetentionAlertFollowUp{CohortID: id, Name: id, Until: result.Until, Result: &result},
		}
	}
	older := currentAt.AddDate(0, 0, -35)
	recent := currentAt.AddDate(0, 0, -15)
	next := currentAt.Add(time.Hour)
	current := row("current", "current alert", currentAt, nil)
	candidates := []state.SavedRetentionAlertFollowUp{
		row("oldest", "older alert", older, nil),
		row("recent", "earlier alert", recent, func(s *api.InsightRetentionFollowUpCohortSource, _ *api.RetentionFollowUpProgress) {
			// The alert can reorder its segment rows between runs.
			s.SegmentIndex = 1
		}),
		row("same time", "other alert", currentAt, nil),
		current,
		row("next", "later alert", next, nil),
		row("newest", "newest alert", currentAt.AddDate(0, 0, 15), nil),
	}
	for _, tc := range []struct {
		name string
		edit change
	}{
		{"different segment", func(s *api.InsightRetentionFollowUpCohortSource, _ *api.RetentionFollowUpProgress) {
			s.SegmentValue = &desktop
		}},
		{"different return event", func(s *api.InsightRetentionFollowUpCohortSource, _ *api.RetentionFollowUpProgress) {
			s.ReturnStep.Event = "shipped"
		}},
		{"different return filters", func(s *api.InsightRetentionFollowUpCohortSource, _ *api.RetentionFollowUpProgress) {
			s.ReturnStep.Where["result"] = "pending"
		}},
		{"different duration", func(s *api.InsightRetentionFollowUpCohortSource, r *api.RetentionFollowUpProgress) {
			s.FollowUpDays = 7
			r.Until = r.From.AddDate(0, 0, 7)
			r.ObservedUntil = r.Until
		}},
		{"unfinalized", func(_ *api.InsightRetentionFollowUpCohortSource, r *api.RetentionFollowUpProgress) {
			r.FinalizedAt = nil
		}},
		{"unavailable", func(_ *api.InsightRetentionFollowUpCohortSource, r *api.RetentionFollowUpProgress) {
			r.Status, r.Returned = "unavailable", nil
		}},
	} {
		candidates = append(candidates, row(tc.name, "earlier alert", recent, tc.edit))
		candidates = append(candidates, row(tc.name+" later", "later alert", next, tc.edit))
	}
	got := insights.RetentionAlertFollowUps(candidates, "current alert")
	if len(got) != 1 || got[0].CohortID != "current" {
		t.Fatalf("current follow-ups = %+v", got)
	}
	baselines := got[0].EarlierFollowUps
	if len(baselines) != 2 || baselines[0].CohortID != "recent" || baselines[1].CohortID != "oldest" ||
		baselines[0].Result.Returned == nil || *baselines[0].Result.Returned != 0 {
		t.Fatalf("compatible baselines = %+v", baselines)
	}
	later := got[0].LaterFollowUps
	if len(later) != 2 || later[0].CohortID != "next" || later[1].CohortID != "newest" {
		t.Fatalf("later trend points = %+v", later)
	}

	pooled := func(s *api.InsightRetentionFollowUpCohortSource, _ *api.RetentionFollowUpProgress) {
		s.SegmentKind, s.SegmentValue = "other", nil
	}
	pooledRows := []state.SavedRetentionAlertFollowUp{
		row("different pooled values", "oldest alert", older, pooled, "mobile", "tablet"),
		row("same pooled values", "earlier alert", recent, pooled, "mobile", "desktop"),
		row("current pool", "current alert", currentAt, pooled, "desktop", "mobile"),
	}
	got = insights.RetentionAlertFollowUps(pooledRows, "current alert")
	ids := []string{}
	for _, baseline := range got[0].EarlierFollowUps {
		ids = append(ids, baseline.CohortID)
	}
	if !slices.Equal(ids, []string{"same pooled values"}) {
		t.Fatalf("pooled baselines = %v", ids)
	}
}

func TestRetentionFollowUpShowsOnlyObservedReturnsAndOmitsExpiredCounts(t *testing.T) {
	f := newFixture(t)
	customer := f.customer(t, "follow-up")
	alertAt := f.now.AddDate(0, 0, -3)
	cohort, err := f.store.CreateSavedAccountCohort(f.ctx, f.scope.AccountID, state.SavedAccountCohort{
		EnvironmentID: f.scope.EnvironmentID, Name: "Checkout follow-up", CapturedAt: f.now, Source: []byte(`{}`),
	}, []string{customer}, 10)
	if err != nil {
		t.Fatal(err)
	}
	f.track(t, state.FlagConversionEvent{CustomerID: customer, Name: "paid", At: alertAt.AddDate(0, 0, 2)})
	source := api.InsightRetentionFollowUpCohortSource{AlertAt: alertAt, FollowUpDays: 7, ReturnStep: api.InsightStepRequest{Event: "paid"}}
	asOf := alertAt.AddDate(0, 0, 1)
	progress, err := insights.MeasureRetentionFollowUp(f.ctx, f.store, f.scope.AccountID, cohort, source, 90, asOf)
	if err != nil || progress.Status != "observing" || progress.Returned == nil || *progress.Returned != 0 ||
		!progress.ObservedUntil.Equal(asOf) || !progress.Until.Equal(alertAt.AddDate(0, 0, 7)) {
		t.Fatalf("before return: %+v, %v", progress, err)
	}
	progress, err = insights.MeasureRetentionFollowUp(f.ctx, f.store, f.scope.AccountID, cohort, source, 90, f.now)
	if err != nil || progress.Status != "observing" || progress.Returned == nil || *progress.Returned != 1 {
		t.Fatalf("after return: %+v, %v", progress, err)
	}
	progress, err = insights.MeasureRetentionFollowUp(f.ctx, f.store, f.scope.AccountID, cohort, source, 30, f.now.Add(31*24*time.Hour))
	if err != nil || progress.Status != "unavailable" || progress.Returned != nil || progress.Available != nil || progress.Accounts != 1 {
		t.Fatalf("expired history: %+v, %v", progress, err)
	}
}
