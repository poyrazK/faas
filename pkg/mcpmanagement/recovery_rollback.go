package mcpmanagement

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"time"

	"github.com/google/uuid"
	"github.com/onebox-faas/faas/pkg/api"
)

const recoveryRollbackPollInterval = 30 * time.Second

// RecoveryRollbackOperation is the matched operation selected for verification.
type RecoveryRollbackOperation struct {
	ID     string `json:"id"`
	Status string `json:"status"`
}

func (m *management) recoveryRollbackBoundary(ctx context.Context, out *RecoveryVerification, health api.AppHealthResponse, operationID string, lookup *rollbackOutcomeLookup) error {
	readCtx, cancel := context.WithTimeout(ctx, api.MCPIncidentSectionTimeout)
	defer cancel()
	op, err := m.client.GetRollbackOperation(readCtx, out.App, operationID)
	if err != nil {
		var problem *api.APIError
		if lookup != nil && errors.As(err, &problem) && problem.Problem.Status == http.StatusNotFound {
			out.inconclusive("rollback_operation_unavailable", "No native receipt is visible for this attempt. Retry verification with the same plan ID. Do not replay the rollback.")
			out.keepLaterRetry(api.RetryAfterAt(err, time.Now()))
			return nil
		}
		if api.TransientReadError(err) {
			out.inconclusive("rollback_operation_unavailable", "The rollback operation could not be read. Try again shortly.")
			out.keepLaterRetry(api.RetryAfterAt(err, time.Now()))
			return nil
		}
		return err
	}
	id, err := uuid.Parse(op.ID)
	if err != nil || id.String() != operationID || op.AppID != out.AppID || op.Scope != out.Scope ||
		lookup != nil && !lookup.matchesOperation(op, out.AppID) ||
		validateSegment(op.TargetDeploymentID, "deployment_id") != nil {
		return invalid("rollback_scope_mismatch", "the rollback operation does not match the selected operation, app, and environment")
	}

	switch op.Status {
	case "preparing", "ready", "blocked", "routing":
		out.inconclusive("rollback_pending", fmt.Sprintf("The rollback operation is %s. Waiting for its recorded completion.", op.Status))
	case "failed":
		out.inconclusive("rollback_failed", "The rollback operation failed.")
	case "complete":
		now := time.Now().UTC()
		switch {
		case op.AuditID == "" || op.CompletedAt == nil || op.CompletedAt.IsZero() ||
			op.CompletedAt.After(now) || op.CompletedAt.Before(op.CreatedAt):
			out.inconclusive("rollback_completion_unverified", "The rollback operation is missing a valid committed completion.")
		case !health.Current(now):
			out.inconclusive("stale_health", "Wait for a fresh scoped health assessment to confirm what the rollback is serving.")
		default:
			evaluated, _ := time.Parse(time.RFC3339Nano, health.EvaluatedAt)
			if evaluated.Before(*op.CompletedAt) {
				out.inconclusive("stale_health", "Wait for a scoped health assessment recorded after the rollback completed.")
				break
			}
			out.ServingDeploymentIDs = health.ServingDeploymentIDs
			if len(out.ServingDeploymentIDs) != 1 || out.ServingDeploymentIDs[0] != op.TargetDeploymentID {
				out.inconclusive("rollback_target_not_serving", "The rollback target is no longer the sole serving release in this environment.")
				break
			}
			out.Change = &recoveryChange{At: op.CompletedAt.UTC(), Basis: "rollback_completed", DeploymentID: op.TargetDeploymentID}
		}
	default:
		return invalid("invalid_response", "the server returned an unknown rollback operation status")
	}
	out.RollbackOperation = &RecoveryRollbackOperation{ID: operationID, Status: op.Status}
	return nil
}
