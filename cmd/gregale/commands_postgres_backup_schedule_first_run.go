package main

import (
	"context"
	"fmt"
	"net/http"
	"strings"
	"time"

	"github.com/onebox-faas/faas/pkg/api"
)

func checkPostgresBackupScheduleFirstRun(ctx context.Context, client *api.Client, project, planID, database string, requireHeadroom, wait bool, timeout time.Duration) int {
	if wait {
		var cancel context.CancelFunc
		ctx, cancel = context.WithTimeout(ctx, timeout)
		defer cancel()
	}
	status, err := client.GetProjectBackupScheduleFirstRun(ctx, project, planID, database)
	if err != nil {
		return printErr("Could not read the reviewed PostgreSQL schedule's first run", err)
	}
	if wait && !status.Done() {
		status, err = waitForPostgresBackupScheduleFirstRun(ctx, client, project, planID, database, status, 3*time.Second)
	}
	if jsonOutput {
		if exit := jsonOut(writeJSON(status)); exit != 0 {
			return exit
		}
	} else {
		renderPostgresBackupScheduleFirstRun(status)
		if requireHeadroom {
			_, _ = fmt.Fprintf(osStdout, "Headroom gate\t%s\n", status.HeadroomGate)
		}
	}
	if err != nil {
		if ctx.Err() == context.DeadlineExceeded {
			return printErr("PostgreSQL backup wait timed out", &APIError{Problem: api.Problem{
				Status: http.StatusRequestTimeout,
				Code:   "backup_schedule_first_run_wait_timeout",
				Title:  "PostgreSQL backup wait timed out",
				Detail: "The latest first-run status was still pending when the wait ended.",
				Hint:   "Run the same check again to read the latest status or resume waiting.",
			}})
		}
		return printErr("Stopped waiting for the reviewed PostgreSQL schedule's first run", err)
	}
	if requireHeadroom && status.HeadroomGate != api.BackupScheduleHeadroomPassed {
		return 1
	}
	return 0
}

func waitForPostgresBackupScheduleFirstRun(ctx context.Context, client *api.Client, project, planID, database string, status api.ProjectBackupScheduleFirstRun, interval time.Duration) (api.ProjectBackupScheduleFirstRun, error) {
	ticker := time.NewTicker(interval)
	defer ticker.Stop()
	for !status.Done() {
		select {
		case <-ctx.Done():
			return status, ctx.Err()
		case <-ticker.C:
		}
		next, err := client.GetProjectBackupScheduleFirstRun(ctx, project, planID, database)
		if err != nil {
			return status, err
		}
		status = next
	}
	return status, nil
}

func renderPostgresBackupScheduleFirstRun(status api.ProjectBackupScheduleFirstRun) {
	_, _ = fmt.Fprintf(osStdout, "Plan\t%s\nFirst backup\t%s\n", status.PlanID, status.Status)
	if notification := status.Notification; notification != nil {
		_, _ = fmt.Fprintf(osStdout, "First-run email\t%s\n", notification.Status)
	}
	if delivery := status.WebhookDelivery; delivery != nil {
		_, _ = fmt.Fprintf(osStdout, "First-run webhook\t%s\n", delivery.Status)
		if delivery.DeliveryID != "" {
			_, _ = fmt.Fprintf(osStdout, "Webhook delivery ID\t%s\n", delivery.DeliveryID)
		}
	}
	if delivery := status.OverdueWebhookDelivery; delivery != nil {
		_, _ = fmt.Fprintf(osStdout, "First-run overdue webhook\t%s\n", delivery.Status)
		if delivery.DeliveryID != "" {
			_, _ = fmt.Fprintf(osStdout, "Overdue webhook delivery ID\t%s\nOverdue webhook attempts\t%d\n", delivery.DeliveryID, delivery.Attempt)
		}
	}
	for _, event := range []struct {
		label string
		at    *time.Time
	}{
		{"Scheduled", status.ScheduledAt}, {"Started", status.StartedAt}, {"Delivered", status.DeliveredAt}, {"Completed", status.CompletedAt},
	} {
		if event.at != nil {
			_, _ = fmt.Fprintf(osStdout, "%s\t%s\n", event.label, event.at.UTC().Format(time.RFC3339))
		}
	}
	if status.ErrorCode != "" {
		_, _ = fmt.Fprintf(osStdout, "Detail\t%s\n", status.ErrorCode)
	}
	if status.PendingDiagnostics != nil {
		renderPostgresBackupPendingDiagnostics(status.PendingDiagnostics, "")
	}
	renderPostgresBackupScheduleRecoveryReceipt(status.Recovery, "")
	if next := status.RecoveryNextStep; next != nil {
		_, _ = fmt.Fprintf(osStdout, "Next step\t%s\n", strings.Join(next.CommandArgs, " "))
	} else if next := status.FollowUp; next != nil {
		_, _ = fmt.Fprintf(osStdout, "Next step\t%s\n", strings.Join(next.CommandArgs, " "))
	}
	_, _ = fmt.Fprintf(osStdout, "Required headroom\t%ds\n", status.MinimumHeadroomSeconds)
	_, _ = fmt.Fprintln(osStdout, "\nEnvironment\tReviewed deadline (UTC)\tProjected headroom\tActual headroom")
	for _, environment := range status.Environments {
		deadline, projected, actual := "unknown", "unknown", "pending"
		if environment.FreshUntil != nil {
			deadline = environment.FreshUntil.UTC().Format(time.RFC3339)
		}
		if environment.ProjectedHeadroomSeconds != nil {
			projected = fmt.Sprintf("%.1f min", *environment.ProjectedHeadroomSeconds/60)
		}
		if environment.ActualHeadroomSeconds != nil {
			actual = fmt.Sprintf("%.1f min", *environment.ActualHeadroomSeconds/60)
		} else if status.Done() {
			actual = "unavailable"
		}
		_, _ = fmt.Fprintf(osStdout, "%s\t%s\t%s\t%s\n", environment.Environment, deadline, projected, actual)
		if environment.EnvironmentID == status.LimitingEnvironmentID && status.MinimumActualHeadroomSeconds != nil {
			_, _ = fmt.Fprintf(osStdout, "Limiting environment\t%s (%.1f min)\n", environment.Environment, *status.MinimumActualHeadroomSeconds/60)
		}
	}
}

func renderPostgresBackupScheduleRecoveryReceipt(receipt *api.BackupScheduleRecoveryReceipt, indent string) {
	if receipt == nil {
		return
	}
	_, _ = fmt.Fprintf(osStdout, "%sRecovery\t%s", indent, receipt.Status)
	if receipt.OperationID != "" {
		_, _ = fmt.Fprintf(osStdout, " (%s)", receipt.OperationID)
	}
	_, _ = fmt.Fprintln(osStdout)
	if receipt.ErrorCode != "" {
		_, _ = fmt.Fprintf(osStdout, "%sRecovery error\t%s\n", indent, receipt.ErrorCode)
	}
}

func renderPostgresBackupPendingDiagnostics(diagnostic *api.BackupSchedulePendingDiagnostics, indent string) {
	_, _ = fmt.Fprintf(osStdout, "%sPending reason\t%s\n%sObserved at\t%s\n",
		indent, diagnostic.ReasonCode.Message(), indent, diagnostic.ObservedAt.UTC().Format(time.RFC3339Nano))
	if diagnostic.PhaseSince != nil && diagnostic.PhaseAgeSeconds != nil {
		_, _ = fmt.Fprintf(osStdout, "%sPhase since\t%s\n%sTime in phase\t%ds\n",
			indent, diagnostic.PhaseSince.UTC().Format(time.RFC3339Nano), indent, *diagnostic.PhaseAgeSeconds)
	}
	if progress := diagnostic.LastProgressAt; progress != nil {
		_, _ = fmt.Fprintf(osStdout, "%sLast progress\t%s (%s)\n",
			indent, progress.UTC().Format(time.RFC3339Nano), strings.ReplaceAll(diagnostic.LastProgressCode, "_", " "))
	}
	if retry := diagnostic.NextRetryAt; retry != nil {
		_, _ = fmt.Fprintf(osStdout, "%sNext retry\t%s\n", indent, retry.UTC().Format(time.RFC3339Nano))
	}
	if action := diagnostic.FollowUp; action != nil {
		_, _ = fmt.Fprintf(osStdout, "%sNext check\t%s\n", indent, strings.Join(action.CommandArgs, " "))
	}
}
