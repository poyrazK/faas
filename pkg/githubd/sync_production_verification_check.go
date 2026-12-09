package githubd

import (
	"context"
	"errors"
	"fmt"
	"time"

	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/onebox-faas/faas/pkg/githubscope"
	"github.com/onebox-faas/faas/pkg/state"
)

// SyncProductionVerificationCheck processes an outbox wakeup. Generations
// can overlap if traffic or proof changes while a write
// is in flight. Serialize the GitHub write for this exact deployment, then
// read the latest committed state before sending it.
func (c *ChecksAPI) SyncProductionVerificationCheck(ctx context.Context, pool *pgxpool.Pool, deploymentID string) error {
	ctx, cancel := context.WithTimeout(ctx, 20*time.Second)
	defer cancel()
	tx, err := pool.Begin(ctx)
	if err != nil {
		return err
	}
	defer func() { _ = tx.Rollback(context.WithoutCancel(ctx)) }()
	if _, err := tx.Exec(ctx, `select pg_advisory_xact_lock(hashtextextended('gregale/production-verification/' || $1::uuid::text, 0))`, deploymentID); err != nil {
		return err
	}
	update, err := state.ReadGitHubProductionCheck(ctx, tx, deploymentID)
	if errors.Is(err, state.ErrNotFound) {
		return nil
	}
	if err != nil {
		return err
	}
	ctx = githubscope.WithAccount(ctx, update.AccountID)
	checkErr := c.WriteProductionVerificationCheck(ctx, update, NewPGCheckRunStore(tx))
	var workflowErr error
	if update.Proof != nil {
		var event VerifiedProductionEvent
		event, workflowErr = c.DeliverVerifiedProduction(ctx, update)
		if workflowErr == nil && event.GitHubDeploymentID > 0 {
			written, err := tx.Exec(ctx, `update github_check_updates set production_workflow_delivered_at=clock_timestamp(),
				production_workflow_github_id=$2, production_workflow_verification_attempt=$3
				where deployment_id=$1::uuid and production_workflow_delivered_at is null`, update.DeploymentID, event.GitHubDeploymentID, event.VerificationAttempt)
			workflowErr = err
			if err == nil && written.RowsAffected() != 1 {
				workflowErr = fmt.Errorf("githubd: missing outbox row for the verified production event")
			}
		}
	}
	return errors.Join(checkErr, workflowErr, tx.Commit(ctx))
}
