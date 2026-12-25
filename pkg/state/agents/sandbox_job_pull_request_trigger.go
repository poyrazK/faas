package agents

import (
	"context"
	"errors"

	"github.com/jackc/pgx/v5"
	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/state/agents/sqlc"
)

var (
	ErrSandboxJobTriggerNotFound = errors.New("sandbox job definition has no pull request trigger")
	ErrSandboxJobTriggerLimit    = errors.New("sandbox job pull request trigger limit reached")
)

// SandboxJobPullRequestTrigger returns ErrNotFound for a definition the
// account does not have and ErrSandboxJobTriggerNotFound for one without a
// trigger.
func (s *Store) SandboxJobPullRequestTrigger(ctx context.Context, account, name string) (api.SandboxJobPullRequestTrigger, error) {
	trigger, _, err := s.SandboxJobPullRequestSource(ctx, account, name)
	return trigger, err
}

// SandboxJobPullRequestSource also returns GitHub's ID of the trigger's
// repository.
func (s *Store) SandboxJobPullRequestSource(ctx context.Context, account, name string) (api.SandboxJobPullRequestTrigger, int64, error) {
	var out api.SandboxJobPullRequestTrigger
	row, err := s.q.GetSandboxJobPullRequestTrigger(ctx, s.pool, sqlc.GetSandboxJobPullRequestTriggerParams{AccountID: account, Name: name})
	if errors.Is(err, pgx.ErrNoRows) {
		return out, 0, ErrNotFound
	}
	if err != nil {
		return out, 0, err
	}
	if row.Repository == "" {
		return out, 0, ErrSandboxJobTriggerNotFound
	}
	return api.SandboxJobPullRequestTrigger{Repository: row.Repository, InstallationID: row.InstallationID, BaseBranches: row.BaseBranches}, row.RepositoryID, nil
}

// PutSandboxJobPullRequestTrigger replaces the definition's trigger. limit
// caps the account's triggers; replacing one never counts against it.
// repositoryID is GitHub's own ID, which survives a rename or a transfer.
func (s *Store) PutSandboxJobPullRequestTrigger(ctx context.Context, account, name string, repositoryID int64, t api.SandboxJobPullRequestTrigger, limit int) error {
	if prob := t.Validate(); prob != nil {
		return prob
	}
	return s.locked(ctx, account, func(tx pgx.Tx) error {
		row, err := s.q.GetSandboxJobPullRequestTrigger(ctx, tx, sqlc.GetSandboxJobPullRequestTriggerParams{AccountID: account, Name: name})
		if errors.Is(err, pgx.ErrNoRows) {
			return ErrNotFound
		}
		if err != nil {
			return err
		}
		if row.Repository == "" {
			n, err := s.q.CountSandboxJobPullRequestTriggers(ctx, tx, account)
			if err != nil {
				return err
			}
			if int(n) >= limit {
				return ErrSandboxJobTriggerLimit
			}
		}
		branches := t.BaseBranches
		if branches == nil {
			branches = []string{}
		}
		return s.q.PutSandboxJobPullRequestTrigger(ctx, tx, sqlc.PutSandboxJobPullRequestTriggerParams{
			AccountID: account, Name: name, Repository: t.Repository, RepositoryID: repositoryID, InstallationID: t.InstallationID, BaseBranches: branches,
		})
	})
}

func (s *Store) DeleteSandboxJobPullRequestTrigger(ctx context.Context, account, name string) error {
	return s.locked(ctx, account, func(tx pgx.Tx) error {
		n, err := s.q.DeleteSandboxJobPullRequestTrigger(ctx, tx, sqlc.DeleteSandboxJobPullRequestTriggerParams{AccountID: account, Name: name})
		if err == nil && n == 0 {
			err = ErrSandboxJobTriggerNotFound
		}
		return err
	})
}
