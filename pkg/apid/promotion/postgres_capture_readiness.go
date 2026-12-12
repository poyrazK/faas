package promotion

import (
	"time"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/dbqueryinsights"
	"github.com/onebox-faas/faas/pkg/postgresdiagnosis"
	"github.com/onebox-faas/faas/pkg/state"
)

func CheckPostgresPromotionCapture(evidence state.PostgresPromotionCaptureEvidence, now time.Time) api.PostgresPromotionQueryCapturePolicy {
	policy := evidence.Policy
	result := &api.PostgresPromotionCaptureReadiness{Status: "ready", CheckedAt: now, Delivery: evidence.Delivery}
	policy.Readiness = result
	if policy.EnabledAt == nil {
		result.Status = "blocked"
		result.Checks = []api.PostgresPromotionCaptureReadinessCheck{
			captureCheckAction("capture", "blocked", "capture_disabled", "configure_capture", "Select a ready database binding with promotion-capture set."),
		}
		return policy
	}
	result.Checks = []api.PostgresPromotionCaptureReadinessCheck{
		{Name: "capture", Status: "ready", Code: "capture_enabled"},
		checkCaptureBinding(evidence),
	}
	if evidence.BindingReady && evidence.DatabaseReady && evidence.SupportedDatabase {
		samples := evidence.Samples
		samples.CoveragePercent = min(100, float64(samples.ObservedSeconds)*100/api.PostgresPromotionQueryWindow.Seconds())
		result.Samples = &samples
		result.Checks = append(result.Checks, checkCaptureSamples(evidence.QueryInsightsEnabled, samples, now))
	}
	result.Checks = append(result.Checks, checkCaptureWebhook(evidence))
	for _, check := range result.Checks {
		if check.Status == "blocked" {
			result.Status = "blocked"
			return policy
		}
		if check.Status == "waiting_for_samples" {
			result.Status = "waiting_for_samples"
		}
	}
	if result.Status == "waiting_for_samples" && recentCaptureSample(result.Samples.LastSampleAt, now) {
		retry := now.Add(dbqueryinsights.Interval)
		result.RetryAt = &retry
	}
	return policy
}

func checkCaptureBinding(evidence state.PostgresPromotionCaptureEvidence) api.PostgresPromotionCaptureReadinessCheck {
	switch {
	case !evidence.BindingReady:
		return captureCheckAction("binding", "blocked", "binding_not_ready", "review_binding", "Select a ready binding in this destination environment.")
	case evidence.Policy.DatabaseID == "" || !evidence.DatabaseReady:
		return captureCheckAction("binding", "blocked", "database_not_ready", "review_database", "Check the selected database state or select another ready binding.")
	case !evidence.SupportedDatabase:
		return captureCheckAction("binding", "blocked", "database_unsupported", "select_supported_database", "Select a native single-zone database that supports promotion capture.")
	default:
		return api.PostgresPromotionCaptureReadinessCheck{Name: "binding", Status: "ready", Code: "binding_ready"}
	}
}

func checkCaptureSamples(enabled bool, sample api.PostgresPromotionCaptureSamples, now time.Time) api.PostgresPromotionCaptureReadinessCheck {
	switch {
	case !enabled:
		return captureCheckAction("query_insights", "blocked", "query_insights_disabled", "enable_query_insights", "Enable Query Insights for the selected database.")
	case sample.LastSampleAt != nil && !recentCaptureSample(sample.LastSampleAt, now) ||
		sample.ObservedThrough != nil && !recentCaptureSample(sample.ObservedThrough, now):
		return captureCheckAction("query_insights", "waiting_for_samples", "samples_stale", "review_query_insights", "Check Query Insights collection and wait for recent observations.")
	case sample.LastSampleAt == nil || sample.ObservedThrough == nil || sample.ObservedSeconds <= 0:
		return captureCheckAction("query_insights", "waiting_for_samples", "no_observations", "wait_for_samples", "Wait for retained Query Insights observations from the selected database.")
	case sample.ObservedThrough.Before(*sample.LastSampleAt):
		return captureCheckAction("query_insights", "waiting_for_samples", "latest_interval_incomplete", "wait_for_samples", "Wait for a completed observation interval after the latest sample.")
	case sample.ObservedBoots != 1:
		return captureCheckAction("query_insights", "waiting_for_samples", "mixed_database_boots", "wait_for_samples", "Wait for a baseline window from one database boot.")
	case sample.CoveragePercent < postgresdiagnosis.MinQueryCoveragePercent:
		return captureCheckAction("query_insights", "waiting_for_samples", "low_coverage", "wait_for_samples", "Wait for at least 80% observation coverage in the recent baseline window.")
	default:
		return api.PostgresPromotionCaptureReadinessCheck{Name: "query_insights", Status: "ready", Code: "baseline_samples_ready"}
	}
}

func checkCaptureWebhook(evidence state.PostgresPromotionCaptureEvidence) api.PostgresPromotionCaptureReadinessCheck {
	switch {
	case evidence.Policy.RegressionAlert == nil:
		return api.PostgresPromotionCaptureReadinessCheck{Name: "webhook", Status: "not_configured", Code: "webhook_not_configured"}
	case !evidence.WebhookReady:
		return captureCheckAction("webhook", "blocked", "webhook_unavailable", "review_webhook", "Review the selected webhook and save an enabled receiver on the bound app subscribed to postgres.promotion.query_regressed.")
	default:
		return api.PostgresPromotionCaptureReadinessCheck{Name: "webhook", Status: "ready", Code: "webhook_ready"}
	}
}

func captureCheckAction(name, status, code, actionCode, message string) api.PostgresPromotionCaptureReadinessCheck {
	return api.PostgresPromotionCaptureReadinessCheck{
		Name: name, Status: status, Code: code,
		NextAction: &api.PostgresPromotionCaptureNextAction{Code: actionCode, Message: message},
	}
}

func recentCaptureSample(sample *time.Time, now time.Time) bool {
	return sample != nil && !sample.After(now) && now.Sub(*sample) <= 3*dbqueryinsights.Interval
}
