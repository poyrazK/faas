package apidserver

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/apid/promotion"
	"github.com/onebox-faas/faas/pkg/platformflags"
	"github.com/onebox-faas/faas/pkg/state"
	"github.com/onebox-faas/faas/pkg/state/sqlc"
)

func (s *server) evaluateEnvironmentBackupAlert(ctx context.Context, db sqlc.DBTX, target state.ProjectEnvironmentBackupAlertTarget,
	apps []state.App, graph bool) (*api.ProjectEnvironmentBackupAlert, bool, error) {
	subject := platformflags.Subject{AccountID: target.OwnerID, Plan: target.OwnerPlan}
	if target.OrganizationSlug != "" {
		subject.OrgID = target.OrganizationID
	}
	if !s.nativePostgresOperationsEnabled(subject) {
		return nil, true, nil
	}

	workloads := make(map[string]state.App, len(apps))
	for _, app := range apps {
		workloads[app.Slug] = app
	}
	env := target.Environment
	rows, err := promotion.ReadPostgresBackupChecks(ctx, db, s.managedPostgres, promotion.PostgresRecoveryTarget{
		AccountID: target.AccountID, OrganizationID: target.OrganizationID, OrganizationSlug: target.OrganizationSlug,
		ProjectID: env.ProjectID, Environment: env.Slug, Apps: workloads, ReleaseGraphMode: graph,
	}, time.Duration(env.PromotionBackupMaxAgeSeconds)*time.Second)
	if err != nil {
		return nil, false, err
	}
	if len(rows) == 0 {
		return nil, true, nil
	}
	report := api.ProjectEnvironmentBackupCheckResponse{
		InventoryComplete: true, MaxAgeSource: "policy", Policy: projectEnvironmentBackupPolicy(env),
		EvaluatedAt: rows[0].BackupCheck.EvaluatedAt, Databases: rows,
	}
	ready := true
	for _, row := range rows {
		ready = ready && row.BackupCheck.Passed
	}
	return report.BackupExpiryAlert(env.PromotionBackupWarnBeforeSeconds, target.OrganizationSlug), ready, nil
}

func (s *server) sweepEnvironmentBackupAlerts(ctx context.Context, store state.ProjectEnvironmentBackupAlertStore, clock func() time.Time) {
	now := clock().UTC()
	for range 32 {
		evalCtx, cancel := context.WithTimeout(ctx, 5*time.Second)
		err := store.EvaluateProjectEnvironmentBackupAlert(evalCtx, now, s.evaluateEnvironmentBackupAlert)
		cancel()
		if errors.Is(err, state.ErrNotFound) || ctx.Err() != nil {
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
	target, alert, err := store.ReadProjectEnvironmentBackupAlertDelivery(sendCtx, delivery, s.evaluateEnvironmentBackupAlert)
	if errors.Is(err, state.ErrNotFound) {
		return "skipped"
	}
	if err == nil {
		err = s.sendEnvironmentBackupAlert(sendCtx, delivery.ID, target, alert)
	}
	if err == nil {
		return "sent"
	}
	if delivery.Attempts >= 6 {
		return "failed"
	}
	return "pending"
}

func (s *server) sendEnvironmentBackupAlert(ctx context.Context, alertID string, target state.ProjectEnvironmentBackupAlertTarget, alert *api.ProjectEnvironmentBackupAlert) error {
	destination := target.ProjectSlug + "/" + target.Environment.Slug
	title := "PostgreSQL backup evidence is expiring"
	if alert.Status == "expired" {
		title = "PostgreSQL backup evidence expired"
	}
	var body strings.Builder
	_, _ = fmt.Fprintf(&body, "%s for %s.\n\nReason: %s\n", title, destination, alert.Code)
	for _, database := range alert.Databases {
		_, _ = fmt.Fprintf(&body, "\nDatabase %s, archive %s\nFreshness deadline: %s\n", database.DatabaseID, database.ArchiveID, database.FreshUntil.Format(time.RFC3339Nano))
		for _, binding := range database.Bindings {
			_, _ = fmt.Fprintf(&body, "  %s / %s\n", binding.WorkloadSlug, binding.EnvironmentKey)
		}
		_, _ = fmt.Fprintf(&body, "\nReview in Gregale:\n%s\n", strings.Join(database.Action.CommandArgs, " "))
	}
	return s.sendPostgresRecoveryEmail(ctx, alertID, target.OwnerEmail, title+" for "+destination, body.String())
}
