package agents

import (
	"context"
	"errors"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/state/agents/sqlc"
)

// SandboxJobScheduleMissed means a due run started nothing within the time a
// late one may still start.
const SandboxJobScheduleMissed = "missed"

// SandboxJobDueSchedule is one trigger's claimed slot.
type SandboxJobDueSchedule struct {
	AccountID, Definition string
	Repository            string
	RepositoryID          int64
	InstallationID        int64
	Schedule              api.SandboxJobSchedule
	Due                   time.Time
	Late                  time.Duration
}

// ClaimSandboxJobSchedule leases the next due slot.
func (s *Store) ClaimSandboxJobSchedule(ctx context.Context) (SandboxJobDueSchedule, error) {
	row, err := s.q.ClaimSandboxJobSchedule(ctx, s.pool, api.SandboxJobPullRequestClaimSeconds)
	if errors.Is(err, pgx.ErrNoRows) {
		return SandboxJobDueSchedule{}, ErrNotFound
	}
	if err != nil {
		return SandboxJobDueSchedule{}, err
	}
	return SandboxJobDueSchedule{
		AccountID: row.AccountID, Definition: row.Name, Repository: row.Repository, RepositoryID: row.RepositoryID, InstallationID: row.InstallationID,
		Schedule: api.SandboxJobSchedule{Cron: row.ScheduleCron, Timezone: row.ScheduleTimezone, Branch: row.ScheduleBranch, LastError: row.ScheduleError},
		Due:      row.ScheduleNextAt.Time, Late: time.Duration(row.LateSeconds) * time.Second,
	}, nil
}

// StartSandboxJobSchedule records a run of the branch's head commit and moves
// the schedule to its next slot. A run of that commit that is still going
// stands for this one. It returns a LimitError when too many runs wait.
func (s *Store) StartSandboxJobSchedule(ctx context.Context, due SandboxJobDueSchedule, headSHA string, next time.Time) error {
	return s.locked(ctx, due.AccountID, func(tx pgx.Tx) error {
		if err := s.advanceSandboxJobSchedule(ctx, tx, due, next, ""); err != nil {
			return err
		}
		trigger, err := s.q.GetSandboxJobTrigger(ctx, tx, sqlc.GetSandboxJobTriggerParams{AccountID: due.AccountID, Name: due.Definition})
		if err != nil {
			return err
		}
		matched, err := matchedSandboxJobTrigger(due.Definition, trigger.Workflow, trigger.Matrix)
		if err != nil {
			return err
		}
		waiting, err := s.q.CountWaitingSandboxJobPullRequestRuns(ctx, tx, due.AccountID)
		if err != nil {
			return err
		}
		if int(waiting)+len(matched.combinations) > api.SandboxJobPullRequestRunsWaitingMax {
			return &LimitError{Limit: SandboxJobPullRequestRunLimit, Max: api.SandboxJobPullRequestRunsWaitingMax, Observed: int(waiting) + len(matched.combinations)}
		}
		for _, combination := range matched.combinations {
			if err := s.q.RecordSandboxJobPullRequestRun(ctx, tx, sqlc.RecordSandboxJobPullRequestRunParams{
				AccountID: due.AccountID, Name: due.Definition, Repository: due.Repository, RepositoryID: due.RepositoryID, InstallationID: due.InstallationID,
				Event: SandboxJobEventSchedule, Branch: due.Schedule.Branch, HeadSha: headSHA, Matrix: combination, Workflow: matched.workflow, Repeatable: repeatablePullRequestReasons,
			}); err != nil {
				return err
			}
		}
		return nil
	})
}

// SkipSandboxJobSchedule moves the schedule to its next slot without a run.
func (s *Store) SkipSandboxJobSchedule(ctx context.Context, due SandboxJobDueSchedule, next time.Time, reason string) error {
	return s.advanceSandboxJobSchedule(ctx, s.pool, due, next, reason)
}

func (s *Store) advanceSandboxJobSchedule(ctx context.Context, db sqlc.DBTX, due SandboxJobDueSchedule, next time.Time, reason string) error {
	return pullRequestRunWrite(s.q.AdvanceSandboxJobSchedule(ctx, db, sqlc.AdvanceSandboxJobScheduleParams{
		AccountID: due.AccountID, Name: due.Definition, RepositoryID: due.RepositoryID, Branch: due.Schedule.Branch,
		DueAt: pgTime(due.Due), NextAt: pgTime(next), Error: reason,
	}))
}

// DelaySandboxJobSchedule tries the same slot again later.
func (s *Store) DelaySandboxJobSchedule(ctx context.Context, due SandboxJobDueSchedule, delay time.Duration, reason string) error {
	return s.q.DelaySandboxJobSchedule(ctx, s.pool, sqlc.DelaySandboxJobScheduleParams{
		AccountID: due.AccountID, Name: due.Definition, DueAt: pgTime(due.Due), DelaySeconds: int32(delay / time.Second), Error: reason,
	})
}
