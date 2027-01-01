package state

import (
	"context"
	"encoding/json"
	"fmt"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5/pgtype"
	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/state/sqlc"
)

// Mirrors of pkg/events values; pkg/state cannot import pkg/events.
const (
	wakeBootFailedKind = "wake.boot_failed"
	// vmmBootFailedReason is the only BootFailed reason the boot_failures
	// metric counts: the VM failed to start. record_runtime_failed is schedd
	// failing to publish runtime state, a platform cause.
	vmmBootFailedReason = "vmm_boot_failed"
)

// FailureAlertCounter counts the failures behind the boot_failures and
// job_failures alert metrics. It is optional so narrow test stores need not
// implement it; the evaluator degrades a rule on a store without it rather
// than reporting zero failures.
type FailureAlertCounter interface {
	// CountAppBootFailures counts the app's failed VM boots in [since,
	// until], leaving out mirror-mode boots of a candidate deployment.
	CountAppBootFailures(ctx context.Context, appID string, since, until time.Time) (int64, error)
	// CountAccountFailedJobRuns counts the account's job runs that finished
	// failed or dead-lettered in [since, until]; a non-empty jobName counts
	// only the account's jobs of that name (ADR-045 amendment 1).
	CountAccountFailedJobRuns(ctx context.Context, accountID, jobName string, since, until time.Time) (int64, error)
}

// CountAppBootFailures runs the sqlc CountAppBootFailures query.
func (s *PgStore) CountAppBootFailures(ctx context.Context, appID string, since, until time.Time) (int64, error) {
	n, err := sqlc.New().CountAppBootFailures(ctx, s.pool, sqlc.CountAppBootFailuresParams{
		AppID: appID,
		Since: pgtype.Timestamptz{Time: since, Valid: true},
		Until: pgtype.Timestamptz{Time: until, Valid: true},
	})
	if err != nil {
		return 0, fmt.Errorf("state: count app boot failures: %w", err)
	}
	return n, nil
}

// CountAccountFailedJobRuns runs the sqlc CountAccountFailedJobRuns query.
func (s *PgStore) CountAccountFailedJobRuns(ctx context.Context, accountID, jobName string, since, until time.Time) (int64, error) {
	var account pgtype.UUID
	if err := account.Scan(accountID); err != nil {
		return 0, fmt.Errorf("state: count account failed job runs: account id: %w", err)
	}
	n, err := sqlc.New().CountAccountFailedJobRuns(ctx, s.pool, sqlc.CountAccountFailedJobRunsParams{
		AccountID: account,
		JobName:   pgtype.Text{String: jobName, Valid: jobName != ""},
		Since:     pgtype.Timestamptz{Time: since, Valid: true},
		Until:     pgtype.Timestamptz{Time: until, Valid: true},
	})
	if err != nil {
		return 0, fmt.Errorf("state: count account failed job runs: %w", err)
	}
	return n, nil
}

// CountAppBootFailures is the in-memory equivalent of the PgStore query.
func (m *MemStore) CountAppBootFailures(_ context.Context, appID string, since, until time.Time) (int64, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	var n int64
	for _, e := range m.events {
		if e.Kind != wakeBootFailedKind || e.At.Before(since) || e.At.After(until) {
			continue
		}
		var data struct {
			AppID  string `json:"app_id"`
			Reason string `json:"reason"`
			Mirror *bool  `json:"mirror"`
		}
		if json.Unmarshal(e.Data, &data) == nil && data.AppID == appID && data.Reason == vmmBootFailedReason && data.Mirror == nil {
			n++
		}
	}
	return n, nil
}

// CountAccountFailedJobRuns is the in-memory equivalent of the PgStore query.
func (m *MemStore) CountAccountFailedJobRuns(_ context.Context, accountID, jobName string, since, until time.Time) (int64, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	var n int64
	for _, r := range m.jobRuns {
		if r.AccountID != accountID || r.FinishedAt == nil || r.FinishedAt.Before(since) || r.FinishedAt.After(until) {
			continue
		}
		if job := m.jobs[r.JobID]; jobName != "" && (job.Name != jobName || job.Status == "deleted") {
			continue
		}
		if r.AggregateStatus == "failed" || r.AggregateStatus == "dead_letter" {
			n++
		}
	}
	return n, nil
}

// validAlertFailureFilter mirrors alert_rules_job_name_chk and
// alert_rules_cron_id_chk (ADR-045 amendment 1): a job filter belongs only
// to job_failures, a cron filter only to an app's failed_invocations rule
// with failure source cron.
func validAlertFailureFilter(r AlertRule) bool {
	if r.JobName != "" && (r.Metric != AlertMetricJobFailures || len(r.JobName) > api.AlertJobNameMaxBytes) {
		return false
	}
	if r.CronID != "" {
		if _, err := uuid.Parse(r.CronID); err != nil {
			return false
		}
		cronFailures := r.Metric == AlertMetricFailedInvocs && r.FailureSource == AlertFailureCron
		if !cronFailures && r.Metric != AlertMetricCronMissedRuns || r.AppID == "" {
			return false
		}
	}
	agentMetric := api.IsAgentAlertMetric(string(r.Metric))
	if r.AgentName != "" && (!agentMetric || !api.ValidAlertAgentName(string(r.Metric), r.AgentName)) {
		return false // alert_rules_agent_name_chk
	}
	if api.IsAgentScoreAlertMetric(string(r.Metric)) {
		// alert_rules_agent_score_chk (ADR-20261222121500 amendment 8) and
		// alert_rules_agent_trace_chk.
		return (r.Action == "" || r.Action == AlertActionWebhook) && r.AppID != "" && r.EnvironmentID == "" &&
			(r.Comparison == AlertLt || r.Comparison == AlertLte) && r.Threshold >= 0 && r.Threshold <= 1 &&
			(r.AgentScoreName == "" || api.ValidAgentRunScoreName(r.AgentScoreName))
	}
	if r.AgentScoreName != "" {
		return false
	}
	// alert_rules_agent_metrics_chk (ADR-20261225110748) and
	// alert_rules_cron_missed_runs_chk (ADR-045 amendment 2).
	if agentMetric || r.Metric == AlertMetricCronMissedRuns {
		return (r.Action == "" || r.Action == AlertActionWebhook) && r.AppID != "" && r.EnvironmentID == "" &&
			(r.Comparison == AlertGt || r.Comparison == AlertGte)
	}
	return true
}
