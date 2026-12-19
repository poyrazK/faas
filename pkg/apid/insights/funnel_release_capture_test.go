package insights_test

import (
	"context"
	"errors"
	"math"
	"reflect"
	"strings"
	"testing"
	"time"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/apid/insights"
	"github.com/onebox-faas/faas/pkg/state"
)

func TestFunnelReleaseCapturePreservesEvidenceAndScope(t *testing.T) {
	key := []byte("test signing key")
	scope := insights.FunnelReleaseCaptureScope{
		EnvironmentID: "environment", ReportID: "report", ActivationID: "activation",
	}
	evidence := api.FunnelReleaseComparisonEvidence{
		EvaluatedAt: time.Date(2026, 12, 17, 8, 0, 0, 123456000, time.UTC),
		InsightFunnelReleaseComparison: api.InsightFunnelReleaseComparison{
			Activation: api.ProjectReleaseActivation{ID: "activation", ReleaseID: "release"},
			Comparison: api.InsightFunnelPeriodComparison{
				Segments: &api.InsightFunnelPeriodSegments{
					Property: "device",
					Impact:   &api.InsightFunnelSegmentImpact{EntrantMix: math.Copysign(0, -1)},
				},
			},
		},
	}
	capture := insights.FunnelReleaseCapture{
		FunnelReleaseComparisonEvidence: evidence,
		Report: &insights.FunnelReleaseCaptureReport{
			Name: "Checkout", Query: api.InsightFunnelRequest{Steps: []api.InsightStepRequest{{Event: "checkout_started"}}},
		},
	}
	token, err := insights.SignFunnelReleaseCapture(key, scope, capture)
	if err != nil {
		t.Fatal(err)
	}
	got, ok := insights.VerifyFunnelReleaseCapture(key, scope, token)
	if !ok || !reflect.DeepEqual(got, capture) || !math.Signbit(got.Comparison.Segments.Impact.EntrantMix) {
		t.Fatalf("captured evidence changed: %+v", got)
	}
	for _, other := range []insights.FunnelReleaseCaptureScope{
		{EnvironmentID: "other", ReportID: scope.ReportID, AlertID: scope.AlertID, ActivationID: scope.ActivationID},
		{EnvironmentID: scope.EnvironmentID, ReportID: "other", AlertID: scope.AlertID, ActivationID: scope.ActivationID},
		{EnvironmentID: scope.EnvironmentID, ReportID: scope.ReportID, AlertID: "other", ActivationID: scope.ActivationID},
		{EnvironmentID: scope.EnvironmentID, ReportID: scope.ReportID, AlertID: scope.AlertID, ActivationID: "other"},
	} {
		if _, ok := insights.VerifyFunnelReleaseCapture(key, other, token); ok {
			t.Fatalf("capture verified in another scope: %+v", other)
		}
	}
	_, tag, _ := strings.Cut(token, ".")
	if _, ok := insights.VerifyFunnelReleaseCapture(key, scope, "e30."+tag); ok {
		t.Fatal("capture verified with a replaced payload")
	}
	if _, ok := insights.VerifyFunnelReleaseCapture([]byte("different key"), scope, token); ok {
		t.Fatal("capture verified with another key")
	}
}

func TestSavedFunnelReleaseComparisonReviewIsEnvironmentScoped(t *testing.T) {
	ctx := context.Background()
	store := state.NewMemStore()
	now := time.Now().UTC().Truncate(time.Microsecond)
	legacy := api.AnalyticsReleaseReview{AnalyticsReleaseReviewSummary: api.AnalyticsReleaseReviewSummary{
		ID: "flag-review", ReportName: "Flag funnel", Flag: "example", ConfigVersion: 1, CreatedAt: now.Add(-time.Minute),
	}}
	comparison := api.AnalyticsReleaseReview{
		AnalyticsReleaseReviewSummary: api.AnalyticsReleaseReviewSummary{
			ID: "comparison", ReportName: "Activation funnel", Kind: api.AnalyticsReviewFunnelReleaseComparison, ReleaseID: "release", CreatedAt: now,
		},
		ReleaseComparison: &api.FunnelReleaseComparisonEvidence{EvaluatedAt: now.Add(-time.Hour)},
	}
	for _, review := range []api.AnalyticsReleaseReview{legacy, comparison} {
		if err := store.SaveFunnelReleaseReview(ctx, "staging", review); err != nil {
			t.Fatal(err)
		}
	}
	if err := store.SaveFunnelReleaseReview(ctx, "staging", comparison); !errors.Is(err, state.ErrConflict) {
		t.Fatalf("duplicate capture: %v", err)
	}
	if got, err := store.GetFunnelReleaseReview(ctx, "staging", comparison.ID); err != nil || !reflect.DeepEqual(got, comparison) {
		t.Fatalf("read captured comparison: %+v, %v", got, err)
	}
	if _, err := store.GetFunnelReleaseReview(ctx, "production", comparison.ID); !errors.Is(err, state.ErrNotFound) {
		t.Fatalf("comparison leaked outside its environment: %v", err)
	}
	if items, err := store.ListFunnelReleaseReviews(ctx, "staging", true); err != nil ||
		len(items) != 2 || items[0].ID != comparison.ID || items[0].ReleaseID != comparison.ReleaseID || items[1].ID != legacy.ID {
		t.Fatalf("combined list: %+v, %v", items, err)
	}
	if items, err := store.ListFunnelReleaseReviews(ctx, "staging", false); err != nil || len(items) != 1 || items[0].ID != legacy.ID {
		t.Fatalf("flag reviews only: %+v, %v", items, err)
	}
}
