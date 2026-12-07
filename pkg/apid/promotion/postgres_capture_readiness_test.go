package promotion

import (
	"testing"
	"time"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/state"
)

func TestCheckPostgresPromotionCapture(t *testing.T) {
	now := time.Date(2026, time.December, 5, 10, 0, 0, 0, time.UTC)
	recent, stale := now.Add(-time.Minute), now.Add(-10*time.Minute)
	for _, tc := range []struct {
		name, status, code string
		retry              bool
		change             func(*state.PostgresPromotionCaptureEvidence)
	}{
		{"ready with optional webhook off", "ready", "webhook_not_configured", false, nil},
		{"capture disabled", "blocked", "capture_disabled", false, func(e *state.PostgresPromotionCaptureEvidence) { e.Policy.EnabledAt = nil }},
		{"binding moved", "blocked", "binding_not_ready", false, func(e *state.PostgresPromotionCaptureEvidence) { e.BindingReady = false }},
		{"database stopped", "blocked", "database_not_ready", false, func(e *state.PostgresPromotionCaptureEvidence) { e.DatabaseReady = false }},
		{"collection disabled", "blocked", "query_insights_disabled", false, func(e *state.PostgresPromotionCaptureEvidence) { e.QueryInsightsEnabled = false }},
		{"no recent observations", "waiting_for_samples", "no_observations", false, func(e *state.PostgresPromotionCaptureEvidence) { e.Samples = api.PostgresPromotionCaptureSamples{} }},
		{"stale samples", "waiting_for_samples", "samples_stale", false, func(e *state.PostgresPromotionCaptureEvidence) {
			e.Samples.LastSampleAt, e.Samples.ObservedThrough = &stale, &stale
		}},
		{"restart before the latest sample", "waiting_for_samples", "latest_interval_incomplete", true, func(e *state.PostgresPromotionCaptureEvidence) {
			oldInterval := recent.Add(-time.Minute)
			e.Samples.ObservedThrough = &oldInterval
		}},
		{"thin baseline", "waiting_for_samples", "low_coverage", true, func(e *state.PostgresPromotionCaptureEvidence) { e.Samples.ObservedSeconds = 1439 }},
		{"database restart", "waiting_for_samples", "mixed_database_boots", true, func(e *state.PostgresPromotionCaptureEvidence) { e.Samples.ObservedBoots = 2 }},
		{"receiver changed while collecting", "blocked", "webhook_unavailable", false, func(e *state.PostgresPromotionCaptureEvidence) {
			e.Policy.RegressionAlert = &api.PostgresPromotionQueryAlertPolicy{WebhookID: "webhook"}
			e.Samples.ObservedSeconds = 60
		}},
		{"ready receiver without prior delivery", "ready", "webhook_ready", false, func(e *state.PostgresPromotionCaptureEvidence) {
			e.Policy.RegressionAlert = &api.PostgresPromotionQueryAlertPolicy{WebhookID: "webhook"}
			e.WebhookReady = true
			e.Delivery = &api.PostgresPromotionCaptureDeliveryEvidence{Status: "no_retained_confirmation"}
		}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			evidence := state.PostgresPromotionCaptureEvidence{
				Policy:       api.PostgresPromotionQueryCapturePolicy{DatabaseID: "database", EnabledAt: &stale},
				BindingReady: true, DatabaseReady: true, SupportedDatabase: true, QueryInsightsEnabled: true,
				Samples: api.PostgresPromotionCaptureSamples{
					LastSampleAt: &recent, ObservedThrough: &recent, ObservedSeconds: 1440, ObservedBoots: 1,
				},
			}
			if tc.change != nil {
				tc.change(&evidence)
			}
			report := CheckPostgresPromotionCapture(evidence, now).Readiness
			if report.Status != tc.status || (report.RetryAt != nil) != tc.retry || report.Delivery != evidence.Delivery {
				t.Fatalf("unexpected readiness %+v", report)
			}
			for _, check := range report.Checks {
				if check.Code == tc.code {
					if (check.Status == "blocked" || check.Status == "waiting_for_samples") && check.NextAction == nil {
						t.Fatalf("missing next action for %+v", check)
					}
					return
				}
			}
			t.Fatalf("expected %q among %+v", tc.code, report.Checks)
		})
	}
}
