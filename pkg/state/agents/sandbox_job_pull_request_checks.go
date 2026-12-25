package agents

import (
	"context"
	"errors"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/state/agents/sqlc"
)

// ErrSandboxJobPullRequestCheckLost means another githubd leased the Check.
var ErrSandboxJobPullRequestCheckLost = errors.New("sandbox job pull request Check was claimed again")

const SandboxJobPullRequestDone = "done"

// SandboxJobPullRequestCheck is a leased GitHub Check with the run it reports.
// Only githubd writes it.
type SandboxJobPullRequestCheck struct {
	RunID, AccountID, Definition string
	Repository                   string
	InstallationID               int64
	Event, HeadSHA, Matrix       string
	Workflow, WorkflowRunID      string
	State, Result, Reason, JobID string
	Revision                     int

	// ID is GitHub's Check ID, or zero. Number counts the run's Checks: a
	// commit that runs again after a verdict gets a new one.
	ID     int64
	Number int
	// Completed and Delivered describe what GitHub last accepted.
	Completed bool
	Delivered string
	// Restarted means the run started over since GitHub got its result.
	Restarted bool
	Attempts  int

	version, claim string
}

// ClaimSandboxJobPullRequestCheck leases the next Check whose run changed.
// Without start it only continues Checks githubd already follows.
func (s *Store) ClaimSandboxJobPullRequestCheck(ctx context.Context, start bool) (SandboxJobPullRequestCheck, error) {
	row, err := s.q.ClaimSandboxJobPullRequestCheck(ctx, s.pool, sqlc.ClaimSandboxJobPullRequestCheckParams{
		Start: start, DiscoverHours: api.SandboxJobCheckDiscoverHours, ClaimSeconds: api.SandboxJobCheckClaimSeconds,
	})
	if errors.Is(err, pgx.ErrNoRows) {
		return SandboxJobPullRequestCheck{}, ErrNotFound
	}
	if err != nil {
		return SandboxJobPullRequestCheck{}, err
	}
	return SandboxJobPullRequestCheck{
		RunID: row.ID, AccountID: row.AccountID, Definition: row.Name, Repository: row.Repository, InstallationID: row.InstallationID,
		Event: row.Event, HeadSHA: row.HeadSha, Matrix: row.Matrix, Workflow: row.Workflow, WorkflowRunID: row.WorkflowRunID, State: row.State, Result: row.Result, Reason: row.Reason, JobID: row.JobID, Revision: int(row.Revision),
		ID: row.CheckID, Number: int(row.Number), Completed: row.Completed, Restarted: row.Restarted, Delivered: row.Delivered, Attempts: int(row.Attempts),
		version: row.Version, claim: row.Claim,
	}, nil
}

func pullRequestCheckWrite(rows int64, err error) error {
	if err == nil && rows == 0 {
		return ErrSandboxJobPullRequestCheckLost
	}
	return err
}

// RenewSandboxJobPullRequestCheck starts the run's next Check. Call it before
// the create, so a lost answer cannot leave two Checks with one number.
func (s *Store) RenewSandboxJobPullRequestCheck(ctx context.Context, c SandboxJobPullRequestCheck) (SandboxJobPullRequestCheck, error) {
	err := pullRequestCheckWrite(s.q.RenewSandboxJobPullRequestCheck(ctx, s.pool, sqlc.RenewSandboxJobPullRequestCheckParams{ID: c.RunID, Claim: c.claim}))
	c.Number, c.ID, c.Completed, c.Restarted, c.Delivered = c.Number+1, 0, false, false, ""
	return c, err
}

// SaveSandboxJobPullRequestCheck records what GitHub accepted and ends the
// lease. The Check is due again when its run changes.
func (s *Store) SaveSandboxJobPullRequestCheck(ctx context.Context, c SandboxJobPullRequestCheck) error {
	return pullRequestCheckWrite(s.q.SaveSandboxJobPullRequestCheck(ctx, s.pool, sqlc.SaveSandboxJobPullRequestCheckParams{
		ID: c.RunID, Claim: c.claim, Version: c.version, CheckID: c.ID, Completed: c.Completed, Delivered: c.Delivered,
		Settled: c.State == SandboxJobPullRequestDone, DelaySeconds: api.SandboxJobCheckIntervalSeconds,
	}))
}

// DelaySandboxJobPullRequestCheck counts a failed attempt and ends the lease.
func (s *Store) DelaySandboxJobPullRequestCheck(ctx context.Context, c SandboxJobPullRequestCheck, delay time.Duration) error {
	return pullRequestCheckWrite(s.q.DelaySandboxJobPullRequestCheck(ctx, s.pool, sqlc.DelaySandboxJobPullRequestCheckParams{
		ID: c.RunID, Claim: c.claim, DelaySeconds: int32(delay / time.Second),
	}))
}
