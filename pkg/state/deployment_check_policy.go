package state

import (
	"context"
	"encoding/json"
	"errors"
	"slices"

	"github.com/jackc/pgx/v5"
	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/state/sqlc"
)

var ErrDeploymentCheckPolicyChanged = errors.New("deployment check policy changed")

type DeploymentCheckPolicyStore interface {
	ReadDeploymentCheckPolicy(context.Context, string) (api.DeploymentCheckPolicy, error)
	SetDeploymentCheckPolicy(context.Context, string, int64, []string) (api.DeploymentCheckPolicy, error)
}

func readDeploymentCheckPolicy(ctx context.Context, db sqlc.DBTX, appID string) (api.DeploymentCheckPolicy, error) {
	policy := api.DeploymentCheckPolicy{RequiredChecks: []string{}}
	err := db.QueryRow(ctx, `SELECT revision, required_checks FROM deployment_check_policies WHERE app_id = $1`, appID).
		Scan(&policy.Revision, &policy.RequiredChecks)
	if errors.Is(err, pgx.ErrNoRows) {
		return policy, nil
	}
	return policy, err
}

func (s *PgStore) ReadDeploymentCheckPolicy(ctx context.Context, appID string) (api.DeploymentCheckPolicy, error) {
	return readDeploymentCheckPolicy(ctx, s.pool, appID)
}

func (s *PgStore) SetDeploymentCheckPolicy(ctx context.Context, appID string, expected int64, checks []string) (api.DeploymentCheckPolicy, error) {
	checks, valid := api.NormalizeDeploymentPolicyChecks(checks)
	if !valid || expected < 0 {
		return api.DeploymentCheckPolicy{}, ErrInvalidArgument
	}
	tx, err := s.pool.Begin(ctx)
	if err != nil {
		return api.DeploymentCheckPolicy{}, err
	}
	defer func() { _ = tx.Rollback(context.WithoutCancel(ctx)) }()
	var locked string
	if err := tx.QueryRow(ctx, `SELECT id FROM apps WHERE id = $1 AND deleted_at IS NULL FOR UPDATE`, appID).Scan(&locked); err != nil {
		return api.DeploymentCheckPolicy{}, mapErr(err)
	}
	current, err := readDeploymentCheckPolicy(ctx, tx, appID)
	if err != nil {
		return current, err
	}
	next, err := nextDeploymentCheckPolicy(current, expected, checks)
	if err != nil || next.Revision == current.Revision {
		return next, err
	}
	if _, err := tx.Exec(ctx, `INSERT INTO deployment_check_policies (app_id, revision, required_checks)
		VALUES ($1, $2, $3) ON CONFLICT (app_id) DO UPDATE
		SET revision = excluded.revision, required_checks = excluded.required_checks`, appID, next.Revision, next.RequiredChecks); err != nil {
		return api.DeploymentCheckPolicy{}, err
	}
	return next, tx.Commit(ctx)
}

func (m *MemStore) ReadDeploymentCheckPolicy(_ context.Context, appID string) (api.DeploymentCheckPolicy, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	return m.deploymentCheckPolicyLocked(appID), nil
}

func (m *MemStore) SetDeploymentCheckPolicy(_ context.Context, appID string, expected int64, checks []string) (api.DeploymentCheckPolicy, error) {
	checks, valid := api.NormalizeDeploymentPolicyChecks(checks)
	if !valid || expected < 0 {
		return api.DeploymentCheckPolicy{}, ErrInvalidArgument
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	app, exists := m.apps[appID]
	if !exists || app.Status == AppDeleted {
		return api.DeploymentCheckPolicy{}, ErrNotFound
	}
	next, err := nextDeploymentCheckPolicy(m.deploymentCheckPolicyLocked(appID), expected, checks)
	if err == nil {
		if m.deploymentCheckPolicies == nil {
			m.deploymentCheckPolicies = make(map[string]api.DeploymentCheckPolicy)
		}
		m.deploymentCheckPolicies[appID] = api.DeploymentCheckPolicy{Revision: next.Revision, RequiredChecks: slices.Clone(next.RequiredChecks)}
	}
	return next, err
}

func (m *MemStore) deploymentCheckPolicyLocked(appID string) api.DeploymentCheckPolicy {
	policy := m.deploymentCheckPolicies[appID]
	policy.RequiredChecks = append([]string{}, policy.RequiredChecks...)
	return policy
}

func nextDeploymentCheckPolicy(current api.DeploymentCheckPolicy, expected int64, checks []string) (api.DeploymentCheckPolicy, error) {
	if current.Revision != expected {
		return current, ErrDeploymentCheckPolicyChanged
	}
	if slices.Equal(current.RequiredChecks, checks) {
		return current, nil
	}
	return api.DeploymentCheckPolicy{Revision: current.Revision + 1, RequiredChecks: checks}, nil
}

func (d Deployment) StagedCheckPolicyRevision(check *StagedGitHubCheck) int64 {
	if check != nil && check.Policy != nil {
		return check.Policy.Revision
	}
	var stages struct {
		Revision int64 `json:"staged_check_policy_revision"`
	}
	if json.Unmarshal(d.StageState, &stages) != nil {
		return 0
	}
	return stages.Revision
}

func (d Deployment) StagedDeploymentCheckPolicyMatches(check *StagedGitHubCheck, policy api.DeploymentCheckPolicy) bool {
	if check != nil && check.Policy != nil {
		return check.Policy.Revision == policy.Revision && slices.Equal(check.Policy.RequiredChecks, policy.RequiredChecks)
	}
	return len(policy.RequiredChecks) == 0 &&
		(d.StagedResponsePath() == "" || d.StagedCheckPolicyRevision(check) == policy.Revision)
}
