package state

import (
	"context"
	"encoding/json"
	"errors"
	"slices"
	"strings"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/onebox-faas/faas/pkg/api"
)

type DeploymentCheckRetry struct {
	api.DeploymentCheckRetry
	AccountID, AppID, Branch                         string
	InstallationID, RepositoryID, GitHubDeploymentID int64
}

type DeploymentCheckRetryStore interface {
	PlanDeploymentCheckRetry(context.Context, DeploymentCheckRetry) (DeploymentCheckRetry, error)
	GetDeploymentCheckRetry(context.Context, string, string) (DeploymentCheckRetry, error)
	ClaimDeploymentCheckRetry(context.Context, DeploymentCheckRetry) error
	DispatchDeploymentCheckRetry(context.Context, DeploymentCheckRetry, func() error) error
	SetDeploymentCheckRetryOutcome(context.Context, DeploymentCheckRetry, string, int64, string) error
}

const deploymentCheckRetryColumns = `id::text, review, status, expires_at, observed_attempt, reason`

func scanDeploymentCheckRetry(row pgx.Row) (DeploymentCheckRetry, error) {
	var result DeploymentCheckRetry
	var raw []byte
	var id, status, reason string
	var expires time.Time
	var attempt int64
	if err := row.Scan(&id, &raw, &status, &expires, &attempt, &reason); err != nil {
		return result, mapErr(err)
	}
	if err := json.Unmarshal(raw, &result); err != nil {
		return result, err
	}
	result.ID, result.Status, result.ExpiresAt, result.ObservedAttempt, result.Reason = id, status, expires, attempt, reason
	return result, nil
}

func (s *PgStore) PlanDeploymentCheckRetry(ctx context.Context, retry DeploymentCheckRetry) (DeploymentCheckRetry, error) {
	raw, err := json.Marshal(retry)
	if err != nil {
		return DeploymentCheckRetry{}, err
	}
	tx, err := s.pool.Begin(ctx)
	if err != nil {
		return DeploymentCheckRetry{}, err
	}
	defer func() { _ = tx.Rollback(context.WithoutCancel(ctx)) }()
	if err := lockDeploymentCheckRetryTarget(ctx, tx, retry); err != nil {
		return DeploymentCheckRetry{}, err
	}
	result, err := scanDeploymentCheckRetry(tx.QueryRow(ctx, `
		INSERT INTO staged_deployment_check_retries (id, deployment_id, run_id, run_attempt, job_id, review, status, expires_at)
		VALUES ($1, $2, $3, $4, $5, $6, 'planned', now() + interval '15 minutes')
		ON CONFLICT (deployment_id, run_id, run_attempt, job_id) DO UPDATE
		SET id = excluded.id, review = excluded.review, expires_at = excluded.expires_at
		WHERE staged_deployment_check_retries.status = 'planned' AND staged_deployment_check_retries.expires_at <= now()
		RETURNING `+deploymentCheckRetryColumns, uuid.NewString(), retry.DeploymentID, retry.RunID, retry.Attempt, retry.JobID, raw))
	if errors.Is(err, ErrNotFound) {
		result, err = scanDeploymentCheckRetry(tx.QueryRow(ctx, `SELECT `+deploymentCheckRetryColumns+`
			FROM staged_deployment_check_retries
			WHERE deployment_id = $1 AND run_id = $2 AND run_attempt = $3 AND job_id = $4`,
			retry.DeploymentID, retry.RunID, retry.Attempt, retry.JobID))
	}
	if err != nil {
		return result, err
	}
	return result, tx.Commit(ctx)
}

func (s *PgStore) GetDeploymentCheckRetry(ctx context.Context, deployment, id string) (DeploymentCheckRetry, error) {
	return scanDeploymentCheckRetry(s.pool.QueryRow(ctx, `SELECT `+deploymentCheckRetryColumns+`
		FROM staged_deployment_check_retries WHERE deployment_id = $1 AND id = $2`, deployment, id))
}

func (s *PgStore) ClaimDeploymentCheckRetry(ctx context.Context, retry DeploymentCheckRetry) error {
	tx, err := s.pool.Begin(ctx)
	if err != nil {
		return err
	}
	defer func() { _ = tx.Rollback(context.WithoutCancel(ctx)) }()
	if err := lockDeploymentCheckRetryTarget(ctx, tx, retry); err != nil {
		return err
	}
	tag, err := tx.Exec(ctx, `UPDATE staged_deployment_check_retries SET status = 'outcome_unknown'
		WHERE id = $1 AND deployment_id = $2 AND status = 'planned' AND expires_at > clock_timestamp()`, retry.ID, retry.DeploymentID)
	if err != nil {
		return err
	}
	if tag.RowsAffected() != 1 {
		return ErrConflict
	}
	return tx.Commit(ctx)
}

// DispatchDeploymentCheckRetry serializes the bounded provider request against
// policy edits, staging a replacement, and promotion. The durable claim has
// already committed, so a lost response cannot transfer the right to dispatch.
func (s *PgStore) DispatchDeploymentCheckRetry(ctx context.Context, retry DeploymentCheckRetry, dispatch func() error) error {
	tx, err := s.pool.Begin(ctx)
	if err != nil {
		return err
	}
	defer func() { _ = tx.Rollback(context.WithoutCancel(ctx)) }()
	if err := lockDeploymentCheckRetryTarget(ctx, tx, retry); err != nil {
		return err
	}
	return dispatch()
}

func lockDeploymentCheckRetryTarget(ctx context.Context, tx pgx.Tx, retry DeploymentCheckRetry) error {
	var id string
	err := tx.QueryRow(ctx, `SELECT id FROM apps
		WHERE id = $1 AND account_id = $2 AND deleted_at IS NULL AND preview_of_slug IS NULL
		  AND github_install_id = $3 AND lower(github_repo_full_name) = lower($4)
		  AND github_production_branch = $5 AND (coalesce(github_repo_id, 0) = 0 OR github_repo_id = $6)
		FOR UPDATE`, retry.AppID, retry.AccountID, retry.InstallationID, retry.Repository, retry.Branch, retry.RepositoryID).Scan(&id)
	if err != nil {
		return deploymentCheckRetryTargetError(err)
	}
	d := Deployment{ID: retry.DeploymentID}
	err = tx.QueryRow(ctx, `SELECT d.commit_sha, d.stage_state FROM deployments d
		JOIN github_deployments g ON g.deployment_id = d.id
		WHERE d.id = $1 AND d.app_id = $2 AND d.kind = 'github' AND d.scope = 'default'
		  AND d.deleted_at IS NULL AND d.status = 'live' AND d.traffic_percent = 0 AND d.serving_ended_at IS NULL
		  AND g.github_deployment_id = $3
		  AND NOT EXISTS (SELECT 1 FROM deployments newer WHERE newer.app_id = d.app_id AND newer.scope = d.scope
		    AND newer.deleted_at IS NULL AND (newer.created_at, newer.id) > (d.created_at, d.id))
		FOR UPDATE OF d, g`, d.ID, id, retry.GitHubDeploymentID).Scan(&d.CommitSHA, &d.StageState)
	if err != nil {
		return deploymentCheckRetryTargetError(err)
	}
	policy, err := readDeploymentCheckPolicy(ctx, tx, retry.AppID)
	if err != nil {
		return err
	}
	check := d.StagedGitHubRequirement()
	if d.CommitSHA != retry.CommitSHA || check == nil || !check.DeploymentScoped ||
		check.InstallationID != retry.InstallationID || check.RepositoryID != retry.RepositoryID || check.Branch != retry.Branch ||
		!strings.EqualFold(check.Repository, retry.Repository) || !slices.Contains(check.JobSelectors(), retry.Selector) ||
		d.StagedCheckPolicyRevision(check) != retry.PolicyRevision || !d.StagedDeploymentCheckPolicyMatches(check, policy) {
		return ErrConflict
	}
	return nil
}

func deploymentCheckRetryTargetError(err error) error {
	if errors.Is(err, pgx.ErrNoRows) {
		return ErrConflict
	}
	return err
}

func (s *PgStore) SetDeploymentCheckRetryOutcome(ctx context.Context, retry DeploymentCheckRetry, status string, attempt int64, reason string) error {
	_, err := s.pool.Exec(ctx, `UPDATE staged_deployment_check_retries
		SET status = $3, observed_attempt = $4, reason = $5
		WHERE id = $1 AND deployment_id = $2
		  AND (status = 'outcome_unknown' OR (status = 'accepted' AND $3 = 'attempt_observed'))`,
		retry.ID, retry.DeploymentID, status, attempt, reason)
	return err
}
