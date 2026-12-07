package main

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/onebox-faas/faas/internal/promotionstatus"
	"github.com/onebox-faas/faas/pkg/api"
)

// projectEnvironmentPromotionPollInterval is a package variable so command
// tests can exercise a transition without sleeping for several seconds.
var projectEnvironmentPromotionPollInterval = 2 * time.Second

type projectEnvironmentPromotionWaitReceipt struct {
	projectEnvironmentPromotionPostgres
	Promotion     api.ProjectEnvironmentPromotionStatusResponse `json:"promotion"`
	Succeeded     bool                                          `json:"succeeded"`
	TimedOut      bool                                          `json:"timed_out,omitempty"`
	ResumeCommand string                                        `json:"resume_command,omitempty"`
	NextAction    string                                        `json:"next_action,omitempty"`
}

func waitForProjectEnvironmentPromotion(ctx context.Context, client *Client, projectSlug, targetEnvironment, promotionID string, timeout time.Duration, initial api.ProjectEnvironmentPromotionStatusResponse, onProgress func(api.ProjectEnvironmentPromotionStatusResponse)) (api.ProjectEnvironmentPromotionStatusResponse, bool, error) {
	waitCtx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()

	state := initial
	for {
		current, err := client.GetProjectEnvironmentPromotionStatus(waitCtx, projectSlug, targetEnvironment, promotionID)
		if err != nil {
			if errors.Is(waitCtx.Err(), context.DeadlineExceeded) {
				return state, true, nil
			}
			return state, false, err
		}
		state = current
		if onProgress != nil {
			onProgress(state)
		}
		if projectEnvironmentPromotionTerminal(state.Status) {
			return state, false, nil
		}

		timer := time.NewTimer(projectEnvironmentPromotionPollInterval)
		select {
		case <-waitCtx.Done():
			if !timer.Stop() {
				select {
				case <-timer.C:
				default:
				}
			}
			if errors.Is(waitCtx.Err(), context.DeadlineExceeded) {
				return state, true, nil
			}
			return state, false, waitCtx.Err()
		case <-timer.C:
		}
	}
}

func projectEnvironmentPromotionTerminal(status string) bool {
	return status == "succeeded" || status == "failed"
}

func projectEnvironmentPromotionProgressKey(status api.ProjectEnvironmentPromotionStatusResponse) string {
	var b strings.Builder
	b.WriteString(status.Status)
	b.WriteByte('|')
	b.WriteString(status.VerificationStatus)
	if status.Health != nil {
		_, _ = fmt.Fprintf(&b, "|%s:%d:%s", status.Health.Phase, status.Health.Generation, status.Health.Verdict)
	}
	if receipt := status.SchemaReceipt; receipt != nil && receipt.Dispatch != nil {
		b.WriteByte('|')
		b.WriteString(receipt.Dispatch.Verdict.Code)
	}
	if receipt := status.WriterReceipt; receipt != nil && receipt.Dispatch != nil {
		b.WriteByte('|')
		b.WriteString(receipt.Dispatch.Verdict.Code)
	}
	for _, workload := range status.Workloads {
		b.WriteByte('|')
		b.WriteString(workload.WorkloadSlug)
		b.WriteByte('=')
		b.WriteString(workload.Status)
		b.WriteByte('/')
		b.WriteString(workload.VerificationStatus)
	}
	return b.String()
}

func renderProjectEnvironmentPromotionProgress(status api.ProjectEnvironmentPromotionStatusResponse) {
	if h := status.Health; h != nil {
		postgres := promotionPostgresFollowUp(status)
		if renderPromotionAdmission(h, postgres) {
			if receipt := status.SchemaReceipt; receipt != nil && receipt.Dispatch != nil {
				renderPromotionSchemaObservation(osStdout, "at queued dispatch", *receipt.Dispatch, postgres.PostgresSchema == nil)
			}
			if receipt := status.WriterReceipt; receipt != nil && receipt.Dispatch != nil {
				renderPromotionWriterObservation("at queued dispatch", *receipt.Dispatch)
			}
			if status.Status == "running" {
				renderPromotionGateFollowUp(osStdout, postgres.next())
			}
			renderPromotionControl(status)
			return
		}
		PrintProgress(osStdout, "promotion %s: %s (destination health: %s, %s, %d healthy rounds)", status.PromotionID, status.Status, h.Phase, h.Verdict, h.HealthyRounds)
		renderPromotionWorker(h.Worker, h.WorkerHealth)
		for _, progress := range h.Workers {
			renderPromotionWorker(progress.Worker, progress.Health)
		}
		renderPromotionControl(status)
		if h.Migration != nil {
			PrintProgress(osStdout, "  migration %s: %s (task %s)", h.Migration.Slug, h.Migration.Status, h.Migration.TaskID)
		}
		return
	}
	PrintProgress(osStdout, "Promotion %s: %s", status.PromotionID, status.Status)
	if status.VerificationStatus != "" {
		PrintProgress(osStdout, "  verification: %s", status.VerificationStatus)
	}
}

func renderProjectEnvironmentPromotionWait(status api.ProjectEnvironmentPromotionStatusResponse, timedOut bool, timeout time.Duration) int {
	postgres := promotionPostgresFollowUp(status)
	next := postgres.next()
	review := next != nil && next.NextAction == promotionstatus.ReviewNewPlan
	receipt := projectEnvironmentPromotionWaitReceipt{
		projectEnvironmentPromotionPostgres: postgres,
		Promotion:                           status,
		Succeeded:                           status.Status == "succeeded",
		TimedOut:                            timedOut,
	}
	if review {
		receipt.NextAction = next.NextStep
	} else if timedOut {
		receipt.ResumeCommand = promotionFollowUpCommandLine(projectEnvironmentPromotionStatusArgs(status))
		receipt.NextAction = receipt.ResumeCommand
	} else if status.Status == "failed" {
		receipt.NextAction = promotionFollowUpCommandLine(projectEnvironmentPromotionStatusArgs(status))
		if schema := status.SchemaReceipt; postgres.PostgresSchema == nil && schema != nil && schema.Dispatch != nil && schema.Dispatch.Verdict.RequiresReview() {
			receipt.NextAction = schema.Dispatch.Verdict.NextStep
		}
		if prior := status.WriterReceipt; postgres.PostgresWriter == nil && prior != nil && prior.Dispatch != nil && prior.Dispatch.Verdict.Status != "passed" {
			receipt.NextAction = prior.Dispatch.Verdict.NextStep
		}
	}

	if jsonOutput {
		if code := jsonOut(writeJSON(receipt)); code != 0 {
			return code
		}
		if timedOut {
			return 3
		}
		if !receipt.Succeeded {
			return 1
		}
		return 0
	}

	if timedOut {
		if next != nil {
			PrintWarn(osStderr, "stopped waiting for promotion %s after %s", status.PromotionID, timeout)
			renderPromotionGateFollowUp(osStderr, next)
		} else {
			PrintWarn(osStderr, "promotion %s did not finish after %s; the server continues processing; resume with: %s", status.PromotionID, timeout, receipt.ResumeCommand)
			PrintProgress(osStderr, "next: %s", receipt.NextAction)
		}
		return 3
	}
	renderProjectEnvironmentPromotionStatus(status, postgres)
	if !receipt.Succeeded {
		if review {
			renderPromotionGateFollowUp(osStderr, next)
		} else {
			PrintProgress(osStderr, "next: %s", receipt.NextAction)
		}
		return 1
	}
	return 0
}

func renderProjectEnvironmentPromotionStatus(status api.ProjectEnvironmentPromotionStatusResponse, postgres projectEnvironmentPromotionPostgres) {
	_, _ = fmt.Fprintf(osStdout, "Promotion %s: %s -> %s (%s)\n", status.PromotionID, status.FromEnvironment, status.ToEnvironment, status.Status)
	if capture := status.PostgresQueryCapture; capture != nil {
		_, _ = fmt.Fprintf(osStdout, "  PostgreSQL query capture for %s: %s\n", capture.DatabaseID, capture.Status)
		if capture.CapturedAt == nil {
			_, _ = fmt.Fprintf(osStdout, "    Follow-up window ends %s\n", capture.ReadyAt.Format(time.RFC3339))
		} else if impact := capture.Result; impact != nil {
			_, _ = fmt.Fprintf(osStdout, "    Captured %s (%s)\n", capture.CapturedAt.Format(time.RFC3339), impact.Code)
			if comparison := impact.Comparison; comparison != nil {
				_, _ = fmt.Fprintf(osStdout, "    Coverage %.0f%% before, %.0f%% after\n", comparison.Before.CoveragePercent, comparison.After.CoveragePercent)
				for _, query := range comparison.Queries[:min(3, len(comparison.Queries))] {
					if query.Before != nil && query.After != nil && query.After.ExecutionMSPerMinute > query.Before.ExecutionMSPerMinute {
						_, _ = fmt.Fprintf(osStdout, "    Query %s added %.1f ms/min\n", query.QueryID, query.After.ExecutionMSPerMinute-query.Before.ExecutionMSPerMinute)
					}
				}
			}
		}
		renderPostgresPromotionQueryNotification(osStdout, capture.RegressionNotification)
	}
	if receipt := status.SchemaReceipt; receipt != nil {
		renderPromotionSchemaObservation(osStdout, "at admission", receipt.Admission, postgres.PostgresSchema == nil)
		if receipt.Dispatch != nil {
			renderPromotionSchemaObservation(osStdout, "at queued dispatch", *receipt.Dispatch, postgres.PostgresSchema == nil)
		}
	}
	if receipt := status.WriterReceipt; receipt != nil {
		renderPromotionWriterObservation("at admission", receipt.Admission)
		if receipt.Dispatch != nil {
			renderPromotionWriterObservation("at queued dispatch", *receipt.Dispatch)
		}
	}
	if receipt := status.BackupReceipt; receipt != nil && receipt.Valid() {
		_, _ = fmt.Fprintf(osStdout, "  backup evidence at admission: %s (policy revision %d, capture limit %s, evaluated %s)\n",
			receipt.Status, receipt.Policy.Revision, time.Duration(receipt.Policy.MaxAgeSeconds)*time.Second, receipt.EvaluatedAt.UTC().Format(time.RFC3339))
		for _, row := range receipt.Databases {
			run := row.Verification
			_, _ = fmt.Fprintf(osStdout, "    %s archive %s (captured %s, verified %s, run %s)\n",
				run.DatabaseID, run.ArchiveID, run.CapturedAt.UTC().Format(time.RFC3339), run.CheckedAt.UTC().Format(time.RFC3339), run.RunID)
			for _, binding := range row.Bindings {
				_, _ = fmt.Fprintf(osStdout, "      %s / %s\n", binding.WorkloadSlug, binding.EnvironmentKey)
			}
			if row.Action != nil {
				_, _ = fmt.Fprintf(osStdout, "      %s\n", strings.Join(row.Action.CommandArgs, " "))
			}
		}
		if followUp := postgres.BackupCheckFollowUp; followUp != nil {
			_, _ = fmt.Fprintln(osStdout, "    Check readiness under the destination's current backup policy")
			_, _ = fmt.Fprintln(osStdout, "      "+promotionFollowUpCommandLine(followUp.CommandArgs))
		}
	}
	promotionError, verificationError := status.Error, status.VerificationError
	if h := status.Health; h != nil {
		if !renderPromotionAdmission(h, postgres) {
			_, _ = fmt.Fprintf(osStdout, "  destination health: %s (%s, %d consecutive healthy rounds)\n", h.Phase, h.Verdict, h.HealthyRounds)
			_, _ = fmt.Fprintf(osStdout, "  health generation: %d; deadline: %s\n", h.Generation, h.Deadline.UTC().Format(time.RFC3339))
			if h.Migration != nil {
				renderPromotionMigration(h.Migration)
			}
		}
		renderPromotionControl(status)
		if h.Recovery != nil {
			renderPromotionRecovery(h.Recovery)
		}
		message := h.Message
		if next := postgres.next(); next != nil && h.Admission != nil && h.Admission.StartedAt == nil {
			switch {
			case h.Phase == "queued" && (next.ObservedDispatchBlocker || next.NextAction == promotionstatus.ReviewNewPlan):
				// The admission summary already describes the recorded blocker.
				message = ""
			case h.Admission.Reason == "queue_timeout" && next.ObservedDispatchBlocker:
				message = "The queue wait deadline elapsed before workload preparation."
				if promotionError == h.Message {
					promotionError = ""
				}
				if verificationError == h.Message {
					verificationError = ""
				}
			}
		}
		if message != "" {
			_, _ = fmt.Fprintf(osStdout, "  health: %s\n", message)
		}
	}
	if status.SyncConfig {
		label := "synced"
		if status.Health != nil && (status.ReleaseGraph == nil || status.ReleaseGraph.TargetReleaseSetID == "") {
			label = "sync requested"
		}
		if status.RollbackStatus == "rolled_back" {
			label = "restored"
		}
		_, _ = fmt.Fprintf(osStdout, "  non-secret configuration: %s\n", label)
	}
	if promotionError != "" {
		_, _ = fmt.Fprintf(osStdout, "  error: %s\n", promotionError)
	}
	if status.RollbackStatus != "" {
		_, _ = fmt.Fprintf(osStdout, "  rollback: %s\n", status.RollbackStatus)
	}
	if status.VerificationStatus != "" {
		line := "  verification: " + status.VerificationStatus
		if verificationError != "" {
			line += " — " + verificationError
		}
		_, _ = fmt.Fprintln(osStdout, line)
	}
	for _, workload := range status.Workloads {
		line := fmt.Sprintf("  %-20s %s", workload.WorkloadSlug, workload.Status)
		if workload.VerificationStatus != "" {
			line += " (verification: " + workload.VerificationStatus + ")"
		}
		if workload.Error != "" {
			line += " — " + workload.Error
		}
		_, _ = fmt.Fprintln(osStdout, line)
	}
}

func renderPromotionMigrationPolicy(m *api.ProjectPromotionMigrationPolicy) {
	_, _ = fmt.Fprintf(osStdout, "Destination migration: %s (command %s, backward-compatible). Database changes remain after code/config rollback.\n", m.Slug, m.CommandHash)
}

func renderPromotionMigration(m *api.ProjectReleaseCommand) {
	_, _ = fmt.Fprintf(osStdout, "  destination migration: %s (%s), task %s\n", m.Slug, m.Status, m.TaskID)
	if m.ExitCode != nil {
		_, _ = fmt.Fprintf(osStdout, "  migration exit: %d\n", *m.ExitCode)
	}
	if m.Status == "uncertain" {
		_, _ = fmt.Fprintln(osStdout, "  inspect the task and database before retrying; the command will not be replayed automatically")
	}
	_, _ = fmt.Fprintln(osStdout, "  database changes remain after code/config rollback")
}

func renderPromotionControl(status api.ProjectEnvironmentPromotionStatusResponse) {
	h := status.Health
	if h == nil {
		return
	}
	if h.Control != nil {
		_, _ = fmt.Fprintf(osStdout, "  operator %s: %s (request %s)\n", h.Control.Action, h.Control.Status, h.Control.Request.RequestID)
	}
	if actions := api.ProjectPromotionControlActions(h); len(actions) > 0 {
		_, _ = fmt.Fprintf(osStdout, "  next: gregale projects environments %s %s %s --to %s --generation %d\n", actions[0], status.ProjectSlug, status.PromotionID, status.ToEnvironment, h.Generation)
	}
}

func renderPromotionAdmission(h *api.ProjectPromotionHealth, postgres projectEnvironmentPromotionPostgres) bool {
	a := h.Admission
	if a == nil || a.StartedAt != nil {
		return false
	}
	label := "waiting for capacity (" + a.Reason + ")"
	next := postgres.next()
	switch {
	case h.Phase != "queued":
		label = h.Phase + " before starting (" + a.Reason + ")"
	case next != nil && next.NextAction == promotionstatus.ReviewNewPlan:
		label = "PostgreSQL " + postgres.PostgresNextGate + " review required"
	case next != nil && next.ObservedDispatchBlocker:
		label = "waiting for PostgreSQL " + postgres.PostgresNextGate + " evidence"
	}
	_, _ = fmt.Fprintf(osStdout, "  promotion admission: %s; wait deadline: %s; generation: %d\n", label, a.WaitDeadline.UTC().Format(time.RFC3339), h.Generation)
	return true
}

func renderPromotionWriterObservation(stage string, check api.ProjectPromotionPostgresWriterObservation) {
	_, _ = fmt.Fprintf(osStdout, "PostgreSQL writer evidence %s (%s)\n", stage, check.CheckedAt.UTC().Format(time.RFC3339))
	renderPromotionPostgresWriter(&check.Verdict)
}
