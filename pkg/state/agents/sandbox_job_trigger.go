package agents

import (
	"context"
	"errors"

	"github.com/jackc/pgx/v5"
	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/state/agents/sqlc"
)

var (
	ErrSandboxJobTriggerNotFound = errors.New("sandbox job definition has no trigger")
	ErrSandboxJobTriggerLimit    = errors.New("sandbox job trigger limit reached")
)

// SandboxJobTrigger returns ErrNotFound for a definition the
// account does not have and ErrSandboxJobTriggerNotFound for one without a
// trigger.
func (s *Store) SandboxJobTrigger(ctx context.Context, account, name string) (api.SandboxJobTrigger, error) {
	trigger, _, err := s.SandboxJobTriggerSource(ctx, account, name)
	return trigger, err
}

// SandboxJobTriggerSource also returns GitHub's ID of the trigger's
// repository.
func (s *Store) SandboxJobTriggerSource(ctx context.Context, account, name string) (api.SandboxJobTrigger, int64, error) {
	var out api.SandboxJobTrigger
	row, err := s.q.GetSandboxJobTrigger(ctx, s.pool, sqlc.GetSandboxJobTriggerParams{AccountID: account, Name: name})
	if errors.Is(err, pgx.ErrNoRows) {
		return out, 0, ErrNotFound
	}
	if err != nil {
		return out, 0, err
	}
	if row.Repository == "" {
		return out, 0, ErrSandboxJobTriggerNotFound
	}
	return api.SandboxJobTrigger{Repository: row.Repository, InstallationID: row.InstallationID, BaseBranches: row.BaseBranches,
		PushBranches: row.PushBranches, SkipPullRequests: row.SkipPullRequests}, row.RepositoryID, nil
}

// PutSandboxJobTrigger replaces the definition's trigger. limit
// caps the account's triggers; replacing one never counts against it.
// repositoryID is GitHub's own ID, which survives a rename or a transfer.
func (s *Store) PutSandboxJobTrigger(ctx context.Context, account, name string, repositoryID int64, t api.SandboxJobTrigger, limit int) error {
	if prob := t.Validate(); prob != nil {
		return prob
	}
	return s.locked(ctx, account, func(tx pgx.Tx) error {
		row, err := s.q.GetSandboxJobTrigger(ctx, tx, sqlc.GetSandboxJobTriggerParams{AccountID: account, Name: name})
		if errors.Is(err, pgx.ErrNoRows) {
			return ErrNotFound
		}
		if err != nil {
			return err
		}
		if row.Repository == "" {
			n, err := s.q.CountSandboxJobTriggers(ctx, tx, account)
			if err != nil {
				return err
			}
			if int(n) >= limit {
				return ErrSandboxJobTriggerLimit
			}
		}
		return s.q.PutSandboxJobTrigger(ctx, tx, sqlc.PutSandboxJobTriggerParams{
			AccountID: account, Name: name, Repository: t.Repository, RepositoryID: repositoryID, InstallationID: t.InstallationID,
			BaseBranches: append([]string{}, t.BaseBranches...), PushBranches: append([]string{}, t.PushBranches...), SkipPullRequests: t.SkipPullRequests,
		})
	})
}

func (s *Store) DeleteSandboxJobTrigger(ctx context.Context, account, name string) error {
	return s.locked(ctx, account, func(tx pgx.Tx) error {
		n, err := s.q.DeleteSandboxJobTrigger(ctx, tx, sqlc.DeleteSandboxJobTriggerParams{AccountID: account, Name: name})
		if err == nil && n == 0 {
			err = ErrSandboxJobTriggerNotFound
		}
		return err
	})
}
