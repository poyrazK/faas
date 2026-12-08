package state

import (
	"context"
	"encoding/json"
	"errors"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/state/sqlc"
)

func encodeGitHubCIGate(g api.GitHubCIGate) []byte {
	if !g.Valid() {
		return nil
	}
	encoded, _ := json.Marshal(g)
	return encoded
}

func decodeGitHubCIGate(raw []byte) api.GitHubCIGate {
	var gate api.GitHubCIGate
	_ = json.Unmarshal(raw, &gate)
	return gate
}

// EffectiveGitHubCIGate reads the policy for the current Actions owner.
func EffectiveGitHubCIGate(ctx context.Context, store any, app App, binding GitHubBinding) (api.GitHubCIGate, error) {
	_, gate, err := EffectiveGitHubActionsPolicy(ctx, store, app, binding)
	return gate, err
}

// EffectiveGitHubActionsPolicy resolves Actions ownership and its optional CI gate from the app binding and project policy.
func EffectiveGitHubActionsPolicy(ctx context.Context, store any, app App, binding GitHubBinding) (bool, api.GitHubCIGate, error) {
	actionsOwned := binding.ProductionTrigger == ProductionTriggerActions
	if actionsOwned && binding.CIGate.Valid() {
		return true, binding.CIGate, nil
	}
	if policies, ok := store.(GitHubDeployPolicyStore); ok && app.ProjectID != "" {
		policy, err := policies.GetGitHubDeployPolicy(ctx, app.ProjectID, app.AccountID)
		if err != nil && !errors.Is(err, ErrNotFound) {
			return false, api.GitHubCIGate{}, err
		}
		if err == nil && policy.ProductionTrigger == ProductionTriggerActions {
			actionsOwned = true
			if policy.CIGate.Valid() {
				return true, policy.CIGate, nil
			}
		}
	}
	return actionsOwned, api.GitHubCIGate{}, nil
}

// GitHubCIReleaseStore keeps the authorized handoff separate from transient
// workflow updates and OIDC token expiry.
type GitHubCIReleaseStore interface {
	RecordGitHubCIReleaseHandoff(context.Context, string, string, GitHubPushRunIdentity) error
	GitHubCIReleaseHandoffs(ctx context.Context, target GitHubPushReleaseTarget, ciRun, ciAttempt, deployRun, deployAttempt int64) ([]GitHubPushRunIdentity, error)
}

func (s *PgStore) RecordGitHubCIReleaseHandoff(ctx context.Context, app, account string, run GitHubPushRunIdentity) error {
	if !run.Valid() || !run.IsCIGated() {
		return ErrConflict
	}
	count, err := sqlc.New().RecordGitHubCIReleaseHandoff(ctx, s.pool, sqlc.RecordGitHubCIReleaseHandoffParams{
		AppID: mustPgUUID(app), AccountID: mustPgUUID(account), RepositoryID: run.RepositoryID,
		CiRunID: run.CIRunID, CiAttempt: run.CIAttempt, DeployRunID: run.RunID, DeployAttempt: run.Attempt,
		Branch: run.Branch, CommitSha: run.Commit,
	})
	if err == nil && count == 0 {
		return ErrConflict
	}
	return err
}

func (s *PgStore) GitHubCIReleaseHandoffs(ctx context.Context, target GitHubPushReleaseTarget, ciRun, ciAttempt, deployRun, deployAttempt int64) ([]GitHubPushRunIdentity, error) {
	rows, err := sqlc.New().ListGitHubCIReleaseHandoffs(ctx, s.pool, sqlc.ListGitHubCIReleaseHandoffsParams{
		AppID: mustPgUUID(target.AppID), AccountID: mustPgUUID(target.AccountID), RepositoryID: target.RepositoryID,
		CiRunID: ciRun, CiAttempt: ciAttempt, Branch: target.Branch, CommitSha: target.Commit,
		DeployRunID: deployRun, DeployAttempt: deployAttempt,
	})
	if err != nil {
		return nil, err
	}
	out := make([]GitHubPushRunIdentity, 0, len(rows))
	for _, row := range rows {
		out = append(out, GitHubPushRunIdentity{RepositoryID: target.RepositoryID, CIRunID: ciRun, CIAttempt: ciAttempt,
			RunID: row.DeployRunID, Attempt: row.DeployAttempt, Branch: target.Branch, Commit: target.Commit})
	}
	return out, nil
}
