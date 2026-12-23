package aitasks

import (
	"context"
	"encoding/json"
	"errors"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/onebox-faas/faas/pkg/agentcheck"
)

// Only the private rollout JSON stores the receipt. Runtime callers and
// API responses never receive the signed token.
type savedRolloutConfig struct {
	RolloutConfig
	Receipt string `json:"agent_receipt,omitempty"`
	Run     string `json:"agent_run,omitempty"`
}

// App-scoped trust roots come from apid configuration, never the request.
// Invalid or absent configuration leaves checked launches closed.
func NewRollouts(pool *pgxpool.Pool, policies string) *Store {
	s := New(pool)
	if policies != "" && json.Unmarshal([]byte(policies), &s.policies) != nil {
		s.policies = nil
	}
	return s
}

func agentPins(ctx context.Context, tx pgx.Tx, account, app string, c RolloutConfig, r Rollout) (agentcheck.Pins, error) {
	p := agentcheck.Pins{Account: account, App: app, Deployment: c.Deployment, Prompt: c.PromptID, Version: c.Version,
		Control: c.Control, ControlRevision: r.ControlRevision.UnixMicro(), Candidate: c.Candidate, CandidateRevision: r.CandidateRevision.UnixMicro(),
		Task: c.TaskType, Success: c.Success}
	err := tx.QueryRow(ctx, `SELECT d.build_id::text,d.commit_sha FROM deployments d JOIN apps x ON x.id=d.app_id
 JOIN builds b ON b.id=d.build_id AND b.deployment_id=d.id AND b.status='succeeded'
 WHERE d.id=$1 AND d.app_id=$2 AND x.account_id=$3 AND d.status='live' AND d.scope IN ('','default','production') AND coalesce(x.preview_of_slug,'')=''
 AND d.build_id IS NOT NULL AND d.commit_sha ~ '^([a-f0-9]{40}|[a-f0-9]{64})$'`, c.Deployment, app, account).Scan(&p.Build, &p.Commit)
	if errors.Is(err, pgx.ErrNoRows) {
		return p, agentcheck.ErrBuild
	}
	return p, err
}

func (s *Store) AgentPins(ctx context.Context, account, app string, c RolloutConfig) (agentcheck.Pins, error) {
	if !c.Valid() {
		return agentcheck.Pins{}, ErrInvalid
	}
	tx, err := s.pool.BeginTx(ctx, pgx.TxOptions{IsoLevel: pgx.RepeatableRead, AccessMode: pgx.ReadOnly})
	if err != nil {
		return agentcheck.Pins{}, err
	}
	defer func() { _ = tx.Rollback(ctx) }()
	return ResolveAgentPins(ctx, tx, account, app, c)
}

// ResolveAgentPins lets a simulation read targets in the same snapshot as
// its verified build, prompt version, bindings and ordered route revisions.
func ResolveAgentPins(ctx context.Context, tx pgx.Tx, account, app string, c RolloutConfig) (agentcheck.Pins, error) {
	if !c.Valid() {
		return agentcheck.Pins{}, ErrInvalid
	}
	r, err := operatorPins(ctx, tx, account, app, c)
	if err != nil {
		return agentcheck.Pins{}, err
	}
	return agentPins(ctx, tx, account, app, c, r)
}

func (s *Store) verifyAgent(ctx context.Context, tx pgx.Tx, account, app string, c RolloutConfig, r Rollout, token string, age time.Duration) (string, error) {
	p, err := agentPins(ctx, tx, account, app, c, r)
	if err != nil {
		return "", err
	}
	e, err := agentcheck.Verify(token, s.policies[app], p, time.Now(), age)
	return e.Run, err
}

func (s *Store) LaunchVerified(ctx context.Context, account, app string, c RolloutConfig, token string) (Rollout, error) {
	if token == "" || len(token) > 3072 || c.CI != nil {
		return Rollout{}, ErrInvalid
	}
	return s.launch(ctx, account, app, c, token)
}
