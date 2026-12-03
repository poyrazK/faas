package state

import (
	"context"
	"encoding/json"
	"errors"
	"strings"

	"github.com/jackc/pgx/v5"
	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/state/sqlc"
)

// CommitChangesDeploymentIntent is a manifest's capture change for one deployment.
// A JSON null request retires capture previously owned by a deployment.
type CommitChangesDeploymentIntent struct {
	DeploymentID string
	AppID        string
	AccountID    string
	Request      json.RawMessage
}

type CommitChangesDeploymentStore interface {
	StageCommitChangesDeployment(context.Context, string, string, string, json.RawMessage, bool) (bool, error)
	ClaimCommitChangesDeployments(context.Context) ([]CommitChangesDeploymentIntent, error)
	ReconcileCommitChangesDeployment(context.Context, string) error
}

const servingCommitChangesDeployment = `d.status='live' AND d.traffic_percent=100
 AND d.rollout_state NOT IN ('aborted','rolling_out')
 AND (d.canary_total_steps=0 OR d.rollout_state='complete')
 AND NOT EXISTS (
   SELECT 1 FROM deployments serving WHERE serving.app_id=d.app_id AND serving.id<>d.id
     AND COALESCE(NULLIF(serving.scope,''),'default')=COALESCE(NULLIF(d.scope,''),'default')
     AND serving.status='live' AND serving.traffic_percent>0
 )`

// A production release can be superseded with its capture still pending.
// Promotion time orders participating releases, including restored revisions.
// Reconciled time also recognizes releases activated by older workers.
const commitChangesParticipatingProduction = `d.scope IN ('','default','production')
 AND d.commit_changes_intent IS NOT NULL
 AND (d.status='live' OR d.status='superseded')
 AND d.rollout_state NOT IN ('aborted','rolling_out')
 AND (d.canary_total_steps=0 OR d.rollout_state='complete')
 AND (d.promoted_at IS NOT NULL OR d.commit_changes_reconciled_at IS NOT NULL OR (` + servingCommitChangesDeployment + `))`

const commitChangesPromotion = `COALESCE(d.promoted_at,d.commit_changes_reconciled_at,d.rollout_completed_at,d.created_at)`

var latestCommitChangesDeployment = `NOT EXISTS (SELECT 1 FROM deployments newer WHERE newer.app_id=d.app_id
 AND ` + strings.ReplaceAll(commitChangesParticipatingProduction, "d.", "newer.") + `
 AND (` + strings.ReplaceAll(commitChangesPromotion, "d.", "newer.") + `,newer.revision,newer.id) >
     (` + commitChangesPromotion + `,d.revision,d.id))`

var productionServingCommitChanges = `EXISTS (SELECT 1 FROM deployments active WHERE active.app_id=d.app_id
 AND active.scope IN ('','default','production') AND active.deleted_at IS NULL AND ` +
	strings.ReplaceAll(servingCommitChangesDeployment, "d.", "active.") + `)`

func (s *PgStore) StageCommitChangesDeployment(ctx context.Context, account, app, deployment string, request json.RawMessage, servingOnly bool) (bool, error) {
	var reconciled bool
	err := s.pool.QueryRow(ctx, `UPDATE deployments d SET commit_changes_intent=COALESCE(d.commit_changes_intent,$4::jsonb)
 FROM apps a WHERE a.id=d.app_id AND a.account_id=$1::uuid AND a.status<>'deleted'
 AND d.app_id=$2::uuid AND d.id=$3::uuid AND d.deleted_at IS NULL AND d.scope IN ('','default','production')
 AND d.status IN ('pending','building','imaging','snapshotting','live')
 AND (NOT $5::boolean OR (`+servingCommitChangesDeployment+`))
 AND (d.commit_changes_intent IS NULL OR d.commit_changes_intent=$4::jsonb
 OR ($5::boolean AND CASE WHEN jsonb_typeof(d.commit_changes_intent)='object' THEN
     COALESCE(NULLIF(d.commit_changes_intent - 'queue_bindings' - 'owner_env','{}'::jsonb),'null'::jsonb)=$4::jsonb ELSE false END))
 RETURNING d.commit_changes_reconciled_at IS NOT NULL`, account, app, deployment, []byte(request), servingOnly).Scan(&reconciled)
	if errors.Is(err, pgx.ErrNoRows) {
		return false, ErrCommitChangesDeploymentStale
	}
	return reconciled, mapErr(err)
}

// projectPostgresChangesInstall recovers a workload's install step if the
// project request stopped after enqueue but before checkpointing its receipt.
func (s *PgStore) projectPostgresChangesInstall(ctx context.Context, deployment string) (*api.ProjectPostgresChangesInstall, error) {
	var body []byte
	err := s.pool.QueryRow(ctx, `SELECT commit_changes_intent FROM deployments
 WHERE id=$1::uuid AND commit_changes_intent->>'owner_env' IS NOT NULL`, deployment).Scan(&body)
	if errors.Is(err, pgx.ErrNoRows) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	var staged struct {
		api.PutPostgresChangesRequest
		OwnerEnv string `json:"owner_env"`
	}
	if err := json.Unmarshal(body, &staged); err != nil {
		return nil, err
	}
	return &api.ProjectPostgresChangesInstall{OwnerEnv: staged.OwnerEnv, Request: staged.PutPostgresChangesRequest}, nil
}

func (s *PgStore) ClaimCommitChangesDeployments(ctx context.Context) ([]CommitChangesDeploymentIntent, error) {
	rows, err := s.pool.Query(ctx, `WITH eligible AS (
 SELECT d.id,a.account_id FROM deployments d JOIN apps a ON a.id=d.app_id
 WHERE d.commit_changes_reconciled_at IS NULL
 AND (d.commit_changes_attempt_at IS NULL OR d.commit_changes_attempt_at<statement_timestamp()-interval '1 minute')
 AND a.status<>'deleted'
 AND `+commitChangesParticipatingProduction+`
 AND `+productionServingCommitChanges+`
 AND `+latestCommitChangesDeployment+`
 ORDER BY d.revision,d.id FOR UPDATE OF d SKIP LOCKED LIMIT 4
 ) UPDATE deployments d SET commit_changes_attempt_at=statement_timestamp()
 FROM eligible WHERE d.id=eligible.id
 RETURNING d.id::text,d.app_id::text,eligible.account_id::text,d.commit_changes_intent`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var intents []CommitChangesDeploymentIntent
	for rows.Next() {
		var intent CommitChangesDeploymentIntent
		if err := rows.Scan(&intent.DeploymentID, &intent.AppID, &intent.AccountID, &intent.Request); err != nil {
			return nil, err
		}
		intents = append(intents, intent)
	}
	return intents, rows.Err()
}

func (s *PgStore) ReconcileCommitChangesDeployment(ctx context.Context, deployment string) error {
	tx, err := s.pool.Begin(ctx)
	if err != nil {
		return err
	}
	defer func() { _ = tx.Rollback(ctx) }()
	var app string
	if err := tx.QueryRow(ctx, `SELECT app_id::text FROM deployments WHERE id=$1`, deployment).Scan(&app); err != nil {
		return mapErr(err)
	}
	if err := lockCommitChangesDeployment(ctx, tx, app, deployment, false); err != nil {
		return err
	}
	if err := markCommitChangesDeploymentReconciled(ctx, tx, deployment); err != nil {
		return err
	}
	return tx.Commit(ctx)
}

func markCommitChangesDeploymentReconciled(ctx context.Context, db sqlc.DBTX, deployment string) error {
	if deployment == "" {
		return nil
	}
	_, err := db.Exec(ctx, `UPDATE deployments SET commit_changes_reconciled_at=statement_timestamp()
 WHERE id=$1::uuid AND commit_changes_reconciled_at IS NULL`, deployment)
	return err
}
