package main

import (
	"context"
	"fmt"
	"os"
	"os/signal"
	"time"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/promotionrollback"
)

func cmdRollbackFromEvidence(slug, promotion, incident, comparison, lastPassing, reason string, yes bool, timeout, interval time.Duration) int {
	client, err := authedClient()
	if err != nil {
		return printErr("Not logged in", err)
	}
	signalCtx, stop := signal.NotifyContext(context.Background(), os.Interrupt)
	defer stop()
	ctx, cancel := context.WithTimeout(signalCtx, timeout)
	defer cancel()
	var selection promotionrollback.Selection
	if comparison != "" {
		selection, err = promotionrollback.ResolveComparison(ctx, client, slug, comparison, reason)
	} else if lastPassing != "" {
		selection, err = promotionrollback.ResolveLastPassing(ctx, client, slug, promotion, lastPassing, reason)
	} else if incident != "" {
		selection, err = promotionrollback.ResolveIncident(ctx, client, slug, incident, reason)
	} else {
		selection, err = promotionrollback.Resolve(ctx, client, slug, promotion, reason)
	}
	if err != nil {
		return checkedRollbackCLIError(signalCtx, "Read rollback evidence failed", err)
	}
	attempt := selection.AttemptID()
	operation, err := selection.Read(ctx, client, attempt)
	if err != nil {
		return checkedRollbackCLIError(signalCtx, "Read rollback failed", err)
	}
	if operation.ID == "" {
		if selection.RestoreLastPassing {
			passing, err := selection.ReviewLastPassing(ctx, client)
			if err != nil {
				return checkedRollbackCLIError(signalCtx, "Rollback evidence changed", err)
			}
			_, _ = fmt.Fprintf(osStderr, "Last passing GET %s · HTTP %d from %s · %s\n", selection.Path, passing.HTTPStatus, passing.DeploymentID, passing.CheckedAt.Format(time.RFC3339))
		}
		checks, err := selection.Review(ctx, client)
		if err != nil {
			return checkedRollbackCLIError(signalCtx, "Rollback preflight blocked", err)
		}
		if selection.IncidentID != "" {
			_, _ = fmt.Fprintf(osStderr, "Incident %s\n", selection.IncidentID)
		}
		if selection.ComparisonID != "" {
			_, _ = fmt.Fprintf(osStderr, "Comparison %s\n", selection.ComparisonID)
		}
		if selection.Path != "" {
			_, _ = fmt.Fprintf(osStderr, "Verify GET %s after rollback\n", selection.Path)
		}
		_, _ = fmt.Fprintf(osStderr, "Restore %s\nReplace serving release %s\nRollback preflight passed.\n", selection.TargetID, selection.CurrentID)
		for _, finding := range checks {
			_, _ = fmt.Fprintf(osStderr, "  %s: %s\n", finding.Code, finding.Message)
		}
		if !yes {
			if code := confirmYesNo("Restore this production release and verify its response?", "--yes", "reviewed rollback"); code != 0 {
				return code
			}
		}
		_, _ = fmt.Fprintln(osStderr, "Run the same command to resume this rollback after approval or interruption.")
		operation, err = selection.Submit(ctx, client, attempt)
		if err != nil {
			return checkedRollbackCLIError(signalCtx, "Rollback request pending or blocked", err)
		}
	}
	if operation.Status != "complete" || rollbackVerificationPending(operation) {
		operation, err = pollRollbackOperation(ctx, client, selection.App, operation, true, interval)
		if err != nil {
			if operation.ID != "" {
				_ = outputRollbackOperation(operation)
			}
			return checkedRollbackCLIError(signalCtx, "Rollback wait failed", err)
		}
	}
	proof, err := selection.Verify(ctx, client, operation)
	if err != nil {
		_ = outputRollbackOperation(operation)
		return checkedRollbackCLIError(signalCtx, "Rollback production verification pending", err)
	}
	if jsonOutput {
		result := map[string]any{"rollback_operation": operation, "serving_verification": proof}
		if selection.IncidentID != "" {
			result["incident_id"] = selection.IncidentID
		}
		if selection.ComparisonID != "" {
			result["comparison_id"] = selection.ComparisonID
		}
		if code := jsonOut(writeJSON(result)); code != 0 {
			return code
		}
	} else {
		_ = outputRollbackOperation(operation)
		if operation.ServingVerification == nil {
			_, _ = fmt.Fprintf(osStdout, "Production verification %s. HTTP %d from %s\n", proof.Status, proof.HTTPStatus, proof.ObservedDeploymentID)
		}
	}
	if proof.Status != api.PromotionServingVerified {
		return 1
	}
	return 0
}
