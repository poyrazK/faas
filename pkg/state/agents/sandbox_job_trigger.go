package agents

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"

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
	out = api.SandboxJobTrigger{Repository: row.Repository, InstallationID: row.InstallationID, BaseBranches: row.BaseBranches,
		PushBranches: row.PushBranches, SkipPullRequests: row.SkipPullRequests, Workflow: row.Workflow, MergeResult: row.MergeResult, SkipFailureEmail: row.SkipFailureEmail, AllowSecrets: row.AllowSecrets}
	if err := json.Unmarshal(row.Matrix, &out.Matrix); err != nil {
		return out, 0, fmt.Errorf("decode sandbox job trigger matrix: %w", err)
	}
	if len(out.Matrix) == 0 {
		out.Matrix = nil
	}
	var changes api.SandboxChanges
	if err := json.Unmarshal(row.Changes, &changes); err != nil {
		return out, 0, fmt.Errorf("decode sandbox job trigger changes: %w", err)
	}
	if len(changes.Include)+len(changes.Exclude) > 0 {
		out.Changes = &changes
	}
	if row.ScheduleCron != "" {
		out.Schedule = &api.SandboxJobSchedule{Cron: row.ScheduleCron, Timezone: row.ScheduleTimezone, Branch: row.ScheduleBranch,
			NextRunAt: optTime(row.ScheduleNextAt), LastError: row.ScheduleError}
	}
	return out, row.RepositoryID, nil
}

// PutSandboxJobTrigger replaces the definition's trigger. limit
// caps the account's triggers; replacing one never counts against it.
// repositoryID is GitHub's own ID, which survives a rename or a transfer. The
// caller has set a schedule's next run.
func (s *Store) PutSandboxJobTrigger(ctx context.Context, account, name string, repositoryID int64, t api.SandboxJobTrigger, limit int) error {
	if prob := t.Validate(); prob != nil {
		return prob
	}
	matrix := []byte("{}")
	if len(t.Matrix) > 0 {
		var err error
		if matrix, err = json.Marshal(t.Matrix); err != nil {
			return fmt.Errorf("encode sandbox job trigger matrix: %w", err)
		}
	}
	changes := []byte("{}")
	if t.Changes != nil {
		var err error
		if changes, err = json.Marshal(t.Changes); err != nil {
			return fmt.Errorf("encode sandbox job trigger changes: %w", err)
		}
	}
	schedule := sqlc.PutSandboxJobTriggerParams{}
	if c := t.Schedule; c != nil {
		if c.NextRunAt == nil {
			return errors.New("sandbox job schedule has no next run")
		}
		schedule.ScheduleCron, schedule.ScheduleTimezone, schedule.ScheduleBranch, schedule.ScheduleNextAt = c.Cron, c.Timezone, c.Branch, pgTime(*c.NextRunAt)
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
			ScheduleCron: schedule.ScheduleCron, ScheduleTimezone: schedule.ScheduleTimezone, ScheduleBranch: schedule.ScheduleBranch, ScheduleNextAt: schedule.ScheduleNextAt, Matrix: matrix, Workflow: t.Workflow, Changes: changes, MergeResult: t.MergeResult, SkipFailureEmail: t.SkipFailureEmail, AllowSecrets: t.AllowSecrets,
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
