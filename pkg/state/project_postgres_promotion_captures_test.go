package state_test

import (
	"context"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"reflect"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/jackc/pgx/v5/pgtype"
	"github.com/onebox-faas/faas/migrations"
	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/db/pgtest"
	"github.com/onebox-faas/faas/pkg/state"
	"github.com/onebox-faas/faas/pkg/state/sqlc"
)

func TestPgStorePostgresPromotionCapture(t *testing.T) {
	pool := pgtest.Open(t)
	ctx := t.Context()
	store := state.NewPgStore(pool)
	exec := func(sql string, args ...any) {
		t.Helper()
		if _, err := pool.Exec(ctx, sql, args...); err != nil {
			t.Fatal(err)
		}
	}
	exec(`
		CREATE TABLE project_environments (id uuid PRIMARY KEY, project_id uuid, account_id uuid, slug text);
		CREATE TABLE apps (id uuid PRIMARY KEY, project_id uuid, deleted_at timestamptz,
			account_id uuid, org_id uuid, slug text, status text);
		CREATE TABLE projects (id uuid PRIMARY KEY, org_id uuid, slug text);
		CREATE TABLE accounts (id uuid PRIMARY KEY, plan text, status text, deletion_requested_at timestamptz, abuse_hold_at timestamptz);
		CREATE TABLE orgs (id uuid PRIMARY KEY, slug text, personal_org boolean, status text, deleted_pending boolean,
			deletion_requested_at timestamptz);
		CREATE TABLE app_webhooks (
			id uuid PRIMARY KEY, account_id uuid, app_id uuid, scope text, enabled boolean, event_filter text[],
			delivery_format text, target_url text
		);
		CREATE TABLE app_webhook_deliveries (
			id uuid PRIMARY KEY DEFAULT gen_random_uuid(), webhook_id uuid, app_id uuid, account_id uuid, event text, payload jsonb,
			attempt integer, status text, last_error text, last_response_code int, next_attempt_at timestamptz,
			delivered_at timestamptz, created_at timestamptz DEFAULT now(), updated_at timestamptz DEFAULT now()
		);
		CREATE TABLE managed_postgres_databases (
			id uuid PRIMARY KEY, account_id uuid, org_id uuid, provider_resource_id text,
			state text, availability text, clone_resource_role text, deleted_at timestamptz
		);
		CREATE TABLE managed_postgres_bindings (
			id uuid PRIMARY KEY, database_id uuid, database_account_id uuid, app_id uuid, scope text,
			state text, deleted_at timestamptz
		);
		CREATE TABLE native_postgres_query_settings (
			database_id uuid PRIMARY KEY, enabled boolean, updated_at timestamptz, sampled_at timestamptz
		);
		CREATE TABLE native_postgres_query_intervals (
			database_id uuid, started_at timestamptz, ended_at timestamptz, boot_at timestamptz
		);
		CREATE TABLE project_environment_promotions (
			id uuid PRIMARY KEY, account_id uuid, project_id uuid, project_slug text, to_environment text, created_at timestamptz,
			status text, verification_status text, completed_at timestamptz,
			previous_target_release_set_id uuid, target_release_set_id uuid, from_environment text NOT NULL DEFAULT 'staging',
			verification_started_at timestamptz, verification_completed_at timestamptz
		);
		CREATE TABLE managed_postgres_compute_starts (
			database_id uuid, account_id uuid, provider_operation_id text, started_at timestamptz, cause text
		);
	`)
	applyMigration := func(name string) {
		t.Helper()
		migration, err := migrations.FS.ReadFile(name)
		if err != nil {
			t.Fatal(err)
		}
		up, _, _ := strings.Cut(string(migration), "-- +goose Down")
		exec(up)
	}
	for _, name := range []string{
		"20260927204249720_app_webhook_delivery_attempts.sql",
		"20260928125952592_app_webhook_recovery_probe.sql",
		"20260928221118225_app_webhook_receiver_cooldown.sql",
		"20260929004221772_app_webhook_event_outbox.sql",
		"20261126223533233_native_postgres_error_history.sql",
		"20261208201531220_postgres_promotion_query_capture_policies.sql",
		"20261208201531230_postgres_promotion_query_captures.sql",
		"20261208201531240_postgres_promotion_query_regression_alerts.sql",
		"20261208201531260_postgres_promotion_saved_timeline.sql",
	} {
		applyMigration(name)
	}
	const id = "00000000-0000-4000-8000-00000000000"
	account, org, db, binding := id+"1", id+"2", id+"3", id+"4"
	app, project, environment, provider := id+"5", id+"6", id+"7", id+"8"
	promotion, previous, active, lease := id+"9", id+"a", id+"b", id+"c"
	env := state.ProjectEnvironment{ID: environment, ProjectID: project, AccountID: account, Slug: "production"}
	exec("INSERT INTO project_environments VALUES ($1, $2, $3, 'production')", environment, project, account)
	exec("INSERT INTO apps VALUES ($1, $2, NULL, $3, $4, 'checkout', 'active')", app, project, account, org)
	exec("INSERT INTO projects VALUES ($1, $2, 'shop')", project, org)
	exec("INSERT INTO accounts VALUES ($1, 'pro', 'active', NULL, NULL)", account)
	exec("INSERT INTO orgs VALUES ($1, 'acme', false, 'active', false, NULL)", org)
	exec("INSERT INTO managed_postgres_databases VALUES ($1, $2, $3, $4, 'ready', 'single_zone', 'target', NULL)", db, account, org, provider)
	exec("INSERT INTO managed_postgres_bindings VALUES ($1, $2, $3, $4, 'production', 'ready', NULL)", binding, db, account, app)
	exec("INSERT INTO native_postgres_query_settings VALUES ($1, true, now() - interval '26 minutes', now())", provider)
	if _, err := store.SetPostgresPromotionCapturePolicy(ctx, env, account, binding, nil); !errors.Is(err, state.ErrConflict) {
		t.Fatalf("foreign owner selected a binding: %v", err)
	}
	policy, err := store.SetPostgresPromotionCapturePolicy(ctx, env, org, binding, nil)
	if err != nil || policy.BindingID != binding || policy.EnabledAt == nil {
		t.Fatalf("policy %+v, error %v", policy, err)
	}
	same, err := store.SetPostgresPromotionCapturePolicy(ctx, env, org, binding, nil)
	if err != nil || same.EnabledAt == nil || !same.EnabledAt.Equal(*policy.EnabledAt) {
		t.Fatalf("policy retry changed opt-in time: %+v, %v", same, err)
	}
	// The part of history before collection was most recently enabled cannot qualify.
	exec(`INSERT INTO native_postgres_query_intervals VALUES
		($1, now() - interval '29 minutes', now() - interval '26 minutes', now() - interval '1 hour'),
		($1, now() - interval '25 minutes', now() - interval '1 minute', now() - interval '1 hour')`, provider)
	evidence, err := store.PostgresPromotionCaptureEvidence(ctx, env, org, time.Now().UTC())
	if err != nil || evidence.Policy.DatabaseID != db || !evidence.BindingReady || !evidence.DatabaseReady ||
		!evidence.SupportedDatabase || !evidence.QueryInsightsEnabled || evidence.Samples.LastSampleAt == nil ||
		evidence.Samples.ObservedSeconds != 1440 || evidence.Samples.ObservedBoots != 1 || evidence.Delivery != nil {
		t.Fatalf("capture evidence %+v: %v", evidence, err)
	}
	otherOwner, err := store.PostgresPromotionCaptureEvidence(ctx, env, account, time.Now().UTC())
	if err != nil || otherOwner.Policy.EnabledAt != nil || otherOwner.Policy.BindingID != "" {
		t.Fatalf("foreign capture evidence %+v: %v", otherOwner, err)
	}
	exec("UPDATE project_postgres_capture_policies SET enabled_at = now() - interval '2 hours'")
	exec(`INSERT INTO project_environment_promotions VALUES (
		$1, $2, $3, 'shop', 'production', now() - interval '1 hour',
		'running', 'verifying', NULL, $4, $5
	)`, promotion, account, project, previous, active)
	exec(`UPDATE project_environment_promotions SET status = 'succeeded', verification_status = 'verified',
		completed_at = now() - interval '32 minutes' WHERE id = $1`, promotion)
	pending, err := store.PostgresPromotionCapture(ctx, promotion, org)
	if err != nil || pending.Status != "pending" || pending.Result != nil || pending.TargetReleaseID != active {
		t.Fatalf("pending %+v, error %v", pending, err)
	}
	job, err := store.ClaimPostgresPromotionCapture(ctx, lease)
	if err != nil || job == nil || job.PromotionID != promotion || job.DatabaseID != db {
		t.Fatalf("claim %+v, error %v", job, err)
	}
	if other, err := store.ClaimPostgresPromotionCapture(ctx, id+"d"); other != nil || err != nil {
		t.Fatalf("duplicate claim %+v, %v", other, err)
	}
	if ok, err := store.PostgresPromotionCaptureBindingCurrent(ctx, *job); err != nil || !ok {
		t.Fatalf("binding current = %v, error %v", ok, err)
	}
	webhookID := id + "e"
	const receiverURL = "https://receiver.example.invalid/regressions"
	exec("INSERT INTO app_webhooks VALUES ($1, $2, $3, 'app', true, ARRAY[$4::text], 'json', $5)",
		webhookID, account, app, api.PostgresPromotionQueryRegressionWebhookEvent, receiverURL)
	alert := &state.PostgresPromotionQueryAlertTarget{
		PostgresPromotionQueryAlertPolicy: api.PostgresPromotionQueryAlertPolicy{
			WebhookID: webhookID, MinLatencyIncreasePercent: 30, MinAddedExecutionMSPerMinute: 1000,
		},
		Receiver: state.ProjectBackupScheduleFirstRunWebhookTarget{
			AppID: app, WebhookID: webhookID, ReceiverSHA256: sha256.Sum256([]byte(receiverURL)),
		},
	}
	wrong := *alert
	wrong.Receiver.ReceiverSHA256 = sha256.Sum256([]byte(receiverURL + "-wrong"))
	if _, err := store.SetPostgresPromotionCapturePolicy(ctx, env, org, binding, &wrong); !errors.Is(err, state.ErrPostgresPromotionQueryAlertReceiver) {
		t.Fatalf("invalid receiver pin accepted: %v", err)
	}
	configured, err := store.SetPostgresPromotionCapturePolicy(ctx, env, org, binding, alert)
	if err != nil || configured.RegressionAlert == nil || *configured.RegressionAlert != alert.PostgresPromotionQueryAlertPolicy {
		t.Fatalf("configured %+v: %v", configured, err)
	}

	before := api.PostgresQueryComparisonMetrics{Calls: 100, MeanExecutionMS: 10, ExecutionMSPerMinute: 1000}
	after := api.PostgresQueryComparisonMetrics{Calls: 200, MeanExecutionMS: 13, ExecutionMSPerMinute: 2000}
	result := api.PostgresPromotionQueryImpact{
		Scope: "database_wide", PromotionID: promotion, Status: "compared", Code: "promotion_query_windows_compared",
		Comparison: &api.PostgresQueryComparison{Verdict: "compared", Queries: []api.PostgresQueryComparisonRow{
			{QueryID: "private-query-id", Verdict: "slower", Before: &before, After: &after},
		}},
	}
	if err := store.FinishPostgresPromotionCapture(ctx, promotion, id+"d", result); err != nil {
		t.Fatal(err)
	}
	stillPending, err := store.PostgresPromotionCapture(ctx, promotion, org)
	if err != nil || stillPending.Status != "pending" || stillPending.RegressionNotification != nil {
		t.Fatalf("stale lease changed capture: %+v, %v", stillPending, err)
	}
	var noSnapshot bool
	if err := pool.QueryRow(ctx, "SELECT saved_timeline IS NULL FROM project_postgres_promotion_captures WHERE promotion_id = $1", promotion).Scan(&noSnapshot); err != nil || !noSnapshot {
		t.Fatalf("stale lease unexpectedly finalized the timeline, query error %v", err)
	}
	if err := store.FinishPostgresPromotionCapture(ctx, promotion, lease, result); err != nil {
		t.Fatal(err)
	}
	saved, err := store.PostgresPromotionCapture(ctx, promotion, org)
	if err != nil || saved.Status != "captured" || saved.CapturedAt == nil || saved.Result == nil || saved.Result.Code != result.Code ||
		saved.RegressionNotification != nil {
		t.Fatalf("promotion admitted before opt-in %+v, error %v", saved, err)
	}

	legacy := id + "f"
	exec(`INSERT INTO project_environment_promotions VALUES ($1, $2, $3, 'shop', 'production', now(),
		'succeeded', 'verified', now(), $4, $4)`, legacy, account, project, active)
	applyMigration("20261208201531250_postgres_promotion_capture_decisions.sql")
	history, err := store.PostgresPromotionCaptureHistory(ctx, env.ID, org, []string{legacy, promotion}, time.Now().UTC())
	if err != nil || history[legacy].Status != "not_recorded" || history[legacy].DecidedAt != nil ||
		history[promotion].Status != "captured" || history[promotion].DecidedAt != nil {
		t.Fatalf("older history %+v, error %v", history, err)
	}

	for _, scenario := range []struct {
		name, id, verdict, captureStatus, noticeStatus, noticeCode string
		executionAfter                                             float64
	}{
		{"insufficient evidence", "11", "insufficient_evidence", "insufficient_evidence", "not_triggered", "insufficient_evidence", 2000},
		{"traffic only", "12", "more_traffic", "compared", "not_triggered", "below_notification_threshold", 3000},
		{"small impact", "13", "slower", "compared", "not_triggered", "below_notification_threshold", 1999},
		{"regression at threshold", "14", "slower", "compared", "pending", "query_regression_detected", 2000},
	} {
		t.Run(scenario.name, func(t *testing.T) {
			promotionID := "00000000-0000-4000-8000-0000000000" + scenario.id
			exec(`INSERT INTO project_environment_promotions VALUES ($1, $2, $3, 'shop', 'production', now(),
				'running', 'verifying', NULL, $4, $5)`, promotionID, account, project, previous, active)
			check, err := store.PostgresPromotionVerification(ctx, env, org, promotionID, api.DefaultPostgresPromotionQueryAlertThresholds(), true, time.Now().UTC())
			if err != nil || check.Status != "pending" || check.Code != "promotion_verification_pending" || check.Explanation != nil {
				t.Fatalf("running promotion verification %+v: %v", check, err)
			}
			exec(`UPDATE project_environment_promotions SET status = 'succeeded', verification_status = 'verified',
				completed_at = now() - interval '32 minutes' WHERE id = $1`, promotionID)
			job, err := store.ClaimPostgresPromotionCapture(ctx, lease)
			if err != nil || job == nil || job.PromotionID != promotionID {
				t.Fatalf("claim %+v, error %v", job, err)
			}
			after.ExecutionMSPerMinute = scenario.executionAfter
			result.Status, result.PromotionID, result.Code = scenario.captureStatus, promotionID, "promotion_query_windows_compared"
			if scenario.captureStatus == "insufficient_evidence" {
				result.Code = "insufficient_evidence"
			}
			result.Comparison.Queries[0].Verdict = scenario.verdict
			for range 2 {
				if err := store.FinishPostgresPromotionCapture(ctx, promotionID, lease, result); err != nil {
					t.Fatal(err)
				}
			}
			assertPromotionQueryNotice(ctx, t, store, promotionID, org, scenario.noticeStatus, scenario.noticeCode)
			items, err := store.PostgresPromotionCaptureHistory(ctx, env.ID, org, []string{promotionID}, time.Now().UTC())
			expected := map[string]string{"insufficient_evidence": "insufficient_evidence", "more_traffic": "no_slower_queries", "slower": "slower_queries"}
			if item := items[promotionID]; err != nil || item.ComparisonOutcome != expected[scenario.verdict] {
				t.Fatalf("comparison history %+v, error %v", item, err)
			}
		})
	}

	alertPromotion := "00000000-0000-4000-8000-000000000014"
	now := time.Now().UTC()
	thresholds := api.DefaultPostgresPromotionQueryAlertThresholds()
	for _, check := range []struct {
		id, status, code string
	}{
		{alertPromotion, "regressed", "query_regression_detected"},
		{"00000000-0000-4000-8000-000000000013", "passed", "within_query_budget"},
		{"00000000-0000-4000-8000-000000000011", "inconclusive", "insufficient_evidence"},
		{legacy, "inconclusive", "capture_decision_not_recorded"},
	} {
		report, err := store.PostgresPromotionVerification(ctx, env, org, check.id, thresholds, true, now)
		if err != nil || report.Status != check.status || report.Code != check.code ||
			report.PromotionID != check.id || report.FromEnvironment != "staging" || report.TargetReleaseID != active || report.Thresholds != thresholds {
			t.Fatalf("verification for %s %+v: %v", check.id, report, err)
		}
		if check.status == "regressed" && (report.FollowUp == nil || report.FollowUp.Arguments.PromotionID != check.id || report.DatabaseID != db) {
			t.Fatalf("regression missing exact follow-up: %+v", report)
		}
		switch check.status {
		case "regressed":
			evidence := report.Explanation
			if evidence == nil || evidence.MatchingQueryCount != 1 || len(evidence.Queries) != 1 ||
				evidence.Queries[0].LatencyIncreasePercent != 30 || evidence.Queries[0].AddedExecutionMSPerMinute != 1000 {
				t.Fatalf("threshold equality missing from explanation: %+v", evidence)
			}
		case "passed":
			if report.Explanation == nil || report.Explanation.MatchingQueryCount != 0 || report.Explanation.Queries == nil {
				t.Fatalf("expected an empty explanation: %+v", report.Explanation)
			}
		default:
			if report.Explanation != nil {
				t.Fatalf("inconclusive evidence leaked query details: %+v", report.Explanation)
			}
		}
	}
	t.Run("rank and limit queries that meet both thresholds", func(t *testing.T) {
		original, err := json.Marshal(result)
		if err != nil {
			t.Fatal(err)
		}
		comparison := *result.Comparison
		comparison.Before.CoveragePercent, comparison.After.CoveragePercent = 88, 95
		comparison.Queries = nil
		addQuery := func(id string, latency, addedMS float64) {
			metrics := api.PostgresQueryComparisonMetrics{MeanExecutionMS: latency, ExecutionMSPerMinute: 1000 + addedMS, CallsPerMinute: 8}
			comparison.Queries = append(comparison.Queries, api.PostgresQueryComparisonRow{
				QueryID: id, Verdict: "slower", Before: &before, After: &metrics,
			})
		}
		for i := range 6 {
			addQuery(strconv.Itoa(i+1), 14, 1000+float64(100*i))
		}
		addQuery("7", 12, 5000)
		addQuery("8", 50, 999)
		evidence := result
		evidence.Comparison = &comparison
		data, err := json.Marshal(evidence)
		if err != nil {
			t.Fatal(err)
		}
		exec("UPDATE project_postgres_promotion_captures SET result = $2 WHERE promotion_id = $1", alertPromotion, data)
		defer exec("UPDATE project_postgres_promotion_captures SET result = $2 WHERE promotion_id = $1", alertPromotion, original)
		report, err := store.PostgresPromotionVerification(ctx, env, org, alertPromotion, thresholds, true, now)
		explanation := report.Explanation
		if err != nil || report.Status != "regressed" || explanation == nil || explanation.Scope != "database_wide" ||
			explanation.BeforeCoveragePercent != 88 || explanation.AfterCoveragePercent != 95 ||
			explanation.MatchingQueryCount != 6 || explanation.LargestAddedExecutionMSPerMinute != 1500 ||
			len(explanation.Queries) != api.PostgresPromotionVerificationQueryLimit || explanation.Queries[0].QueryID != "6" ||
			explanation.Queries[0].After.CallsPerMinute != 8 || explanation.Queries[4].QueryID != "2" {
			t.Fatalf("unexpected explanation %+v: %v", explanation, err)
		}
		defaultReport, err := store.PostgresPromotionVerification(ctx, env, org, alertPromotion, thresholds, false, now)
		if err != nil || defaultReport.Status != report.Status || defaultReport.Code != report.Code || defaultReport.Explanation != nil {
			t.Fatalf("explanation changed the default verdict: %+v, %v", defaultReport, err)
		}
	})
	thresholds.MinLatencyIncreasePercent = 40
	report, err := store.PostgresPromotionVerification(ctx, env, org, alertPromotion, thresholds, false, now)
	if err != nil || report.Status != "passed" {
		t.Fatalf("higher budget verification %+v: %v", report, err)
	}
	report, err = store.PostgresPromotionVerification(ctx, env, org, alertPromotion, thresholds, true, now.Add(31*24*time.Hour))
	if err != nil || report.Status != "inconclusive" || report.Code != "capture_retention_expired" || report.FollowUp != nil || report.Explanation != nil {
		t.Fatalf("expired verification %+v: %v", report, err)
	}
	if _, err := store.PostgresPromotionVerification(ctx, env, account, alertPromotion, thresholds, true, now); !errors.Is(err, state.ErrNotFound) {
		t.Fatalf("foreign verification returned %v", err)
	}
	t.Run("timeline aligns retained events with exact saved windows", func(t *testing.T) {
		cutover := now.Add(-35 * time.Minute).Truncate(time.Microsecond)
		confirmed := cutover.Add(3 * time.Minute)
		beforeStart, afterEnd := cutover.Add(-30*time.Minute), confirmed.Add(30*time.Minute)
		beforeBoot, afterBoot := beforeStart.Add(-time.Hour), cutover.Add(time.Minute)
		original, err := json.Marshal(result)
		if err != nil {
			t.Fatal(err)
		}
		impact := result
		impact.Status, impact.Code, impact.CutoverAt = "insufficient_evidence", "different_database_boots", &cutover
		impact.Before = &api.PostgresObservationWindow{Start: beforeStart, End: cutover}
		impact.After = &api.PostgresObservationWindow{Start: confirmed, End: afterEnd}
		impact.Comparison = &api.PostgresQueryComparison{Verdict: "insufficient_evidence",
			Before: api.PostgresQueryComparisonWindow{CoveragePercent: 93, BootAt: &beforeBoot, ObservedThrough: &cutover},
			After:  api.PostgresQueryComparisonWindow{CoveragePercent: 98, BootAt: &afterBoot, ObservedThrough: &afterEnd},
		}
		raw, err := json.Marshal(impact)
		if err != nil {
			t.Fatal(err)
		}
		exec("UPDATE project_postgres_promotion_captures SET result = $2 WHERE promotion_id = $1", alertPromotion, raw)
		defer exec("UPDATE project_postgres_promotion_captures SET result = $2 WHERE promotion_id = $1", alertPromotion, original)
		exec("UPDATE project_environment_promotions SET verification_started_at = $2, verification_completed_at = $3 WHERE id = $1",
			alertPromotion, cutover, confirmed)
		exec(`INSERT INTO managed_postgres_compute_starts VALUES
			($1, $2, 'before', $4, 'request'), ($1, $2, 'rollout', $5, 'app_wake'), ($1, $2, 'after', $6, 'external'),
			($1, $2, 'after_end', $7, 'cron'), ($1, $3, 'other_account', $5, 'cron')`,
			db, account, org, beforeStart, afterBoot, confirmed, afterEnd)
		exec("INSERT INTO native_postgres_error_history_settings VALUES ($1, gen_random_uuid(), true)", db)
		retired := "99999999-9999-4999-8999-999999999999"
		exec(`INSERT INTO native_postgres_error_events VALUES
			(gen_random_uuid(), $1, $2, 'ERROR', '40P01', $6),
			(gen_random_uuid(), $1, $3, 'ERROR', '57014', NULL),
			(gen_random_uuid(), $1, $4, 'ERROR', '55P03', $7),
			(gen_random_uuid(), $1, $4, 'ERROR', '57014', NULL),
			(gen_random_uuid(), $1, $5, 'ERROR', '40P01', $6)`,
			db, beforeStart, afterBoot, confirmed, afterEnd, binding, retired)

		timeline, err := store.PostgresPromotionTimeline(ctx, env, org, alertPromotion, true, now)
		if err != nil || timeline.Before == nil || timeline.After == nil ||
			timeline.PromotionID != alertPromotion || timeline.DatabaseID != db || timeline.TargetReleaseID != active ||
			timeline.Sources.Comparison.Code != "different_database_boots" || *timeline.Before.CoveragePercent != 93 ||
			!timeline.After.BootAt.Equal(afterBoot) || timeline.Sources.ComputeActivity.Status != "observed" {
			t.Fatalf("unexpected timeline %+v, error %v", timeline, err)
		}
		var phases []string
		boots := 0
		for index, event := range timeline.Events {
			if index > 0 && event.At.Before(timeline.Events[index-1].At) {
				t.Fatalf("events out of order: %+v", timeline.Events)
			}
			switch event.Kind {
			case "database_compute_started":
				phases = append(phases, event.Phase)
			case "database_boot_observed":
				boots++
			}
		}
		if strings.Join(phases, ",") != "before,rollout,after" || boots != 2 {
			t.Fatalf("compute and boot event placement %+v", timeline.Events)
		}
		evidence := timeline.Sources.QueryErrors
		if evidence.Before.Counts == nil || *evidence.Before.Counts != (api.PostgresPromotionTimelineSQLStateCounts{Deadlock: 1}) ||
			evidence.After.Counts == nil || *evidence.After.Counts != (api.PostgresPromotionTimelineSQLStateCounts{LockNotAvailable: 1, QueryCanceled: 1}) {
			t.Fatalf("unexpected retained error counts %+v", evidence)
		}
		if evidence.ByBinding == nil || len(evidence.ByBinding.Groups) != 3 {
			t.Fatalf("expected active, unresolved, and unattributed groups: %+v", evidence.ByBinding)
		}
		grouped := make(map[string]api.PostgresPromotionTimelineBindingGroup)
		var sumBefore, sumAfter api.PostgresPromotionTimelineSQLStateCounts
		for _, group := range evidence.ByBinding.Groups {
			grouped[group.BindingID] = group
			if group.Before == nil || group.After == nil {
				t.Fatalf("available windows should include known zeroes: %+v", group)
			}
			sumBefore.Deadlock += group.Before.Counts.Deadlock
			sumBefore.LockNotAvailable += group.Before.Counts.LockNotAvailable
			sumBefore.QueryCanceled += group.Before.Counts.QueryCanceled
			sumAfter.Deadlock += group.After.Counts.Deadlock
			sumAfter.LockNotAvailable += group.After.Counts.LockNotAvailable
			sumAfter.QueryCanceled += group.After.Counts.QueryCanceled
		}
		if sumBefore != *evidence.Before.Counts || sumAfter != *evidence.After.Counts ||
			grouped[binding].App != "checkout" || grouped[binding].AppID != app ||
			grouped[retired].App != "" || grouped[retired].Kind != "binding" ||
			grouped[""].Kind != "unattributed" || grouped[""].After.FollowUp == nil ||
			grouped[""].After.FollowUp.Binding != "unattributed" {
			t.Fatalf("unexpected groups or inconsistent totals: %+v", grouped)
		}
		followUp := grouped[retired].After.FollowUp
		if followUp == nil || followUp.Binding != retired || followUp.DatabaseID != db ||
			!followUp.From.Equal(confirmed) || !followUp.Until.Equal(afterEnd) {
			t.Fatalf("unexpected retired binding follow-up %+v", followUp)
		}
		readEvents := sqlc.ListNativePostgresErrorEventsParams{Since: pgtype.Timestamptz{Time: followUp.From, Valid: true},
			UntilAt: pgtype.Timestamptz{Time: followUp.Until, Valid: true}, ResultLimit: 10}
		if err := readEvents.DatabaseID.Scan(db); err != nil {
			t.Fatal(err)
		}
		if err := readEvents.FilterBindingID.Scan(retired); err != nil {
			t.Fatal(err)
		}
		rows, err := sqlc.New().ListNativePostgresErrorEvents(ctx, pool, readEvents)
		if err != nil || len(rows) != 1 || rows[0].Sqlstate != "55P03" {
			t.Fatalf("unexpected exact binding events %+v, error %v", rows, err)
		}
		readEvents.FilterBindingID, readEvents.Unattributed = pgtype.UUID{}, true
		rows, err = sqlc.New().ListNativePostgresErrorEvents(ctx, pool, readEvents)
		if err != nil || len(rows) != 1 || rows[0].BindingID.Valid || rows[0].Sqlstate != "57014" {
			t.Fatalf("unexpected unattributed events %+v, error %v", rows, err)
		}
		basic, err := store.PostgresPromotionTimeline(ctx, env, org, alertPromotion, false, now)
		if err != nil || basic.Sources.QueryErrors.ByBinding != nil ||
			*basic.Sources.QueryErrors.Before.Counts != sumBefore || *basic.Sources.QueryErrors.After.Counts != sumAfter {
			t.Fatalf("default timeline changed totals or included groups: %+v, error %v", basic.Sources.QueryErrors, err)
		}
		partialClock := now.Add(24*time.Hour - 40*time.Minute)
		partial, err := store.PostgresPromotionTimeline(ctx, env, org, alertPromotion, true, partialClock)
		if err != nil || partial.Sources.QueryErrors.Before.Status != "partial" ||
			partial.Sources.QueryErrors.Before.From == nil || !partial.Sources.QueryErrors.Before.From.Equal(partialClock.Add(-24*time.Hour)) ||
			partial.Sources.QueryErrors.Before.Counts == nil || partial.Sources.QueryErrors.Before.Counts.Deadlock != 0 ||
			partial.Sources.QueryErrors.After.Status != "observed" {
			t.Fatalf("retention partial timeline %+v, error %v", partial.Sources.QueryErrors, err)
		}
		expired, err := store.PostgresPromotionTimeline(ctx, env, org, alertPromotion, true, now.Add(31*24*time.Hour))
		if err != nil || expired.Sources.Comparison.Status != "expired" || expired.Before != nil || expired.After != nil ||
			expired.Sources.ComputeActivity.Status != "unavailable" {
			t.Fatalf("expired timeline %+v, error %v", expired, err)
		}

		// Rows completed by an earlier worker remain readable in live mode.
		exec("UPDATE project_postgres_promotion_captures SET saved_timeline = NULL WHERE promotion_id = $1", alertPromotion)
		older, err := store.PostgresPromotionSavedTimeline(ctx, env, org, alertPromotion, true, now)
		if err != nil || older.Snapshot == nil || older.Snapshot.Status != "not_recorded" || len(older.Events) != 0 {
			t.Fatalf("unexpected saved response for an older capture: %+v, %v", older, err)
		}

		claim := func(promotionID, fromRelease, toRelease string) {
			t.Helper()
			exec(`INSERT INTO project_environment_promotions VALUES ($1, $2, $3, 'shop', 'production', now(),
				'running', 'verifying', NULL, $4, $5)`, promotionID, account, project, fromRelease, toRelease)
			t.Cleanup(func() { exec("DELETE FROM project_environment_promotions WHERE id = $1", promotionID) })
			exec(`UPDATE project_environment_promotions SET status = 'succeeded', verification_status = 'verified',
				completed_at = $2, verification_completed_at = $2 WHERE id = $1`, promotionID, confirmed)
			job, err := store.ClaimPostgresPromotionCapture(ctx, lease)
			if err != nil || job == nil || job.PromotionID != promotionID {
				t.Fatalf("could not claim snapshot fixture %+v, %v", job, err)
			}
		}
		capturedPromotion := "10000000-0000-4000-8000-000000000001"
		claim(capturedPromotion, previous, active)
		waiting, err := store.PostgresPromotionSavedTimeline(ctx, env, org, capturedPromotion, true, time.Now().UTC())
		if err != nil || waiting.Snapshot == nil || waiting.Snapshot.Status != "pending" {
			t.Fatalf("unexpected pending snapshot %+v, %v", waiting.Snapshot, err)
		}
		impact.PromotionID = capturedPromotion
		if err := store.FinishPostgresPromotionCapture(ctx, capturedPromotion, lease, impact); err != nil {
			t.Fatal(err)
		}
		old, err := store.PostgresPromotionSavedTimeline(ctx, env, org, capturedPromotion, true, time.Now().UTC())
		if err != nil || old.Snapshot == nil || old.Snapshot.Status != "saved" || old.Snapshot.SchemaVersion != 1 ||
			old.Snapshot.SavedAt == nil || old.Snapshot.ExpiresAt == nil || !old.CheckedAt.Equal(*old.Snapshot.SavedAt) ||
			old.Sources.QueryErrors.Before.Counts == nil || *old.Sources.QueryErrors.Before.Counts != sumBefore ||
			old.Sources.QueryErrors.After.Counts == nil || *old.Sources.QueryErrors.After.Counts != sumAfter ||
			old.Sources.QueryErrors.ByBinding == nil || len(old.Sources.QueryErrors.ByBinding.Groups) != 3 {
			t.Fatalf("could not reopen point-in-time evidence: %+v, %v", old, err)
		}
		for _, group := range old.Sources.QueryErrors.ByBinding.Groups {
			if group.Before.FollowUp != nil || group.After.FollowUp != nil {
				t.Fatalf("saved groups should contain retained counts instead of live follow-ups: %+v", group)
			}
		}
		exec("DELETE FROM native_postgres_error_events WHERE database_id = $1", db)
		exec("DELETE FROM managed_postgres_compute_starts WHERE database_id = $1", db)
		if err := store.FinishPostgresPromotionCapture(ctx, capturedPromotion, lease, impact); err != nil {
			t.Fatal(err)
		}
		later := now.Add(48 * time.Hour)
		archived, err := store.PostgresPromotionSavedTimeline(ctx, env, org, capturedPromotion, true, later)
		if err != nil || !reflect.DeepEqual(archived, old) {
			t.Fatalf("saved evidence changed after raw events expired: %+v, %v", archived, err)
		}
		live, err := store.PostgresPromotionTimeline(ctx, env, org, capturedPromotion, true, later)
		if err != nil || live.Snapshot != nil || live.Sources.QueryErrors.After.Status != "expired" {
			t.Fatalf("unexpected live evidence: %+v, %v", live, err)
		}
		withoutBindings, err := store.PostgresPromotionSavedTimeline(ctx, env, org, capturedPromotion, false, later)
		if err != nil || withoutBindings.Sources.QueryErrors.ByBinding != nil || withoutBindings.Sources.QueryErrors.After.Counts == nil ||
			*withoutBindings.Sources.QueryErrors.After.Counts != sumAfter {
			t.Fatalf("saved timeline projection lost totals: %+v, %v", withoutBindings, err)
		}
		pastExpiry, err := store.PostgresPromotionSavedTimeline(ctx, env, org, capturedPromotion, true, *old.Snapshot.ExpiresAt)
		if err != nil || pastExpiry.Snapshot == nil || pastExpiry.Snapshot.Status != "expired" ||
			pastExpiry.Before != nil || len(pastExpiry.Events) > 0 || pastExpiry.Sources.QueryErrors.ByBinding != nil {
			t.Fatalf("saved evidence remained visible after expiration: %+v, %v", pastExpiry, err)
		}
		if _, err := store.PostgresPromotionSavedTimeline(ctx, env, account, capturedPromotion, true, later); !errors.Is(err, state.ErrNotFound) {
			t.Fatalf("foreign organization read saved evidence: %v", err)
		}

		failedSnapshot := "10000000-0000-4000-8000-000000000002"
		nextRelease := "10000000-0000-4000-8000-000000000003"
		claim(failedSnapshot, active, nextRelease)
		okResult := result
		okResult.PromotionID, okResult.Before, okResult.After = failedSnapshot, impact.Before, impact.After
		exec("ALTER TABLE native_postgres_error_history_settings RENAME TO hidden_error_history_settings")
		defer exec("ALTER TABLE hidden_error_history_settings RENAME TO native_postgres_error_history_settings")
		if err := store.FinishPostgresPromotionCapture(ctx, failedSnapshot, lease, okResult); err != nil {
			t.Fatal(err)
		}
		unavailable, err := store.PostgresPromotionSavedTimeline(ctx, env, org, failedSnapshot, true, time.Now().UTC())
		if err != nil || unavailable.Snapshot == nil || unavailable.Snapshot.Status != "unavailable" {
			t.Fatalf("auxiliary failure was not recorded: %+v, %v", unavailable.Snapshot, err)
		}
		comparison, err := store.PostgresPromotionCapture(ctx, failedSnapshot, org)
		if err != nil || comparison == nil || comparison.Status != "captured" || comparison.RegressionNotification == nil ||
			comparison.RegressionNotification.Code != "query_regression_detected" {
			t.Fatalf("auxiliary timeline failure affected comparison or alert: %+v, %v", comparison, err)
		}

		// A page containing a newer release still points to the older promotion's retained evidence.
		historyIDs := []string{failedSnapshot, capturedPromotion, alertPromotion}
		history, err := store.PostgresPromotionCaptureHistory(ctx, environment, org, historyIDs, later)
		if err != nil || len(history) != len(historyIDs) {
			t.Fatalf("could not read saved timeline summaries: %+v, %v", history, err)
		}
		saved := history[capturedPromotion].SavedTimeline
		if saved == nil || !reflect.DeepEqual(saved.Snapshot, *old.Snapshot) || saved.FollowUp == nil ||
			saved.FollowUp.Tool != api.PostgresPromotionTimelineTool ||
			saved.FollowUp.Arguments != (api.PostgresPromotionTimelineArguments{
				Project: "shop", Environment: "production", PromotionID: capturedPromotion, Saved: true, ByBinding: true,
			}) {
			t.Fatalf("unexpected history follow-up: %+v", saved)
		}
		for id, status := range map[string]string{failedSnapshot: "unavailable", alertPromotion: "not_recorded"} {
			if summary := history[id].SavedTimeline; summary == nil || summary.Snapshot.Status != status || summary.FollowUp != nil {
				t.Fatalf("timeline summary for %s: %+v, want %s with no follow-up", id, summary, status)
			}
		}
		follow := saved.FollowUp.Arguments
		opened, err := store.PostgresPromotionSavedTimeline(ctx, env, org, follow.PromotionID, follow.ByBinding, later)
		if err != nil || opened.TargetReleaseID != active || !reflect.DeepEqual(opened, old) {
			t.Fatalf("history opened different evidence: %+v, %v", opened, err)
		}
		history, err = store.PostgresPromotionCaptureHistory(ctx, environment, org, []string{capturedPromotion}, *old.Snapshot.ExpiresAt)
		if summary := history[capturedPromotion].SavedTimeline; err != nil || summary == nil || summary.Snapshot.Status != "expired" || summary.FollowUp != nil {
			t.Fatalf("expired history summary: %+v, %v", summary, err)
		}
		history, err = store.PostgresPromotionCaptureHistory(ctx, environment, account, historyIDs, later)
		if err != nil || len(history) != 0 {
			t.Fatalf("foreign organization read saved timeline history: %+v, %v", history, err)
		}
	})
	if _, err := store.PostgresPromotionTimeline(ctx, env, account, alertPromotion, true, now); !errors.Is(err, state.ErrNotFound) {
		t.Fatalf("foreign timeline returned %v", err)
	}
	percent := 40
	tighter, err := store.PostgresPromotionQueryAlertPreview(ctx, env, org, api.PostgresPromotionQueryAlertPreviewOptions{
		MinLatencyIncreasePercent: &percent,
	}, now.Add(-7*24*time.Hour), now)
	if err != nil || tighter.BaselineSource != "saved_policy" || tighter.Baseline.MinLatencyIncreasePercent != 30 ||
		tighter.Proposed.MinLatencyIncreasePercent != 40 || tighter.Proposed.MinAddedExecutionMSPerMinute != 1000 ||
		tighter.Counts != (api.PostgresPromotionQueryAlertPreviewCounts{
			Evaluated: 5, Comparable: 4, InsufficientEvidence: 1, BaselineEligible: 2, NoLongerEligible: 2,
		}) {
		t.Fatalf("tighter preview %+v: %v", tighter, err)
	}
	var inspected bool
	for _, item := range tighter.Items {
		if item.PromotionID == alertPromotion && item.BaselineVerdict == "eligible" && item.ProposedVerdict == "below_threshold" &&
			item.Change == "no_longer_eligible" && item.FollowUp != nil &&
			item.FollowUp.Arguments.PromotionID == alertPromotion && item.FollowUp.Arguments.Database == db {
			inspected = true
		}
	}
	if !inspected {
		t.Fatalf("threshold change missing exact follow-up: %+v", tighter.Items)
	}
	addedMS := 500
	looser, err := store.PostgresPromotionQueryAlertPreview(ctx, env, org, api.PostgresPromotionQueryAlertPreviewOptions{
		MinAddedExecutionMSPerMinute: &addedMS,
	}, now.Add(-7*24*time.Hour), now)
	if err != nil || looser.Counts.ProposedEligible != 3 || looser.Counts.NewlyEligible != 1 ||
		looser.Counts.InsufficientEvidence != 1 || looser.Counts.NoLongerEligible != 0 {
		t.Fatalf("looser preview %+v: %v", looser, err)
	}
	explicitWindow, err := store.PostgresPromotionQueryAlertPreview(ctx, env, org, api.PostgresPromotionQueryAlertPreviewOptions{
		MinAddedExecutionMSPerMinute: &addedMS,
	}, now.Add(-time.Minute), now)
	if err != nil || explicitWindow.Counts.Evaluated != 0 || len(explicitWindow.Items) != 0 {
		t.Fatalf("out-of-window captures were evaluated: %+v, %v", explicitWindow, err)
	}
	var previewDeliveries int
	if err := pool.QueryRow(ctx, "SELECT count(*) FROM app_webhook_deliveries").Scan(&previewDeliveries); err != nil || previewDeliveries != 0 {
		t.Fatalf("preview wrote a delivery: %d, %v", previewDeliveries, err)
	}
	unchangedPolicy, err := store.PostgresPromotionCapturePolicy(ctx, env.ID, org)
	if err != nil || unchangedPolicy.RegressionAlert == nil || unchangedPolicy.RegressionAlert.MinLatencyIncreasePercent != 30 {
		t.Fatalf("preview changed the policy: %+v, %v", unchangedPolicy, err)
	}
	if _, err := store.SetPostgresPromotionCapturePolicy(ctx, env, org, binding, alert); err != nil {
		t.Fatal(err)
	}
	if err := store.RelayPostgresPromotionQueryAlert(ctx, time.Now()); err != nil {
		t.Fatal(err)
	}
	if err := store.RelayPostgresPromotionQueryAlert(ctx, time.Now()); !errors.Is(err, state.ErrNotFound) {
		t.Fatalf("duplicate relay: %v", err)
	}
	notice := assertPromotionQueryNotice(ctx, t, store, alertPromotion, org, "queued", "query_regression_detected")
	var payload []byte
	var event string
	if err := pool.QueryRow(ctx, "SELECT payload, event FROM app_webhook_deliveries WHERE id = $1", notice.DeliveryID).Scan(&payload, &event); err != nil {
		t.Fatal(err)
	}
	var external api.PostgresPromotionQueryRegressionPayload
	if err := json.Unmarshal(payload, &external); err != nil || event != api.PostgresPromotionQueryRegressionWebhookEvent ||
		external.SchemaVersion != 1 || external.EventID != alertPromotion || notice.EventID != alertPromotion ||
		external.TimelineFollowUp != nil || external.TimelineExpiresAt != nil || external.FollowUp.Tool != api.PostgresPromotionQueryIncidentTool ||
		external.FollowUp.Arguments != (api.PostgresPromotionQueryIncidentArguments{
			App: "checkout", Project: "shop", Environment: "production", Database: db, PromotionID: alertPromotion,
		}) || strings.Contains(string(payload), "private-query-id") || strings.Contains(string(payload), "execution_ms") {
		t.Fatalf("unexpected webhook payload %s, event %s: %v", payload, event, err)
	}
	delivery := state.AppWebhookDelivery{ID: notice.DeliveryID, WebhookID: webhookID, AppID: app, AccountID: account,
		Event: state.AppWebhookEventPostgresPromotionQueryRegression}
	hook := state.AppWebhook{ID: webhookID, AppID: app, AccountID: account, TargetURL: receiverURL}
	if ok, err := store.PostgresPromotionQueryAlertDeliveryAllowed(ctx, delivery, hook); !ok || err != nil {
		t.Fatalf("original receiver rejected: %v, %v", ok, err)
	}
	evidence, err = store.PostgresPromotionCaptureEvidence(ctx, env, org, time.Now().UTC())
	if err != nil || !evidence.WebhookReady || evidence.Delivery == nil || evidence.Delivery.Status != "no_retained_confirmation" {
		t.Fatalf("webhook evidence before its first success %+v: %v", evidence, err)
	}
	exec("UPDATE app_webhooks SET target_url = $2 WHERE id = $1", webhookID, receiverURL+"-changed")
	if ok, err := store.PostgresPromotionQueryAlertDeliveryAllowed(ctx, delivery, hook); ok || err != nil {
		t.Fatalf("changed receiver accepted: %v, %v", ok, err)
	}
	evidence, err = store.PostgresPromotionCaptureEvidence(ctx, env, org, time.Now().UTC())
	if err != nil || evidence.WebhookReady {
		t.Fatalf("changed receiver evidence %+v: %v", evidence, err)
	}

	exec("UPDATE app_webhooks SET target_url = $2 WHERE id = $1", webhookID, receiverURL)
	for _, status := range [][2]string{{"pending", "retrying"}, {"succeeded", "delivered"}, {"dead", "failed"}} {
		exec("UPDATE app_webhook_deliveries SET status = $2, attempt = 1 WHERE id = $1", notice.DeliveryID, status[0])
		assertPromotionQueryNotice(ctx, t, store, alertPromotion, org, status[1], "query_regression_detected")
		items, err := store.PostgresPromotionCaptureHistory(ctx, env.ID, org, []string{alertPromotion}, time.Now().UTC())
		item := items[alertPromotion]
		if err != nil || item.Status != "captured" || item.DecidedAt == nil || item.RegressionNotification == nil ||
			item.RegressionNotification.Status != status[1] || item.FollowUp == nil || *item.FollowUp != external.FollowUp {
			t.Fatalf("regression history %+v, error %v", item, err)
		}

		if status[0] == "succeeded" {
			exec("UPDATE app_webhook_deliveries SET delivered_at = now() WHERE id = $1", notice.DeliveryID)
			evidence, err = store.PostgresPromotionCaptureEvidence(ctx, env, org, time.Now().UTC())
			if err != nil || evidence.Delivery == nil || evidence.Delivery.Status != "confirmed" ||
				evidence.Delivery.PromotionID != alertPromotion || evidence.Delivery.DeliveryID != notice.DeliveryID {
				t.Fatalf("confirmed delivery evidence %+v: %v", evidence, err)
			}
		}
	}

	for _, scenario := range []struct {
		name, promotionID string
		timelineAvailable bool
	}{
		{"saved timeline survives delivery retry", "10000000-0000-4000-8000-000000000004", true},
		{"unavailable timeline keeps the incident notification", "10000000-0000-4000-8000-000000000005", false},
	} {
		t.Run(scenario.name, func(t *testing.T) {
			promotionID := scenario.promotionID
			exec(`INSERT INTO project_environment_promotions VALUES ($1, $2, $3, 'shop', 'production', now(),
				'running', 'verifying', NULL, $4, $5)`, promotionID, account, project, previous, active)
			t.Cleanup(func() { exec("DELETE FROM project_environment_promotions WHERE id = $1", promotionID) })
			exec(`UPDATE project_environment_promotions SET status = 'succeeded', verification_status = 'verified',
				completed_at = now() - interval '32 minutes' WHERE id = $1`, promotionID)
			job, err := store.ClaimPostgresPromotionCapture(ctx, lease)
			if err != nil || job == nil || job.PromotionID != promotionID {
				t.Fatalf("could not claim webhook capture %+v, %v", job, err)
			}
			impact := result
			impact.PromotionID = promotionID
			if !scenario.timelineAvailable {
				exec("ALTER TABLE project_postgres_promotion_capture_decisions RENAME TO hidden_capture_decisions")
			}
			err = store.FinishPostgresPromotionCapture(ctx, promotionID, lease, impact)
			if !scenario.timelineAvailable {
				exec("ALTER TABLE hidden_capture_decisions RENAME TO project_postgres_promotion_capture_decisions")
			}
			if err != nil {
				t.Fatal(err)
			}

			queuedAt := time.Now().UTC()
			if err := store.RelayPostgresPromotionQueryAlert(ctx, queuedAt); err != nil {
				t.Fatal(err)
			}
			notice := assertPromotionQueryNotice(ctx, t, store, promotionID, org, "queued", "query_regression_detected")
			t.Cleanup(func() { exec("DELETE FROM app_webhook_deliveries WHERE id = $1", notice.DeliveryID) })
			deliveries, err := store.ClaimDueAppWebhookDeliveries(ctx, 1, queuedAt)
			if err != nil || len(deliveries) != 1 || deliveries[0].ID != notice.DeliveryID {
				t.Fatalf("could not claim outbox delivery %+v, %v", deliveries, err)
			}
			delivery := deliveries[0]
			var event api.PostgresPromotionQueryRegressionPayload
			if err := json.Unmarshal(delivery.Payload, &event); err != nil || event.SchemaVersion != 1 ||
				event.EventID != promotionID || event.Organization != "acme" ||
				event.FollowUp.Tool != api.PostgresPromotionQueryIncidentTool || event.FollowUp.Arguments.PromotionID != promotionID ||
				strings.Contains(string(delivery.Payload), "private-query-id") || strings.Contains(string(delivery.Payload), "execution_ms") {
				t.Fatalf("unexpected regression event %s, %v", delivery.Payload, err)
			}
			if !scenario.timelineAvailable {
				if event.TimelineFollowUp != nil || event.TimelineExpiresAt != nil {
					t.Fatalf("unavailable snapshot advertised in %s", delivery.Payload)
				}
				return
			}
			if event.TimelineFollowUp == nil || event.TimelineFollowUp.Tool != api.PostgresPromotionTimelineTool ||
				event.TimelineFollowUp.Arguments != (api.PostgresPromotionTimelineArguments{
					Project: "shop", Environment: "production", PromotionID: promotionID, Saved: true, ByBinding: true,
				}) {
				t.Fatalf("unexpected saved timeline call in %s", delivery.Payload)
			}
			follow := event.TimelineFollowUp.Arguments
			saved, err := store.PostgresPromotionSavedTimeline(ctx, env, org, follow.PromotionID, follow.ByBinding, queuedAt)
			if err != nil || saved.DatabaseID != db || saved.TargetReleaseID != active || saved.Snapshot == nil ||
				saved.Snapshot.Status != "saved" || saved.Snapshot.ExpiresAt == nil ||
				event.TimelineExpiresAt == nil || !event.TimelineExpiresAt.Equal(*saved.Snapshot.ExpiresAt) {
				t.Fatalf("follow-up did not open the saved timeline: %+v, %v", saved, err)
			}

			retryAt := queuedAt.Add(time.Minute)
			if err := store.MarkAppWebhookDeliveryFailed(ctx, delivery.ID, 503, delivery.Attempt, delivery.NextAttemptAt, "receiver unavailable", retryAt); err != nil {
				t.Fatal(err)
			}
			exec("UPDATE project_postgres_promotion_captures SET saved_timeline = NULL WHERE promotion_id = $1", promotionID)
			retried, err := store.ClaimDueAppWebhookDeliveries(ctx, 1, retryAt)
			if err != nil || len(retried) != 1 || retried[0].ID != delivery.ID || retried[0].Attempt != delivery.Attempt+1 ||
				string(retried[0].Payload) != string(delivery.Payload) {
				t.Fatalf("retry changed the persisted delivery %+v, %v", retried, err)
			}
		})
	}

	if _, err := store.SetPostgresPromotionCapturePolicy(ctx, env, org, binding, &state.PostgresPromotionQueryAlertTarget{}); err != nil {
		t.Fatal(err)
	}
	if ok, err := store.PostgresPromotionQueryAlertDeliveryAllowed(ctx, delivery, hook); ok || err != nil {
		t.Fatalf("revoked receiver accepted: %v, %v", ok, err)
	}
	exec(`WITH copies AS (
		INSERT INTO project_environment_promotions (id, account_id, project_id, project_slug, to_environment,
			created_at, status, verification_status, completed_at, previous_target_release_set_id, target_release_set_id)
		SELECT gen_random_uuid(), account_id, project_id, project_slug, to_environment,
			now() - interval '40 minutes', 'succeeded', 'verified', now() - interval '31 minutes',
			previous_target_release_set_id, target_release_set_id
		FROM project_environment_promotions CROSS JOIN generate_series(1, 101)
		WHERE id = $1
		RETURNING id
	)
	INSERT INTO project_postgres_promotion_captures (promotion_id, environment_id, binding_id, app_id,
		database_id, org_id, database_account_id, provider_resource_id, previous_release_id, target_release_id,
		ready_at, next_attempt_at, expires_at, captured_at, result)
	SELECT copies.id, environment_id, binding_id, app_id, database_id, org_id, database_account_id,
		provider_resource_id, previous_release_id, target_release_id, ready_at, next_attempt_at, expires_at, captured_at, result
	FROM copies CROSS JOIN project_postgres_promotion_captures WHERE promotion_id = $1`, alertPromotion)
	now = time.Now().UTC()
	bounded, err := store.PostgresPromotionQueryAlertPreview(ctx, env, org, api.PostgresPromotionQueryAlertPreviewOptions{
		MinLatencyIncreasePercent: &percent,
	}, now.Add(-7*24*time.Hour), now)
	if err != nil || !bounded.Truncated || bounded.Counts.Evaluated != 100 || len(bounded.Items) != 100 ||
		bounded.BaselineSource != "defaults" || bounded.Baseline.MinLatencyIncreasePercent != 30 ||
		bounded.Items[0].CompletedAt.Before(bounded.Items[99].CompletedAt) {
		t.Fatalf("bounded default preview source=%s counts=%+v truncated=%v error=%v",
			bounded.BaselineSource, bounded.Counts, bounded.Truncated, err)
	}
	const upcoming = "00000000-0000-4000-8000-000000000015"
	exec(`INSERT INTO project_environment_promotions VALUES ($1, $2, $3, 'shop', 'production', now(),
		'running', 'verifying', NULL, $4, $5)`, upcoming, account, project, previous, active)
	exec(`UPDATE project_environment_promotions SET status = 'succeeded', verification_status = 'verified',
		completed_at = now() WHERE id = $1`, upcoming)
	history, err = store.PostgresPromotionCaptureHistory(ctx, env.ID, org, []string{upcoming}, time.Now().UTC())
	if item := history[upcoming]; err != nil || item.Status != "pending" || item.Code != "waiting_for_samples" ||
		item.RetryAt == nil || item.DecidedAt == nil || item.FollowUp != nil {
		t.Fatalf("pending history %+v, error %v", item, err)
	}

	for _, test := range []struct {
		id, code, status, verification string
		created                        time.Time
		before, after                  any
	}{
		{"16", "capture_enabled_after_promotion_started", "succeeded", "verified", time.Now().Add(-3 * time.Hour), previous, active},
		{"17", "release_graph_unavailable", "succeeded", "verified", time.Now(), nil, active},
		{"18", "release_unchanged", "succeeded", "verified", time.Now(), active, active},
		{"19", "promotion_failed", "failed", "pending", time.Now(), previous, active},
		{"20", "verification_failed", "failed", "failed", time.Now(), previous, active},
	} {
		promotionID := "00000000-0000-4000-8000-0000000000" + test.id
		exec(`INSERT INTO project_environment_promotions VALUES ($1, $2, $3, 'shop', 'production', $4,
			'running', 'verifying', NULL, $5, $6)`, promotionID, account, project, test.created, test.before, test.after)
		exec(`UPDATE project_environment_promotions SET status = $2, verification_status = $3,
			completed_at = now() WHERE id = $1`, promotionID, test.status, test.verification)
		items, err := store.PostgresPromotionCaptureHistory(ctx, env.ID, org, []string{promotionID}, time.Now().UTC())
		if item := items[promotionID]; err != nil || item.Status != "skipped" || item.Code != test.code ||
			item.DecidedAt == nil || item.DatabaseID != "" {
			t.Fatalf("skipped history %+v, want %s, error %v", item, test.code, err)
		}
	}

	if _, err := store.SetPostgresPromotionCapturePolicy(ctx, env, org, "", nil); err != nil {
		t.Fatal(err)
	}
	if _, err := store.PostgresPromotionQueryAlertPreview(ctx, env, org, api.PostgresPromotionQueryAlertPreviewOptions{
		MinLatencyIncreasePercent: &percent,
	}, now.Add(-7*24*time.Hour), now); !errors.Is(err, state.ErrPostgresPromotionCaptureBindingRequired) {
		t.Fatalf("preview without binding: %v", err)
	}

	const disabled = "00000000-0000-4000-8000-000000000021"
	exec(`INSERT INTO project_environment_promotions VALUES ($1, $2, $3, 'shop', 'production', now(),
		'running', 'verifying', NULL, $4, $5)`, disabled, account, project, previous, active)
	exec(`UPDATE project_environment_promotions SET status = 'succeeded', verification_status = 'verified',
		completed_at = now() WHERE id = $1`, disabled)
	history, err = store.PostgresPromotionCaptureHistory(ctx, env.ID, org, []string{disabled, upcoming}, time.Now().UTC())
	if err != nil || history[disabled].Status != "skipped" || history[disabled].Code != "capture_disabled" ||
		history[upcoming].Status != "pending" {
		t.Fatalf("history after disabling capture %+v, error %v", history, err)
	}
	history, err = store.PostgresPromotionCaptureHistory(ctx, env.ID, account, []string{disabled, upcoming}, time.Now().UTC())
	if err != nil || len(history) != 0 {
		t.Fatalf("foreign organization read history %+v, error %v", history, err)
	}

	if _, err := store.PostgresPromotionCapture(ctx, promotion, account); !errors.Is(err, state.ErrNotFound) {
		t.Fatalf("foreign owner read capture: %v", err)
	}
	exec("UPDATE project_postgres_promotion_captures SET expires_at = now() - interval '1 minute'")
	if _, err := store.PostgresPromotionCapture(ctx, promotion, org); !errors.Is(err, state.ErrNotFound) {
		t.Fatalf("expired capture was readable: %v", err)
	}
	if err := store.PrunePostgresPromotionCaptures(ctx); err != nil {
		t.Fatal(err)
	}
	history, err = store.PostgresPromotionCaptureHistory(ctx, env.ID, org, []string{alertPromotion, promotion}, time.Now().UTC().Add(31*24*time.Hour))
	if item := history[alertPromotion]; err != nil || item.Status != "expired" || item.Code != "capture_retention_expired" ||
		item.FollowUp != nil || item.RegressionNotification != nil || item.DatabaseID != "" ||
		history[promotion].Status != "not_recorded" {
		t.Fatalf("pruned history %+v, error %v", history, err)
	}

	var rows int
	if err := pool.QueryRow(ctx, "SELECT count(*) FROM project_postgres_promotion_captures").Scan(&rows); err != nil || rows != 0 {
		t.Fatalf("expired capture was not pruned: %d, %v", rows, err)
	}
}

func assertPromotionQueryNotice(ctx context.Context, t *testing.T, store *state.PgStore, promotion, org, status, code string) api.PostgresPromotionQueryNotification {
	t.Helper()
	capture, err := store.PostgresPromotionCapture(ctx, promotion, org)
	if err != nil {
		t.Fatal(err)
	}
	notice := capture.RegressionNotification
	if notice == nil || notice.Status != status || notice.Code != code {
		t.Fatalf("notification %+v, want %s (%s)", notice, status, code)
	}
	return *notice
}
