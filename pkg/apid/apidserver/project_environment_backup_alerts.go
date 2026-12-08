package apidserver

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/jackc/pgx/v5"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/apid/promotion"
	"github.com/onebox-faas/faas/pkg/platformflags"
	"github.com/onebox-faas/faas/pkg/state"
	"github.com/onebox-faas/faas/pkg/state/sqlc"
)

type environmentBackupAlertEmailDetails struct {
	forecasts    []api.ProjectEnvironmentBackupAlertForecast
	batchPreview *api.ProjectEnvironmentBackupBatchFollowUp
}

func (s *server) environmentBackupAlertEvaluator(email *environmentBackupAlertEmailDetails) state.ProjectEnvironmentBackupAlertEvaluator {
	return func(ctx context.Context, db sqlc.DBTX, target state.ProjectEnvironmentBackupAlertTarget, apps []state.App, graph bool) (state.ProjectEnvironmentBackupEvaluation, error) {
		return s.evaluateEnvironmentBackupAlert(ctx, db, target, apps, graph, email)
	}
}

func (s *server) evaluateEnvironmentBackupAlert(ctx context.Context, db sqlc.DBTX, target state.ProjectEnvironmentBackupAlertTarget,
	apps []state.App, graph bool, email *environmentBackupAlertEmailDetails) (state.ProjectEnvironmentBackupEvaluation, error) {
	monitored, recipient := s.environmentBackupAlertAudience(target)
	if !monitored {
		return state.ProjectEnvironmentBackupEvaluation{Status: api.BackupCoverageUnmonitored}, nil
	}

	workloads := make(map[string]state.App, len(apps))
	for _, app := range apps {
		workloads[app.Slug] = app
	}
	env := target.Environment
	age := time.Duration(env.PromotionBackupMaxAgeSeconds) * time.Second
	recoveryTarget := promotion.PostgresRecoveryTarget{
		AccountID: target.AccountID, OrganizationID: target.OrganizationID, OrganizationSlug: target.OrganizationSlug,
		ProjectID: env.ProjectID, Environment: env.Slug, Apps: workloads, ReleaseGraphMode: graph,
	}
	rows, err := promotion.ReadPostgresBackupChecks(ctx, db, s.managedPostgres, recoveryTarget, age)
	if err != nil {
		return state.ProjectEnvironmentBackupEvaluation{}, err
	}
	if len(rows) == 0 {
		return state.ProjectEnvironmentBackupEvaluation{Status: api.BackupCoverageNotApplicable}, nil
	}
	report := api.ProjectEnvironmentBackupCheckResponse{
		ProjectSlug: target.ProjectSlug, Environment: env.Slug, Status: "ready",
		InventoryComplete: true, MaxAgeSource: "policy", MaxAgeSeconds: age.Seconds(), Policy: projectEnvironmentBackupPolicy(env),
		EvaluatedAt: rows[0].BackupCheck.EvaluatedAt, Databases: rows,
	}
	for _, row := range rows {
		if !row.BackupCheck.Passed {
			report.Status = "blocked"
			break
		}
	}
	alert := report.BackupExpiryAlert(env.PromotionBackupWarnBeforeSeconds, target.OrganizationSlug)
	if email != nil && alert != nil && alert.Status == "warning" {
		// The savepoint keeps backup evidence available if schedule timing cannot be read.
		if tx, ok := db.(pgx.Tx); ok {
			warnBefore := time.Duration(env.PromotionBackupWarnBeforeSeconds) * time.Second
			options := environmentBackupReadOptions{
				forecastSchedule: true,
				canPlanRefresh: report.Ready() && len(alert.Databases) >= 2 &&
					s.postgresExports != nil && s.postgresBackupSchedules != nil && s.postgresBackupVerifications != nil,
			}
			err := pgx.BeginFunc(ctx, tx, func(snapshot pgx.Tx) error {
				return readEnvironmentBackupRefreshes(ctx, snapshot, recoveryTarget, &report, nil, age, warnBefore, options)
			})
			if err == nil {
				email.forecasts = environmentBackupAlertForecasts(report, alert)
				email.batchPreview = report.ProactiveBackupBatchPlanningAction(target.OrganizationSlug)
			}
		}
	}
	result := state.ProjectEnvironmentBackupEvaluation{Alert: alert, Status: api.BackupCoverageBlocked, RecipientEmail: recipient}
	if alert != nil && alert.Status == "expired" {
		result.Status = api.BackupCoverageExpired
		result.FreshUntil = &alert.Databases[0].FreshUntil
	} else if report.Ready() {
		result.Status = api.BackupCoverageHealthy
		if alert != nil {
			result.Status = api.BackupCoverageWarning
		}
		if deadline, _ := report.FreshnessDeadline(age); !deadline.IsZero() {
			result.FreshUntil = &deadline
		}
	}
	return result, nil
}

func (s *server) environmentBackupAlertAudience(target state.ProjectEnvironmentBackupAlertTarget) (bool, string) {
	subject := platformflags.Subject{}
	if target.OrganizationSlug != "" {
		subject.OrgID = target.OrganizationID
	}
	monitored := false
	for _, candidate := range target.Subjects {
		subject.AccountID, subject.Plan = candidate.AccountID, candidate.Plan
		if !s.nativePostgresOperationsEnabled(subject) {
			continue
		}
		monitored = true
		if candidate.OwnerEmail != "" {
			return true, candidate.OwnerEmail
		}
	}
	return monitored, ""
}

func (s *server) runEnvironmentBackupAlerts(ctx context.Context, store state.ProjectEnvironmentBackupAlertStore) {
	ticker := time.NewTicker(time.Minute)
	defer ticker.Stop()
	var pruneAfter time.Time
	for ctx.Err() == nil {
		s.sweepEnvironmentBackupAlerts(ctx, store, time.Now)
		if now := time.Now().UTC(); now.After(pruneAfter) && ctx.Err() == nil {
			pruneAfter = now.Add(time.Hour)
			pruneCtx, cancel := context.WithTimeout(ctx, 5*time.Second)
			if err := store.PruneProjectEnvironmentBackupAlerts(pruneCtx, now); err != nil && ctx.Err() == nil {
				s.log.Warn("project environment backup alert cleanup failed")
			}
			cancel()
		}
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
		}
	}
}

func (s *server) sweepEnvironmentBackupAlerts(ctx context.Context, store state.ProjectEnvironmentBackupAlertStore, clock func() time.Time) {
	now := clock().UTC()
	evaluate := s.environmentBackupAlertEvaluator(nil)
	for range 32 {
		evalCtx, cancel := context.WithTimeout(ctx, 5*time.Second)
		err := store.EvaluateProjectEnvironmentBackupAlert(evalCtx, now, evaluate)
		cancel()
		if ctx.Err() != nil {
			break
		}
		if errors.Is(err, state.ErrProjectEnvironmentBackupAlertCheckFailed) {
			s.log.Warn("project environment backup alert evaluation failed")
			continue
		}
		if errors.Is(err, state.ErrNotFound) {
			break
		}
		if err != nil {
			s.log.Warn("project environment backup alert evaluation failed")
			break
		}
	}
	if s.mailer == nil {
		return
	}
	for range 32 {
		claimCtx, cancel := context.WithTimeout(ctx, 5*time.Second)
		delivery, err := store.ClaimProjectEnvironmentBackupAlert(claimCtx, clock().UTC())
		cancel()
		if errors.Is(err, state.ErrNotFound) || ctx.Err() != nil {
			return
		}
		if err != nil {
			s.log.Warn("project environment backup alert claim failed")
			return
		}
		status := s.deliverEnvironmentBackupAlert(ctx, store, delivery, clock().UTC())
		settleCtx, cancel := context.WithTimeout(context.WithoutCancel(ctx), 5*time.Second)
		err = store.SettleProjectEnvironmentBackupAlert(settleCtx, delivery, status, clock().UTC())
		cancel()
		if err != nil {
			s.log.Warn("project environment backup alert settlement failed")
			return
		}
		if status == "failed" && ctx.Err() == nil {
			s.log.Warn("project environment backup alert email failed")
		}
	}
}

func (s *server) deliverEnvironmentBackupAlert(ctx context.Context, store state.ProjectEnvironmentBackupAlertStore,
	delivery state.ProjectEnvironmentBackupAlertDelivery, now time.Time) string {
	if delivery.Attempts > 6 || now.Sub(delivery.OpenedAt) >= 24*time.Hour {
		return "failed"
	}
	sendCtx, cancel := context.WithTimeout(ctx, 15*time.Second)
	defer cancel()
	var email environmentBackupAlertEmailDetails
	target, alert, err := store.ReadProjectEnvironmentBackupAlertDelivery(sendCtx, delivery, s.environmentBackupAlertEvaluator(&email))
	if errors.Is(err, state.ErrNotFound) {
		return "skipped"
	}
	if err == nil {
		err = s.sendEnvironmentBackupAlert(sendCtx, delivery.ID, target, alert, email)
	}
	if err == nil {
		return "sent"
	}
	if delivery.Attempts >= 6 {
		return "failed"
	}
	return "pending"
}

func (s *server) sendEnvironmentBackupAlert(ctx context.Context, alertID string, target state.ProjectEnvironmentBackupAlertTarget, alert *api.ProjectEnvironmentBackupAlert, email environmentBackupAlertEmailDetails) error {
	destination := target.ProjectSlug + "/" + target.Environment.Slug
	title := "PostgreSQL backup evidence is expiring"
	if alert.Status == "expired" {
		title = "PostgreSQL backup evidence expired"
	}
	var body strings.Builder
	_, _ = fmt.Fprintf(&body, "%s for %s.\n\nReason: %s\n", title, destination, alert.Code)
	for _, forecast := range email.forecasts {
		writeEnvironmentBackupEmailForecast(&body, forecast)
	}
	if preview := email.batchPreview; preview != nil && len(preview.CommandArgs) > 0 {
		_, _ = fmt.Fprintf(&body, "\nReview an early refresh batch for %d databases\n%s\n",
			preview.EligibleDatabaseCount, strings.Join(preview.CommandArgs, " "))
	}
	if alert.FollowUp != nil {
		_, _ = fmt.Fprintf(&body, "\nCheck the environment's current backup status\n%s\n",
			strings.Join(alert.FollowUp.CommandArgs, " "))
	}
	for _, database := range alert.Databases {
		_, _ = fmt.Fprintf(&body, "\nDatabase %s, archive %s\nFreshness deadline: %s\n", database.DatabaseID, database.ArchiveID, database.FreshUntil.Format(time.RFC3339Nano))
		for _, binding := range database.Bindings {
			_, _ = fmt.Fprintf(&body, "  %s / %s\n", binding.WorkloadSlug, binding.EnvironmentKey)
		}
		_, _ = fmt.Fprintf(&body, "\nReview in Gregale:\n%s\n", strings.Join(database.Action.CommandArgs, " "))
	}
	return s.sendPostgresRecoveryEmail(ctx, alertID, target.RecipientEmail, title+" for "+destination, body.String())
}

func writeEnvironmentBackupEmailForecast(body *strings.Builder, row api.ProjectEnvironmentBackupAlertForecast) {
	const utcTime = "2006-01-02 15:04:05 UTC"
	_, _ = fmt.Fprintf(body, "\n%s expires at %s.\n", row.DatabaseName, row.FreshUntil.UTC().Format(utcTime))
	forecast := row.Forecast
	if forecast.Status == "estimated" {
		outcome := "The replacement is estimated to finish before expiry."
		switch forecast.Reason {
		case api.BackupCompletionMayMiss:
			outcome = "The replacement may miss the freshness deadline."
		case api.BackupCompletionAfterExpiry:
			outcome = "The replacement is estimated to finish at or after expiry."
		}
		_, _ = fmt.Fprintf(body, "%s Estimated verification and cleanup completion %s to %s, based on %d comparable runs.\n",
			outcome, forecast.EarliestCompletionAt.UTC().Format(utcTime), forecast.LatestCompletionAt.UTC().Format(utcTime), forecast.SampleCount)
		return
	}
	switch forecast.Reason {
	case api.BackupCompletionManual:
		_, _ = fmt.Fprintln(body, "Completion forecast unknown. Verification needs to be run manually after delivery.")
	case api.BackupCompletionStartUnknown:
		_, _ = fmt.Fprintln(body, "Completion forecast unknown. The scheduled start is uncertain.")
	case api.BackupCompletionInsufficient:
		_, _ = fmt.Fprintf(body, "Completion forecast unknown. The estimate needs three comparable runs. The history contains %d.\n", forecast.SampleCount)
	default:
		_, _ = fmt.Fprintln(body, "Completion forecast unknown. Scheduled backup history is unavailable.")
	}
}
