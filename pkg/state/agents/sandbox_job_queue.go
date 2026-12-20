package agents

import (
	"context"
	"encoding/json"
	"errors"

	"github.com/jackc/pgx/v5"
	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/state/agents/sqlc"
)

// A held session is still queued for quota, snapshot retention and key
// revocation purposes. Neither agentd nor a job worker may claim it yet.
func (j SandboxJob) mayBeWaiting() bool {
	c := j.Request.Concurrency
	return j.State == api.SandboxJobQueued && j.Progress.Queue == nil && c != nil && c.Waits()
}

// Load positions in one pass even for a full page of waiting jobs.
func (s *Store) waitPositions(ctx context.Context, db sqlc.DBTX, account string) (map[string]*api.SandboxJobQueue, error) {
	rows, err := s.q.SandboxJobWaitPositions(ctx, db, account)
	if err != nil {
		return nil, err
	}
	positions := make(map[string]*api.SandboxJobQueue, len(rows))
	for _, row := range rows {
		positions[row.JobID] = &api.SandboxJobQueue{Deadline: row.Deadline.Time.UTC(), Position: int(row.QueuePosition)}
	}
	return positions, nil
}

func (s *Store) loadJobQueue(ctx context.Context, db sqlc.DBTX, j *SandboxJob) error {
	if !j.mayBeWaiting() {
		return nil
	}
	positions, err := s.waitPositions(ctx, db, j.AccountID)
	if err == nil {
		j.Progress.Queue = positions[j.ID]
	}
	return err
}

// maxJobQueueMoves caps the waiters one cleanup tick handles, so a burst of
// timeouts cannot hold a tick open for long. The rest go next tick.
const maxJobQueueMoves = 100

// Handle every due waiter in one cleanup tick, across all accounts, oldest
// ticket first. Replicas may choose the same candidates, so recheck the
// ticket and the active job under the account admission lock. A failure on
// one waiter does not stop the others.
func (s *Store) advanceJobQueue(ctx context.Context) error {
	due, err := s.q.DueSandboxJobWaiters(ctx, s.pool, maxJobQueueMoves)
	if err != nil {
		return err
	}
	var errs []error
	for _, next := range due {
		if ctx.Err() != nil {
			errs = append(errs, ctx.Err())
			break
		}
		if err := s.moveJobWaiter(ctx, next); err != nil {
			errs = append(errs, err)
		}
	}
	return errors.Join(errs...)
}

func (s *Store) moveJobWaiter(ctx context.Context, next sqlc.DueSandboxJobWaitersRow) error {
	return s.locked(ctx, next.AccountID, func(tx pgx.Tx) error {
		w, err := s.q.LockSandboxJobWaiter(ctx, tx, sqlc.LockSandboxJobWaiterParams{AccountID: next.AccountID, JobID: next.JobID})
		if errors.Is(err, pgx.ErrNoRows) {
			return nil
		}
		if err != nil {
			return err
		}
		reason := "released"
		switch {
		case !w.ObservedAt.Time.Before(w.Deadline.Time):
			reason = "timeout"
		case w.State != SandboxQueued:
			reason = "session_closed"
		default:
			head, err := s.q.PendingSandboxJobGroup(ctx, tx, sqlc.PendingSandboxJobGroupParams{AccountID: next.AccountID, GroupName: next.GroupName})
			if err != nil {
				return err
			}
			if head.JobID != next.JobID {
				return nil
			}
			_, err = s.q.ActiveSandboxJobGroup(ctx, tx, sqlc.ActiveSandboxJobGroupParams{AccountID: next.AccountID, GroupName: next.GroupName})
			if err == nil {
				return nil
			}
			if !errors.Is(err, pgx.ErrNoRows) {
				return err
			}
			n, err := s.q.ReleaseWaitingSandboxSession(ctx, tx, next.JobID)
			if err != nil {
				return err
			}
			if n == 0 {
				reason = "timeout"
			}
		}
		_, err = s.finishJobWait(ctx, tx, next.AccountID, w, reason)
		return err
	})
}

// The caller holds the account lock. If replacing a job, a failed admission
// rolls this cancellation back together with the attempted replacement.
func (s *Store) stopWaitingJob(ctx context.Context, tx pgx.Tx, account, id, reason string) (SandboxJob, error) {
	w, err := s.q.LockSandboxJobWaiter(ctx, tx, sqlc.LockSandboxJobWaiterParams{AccountID: account, JobID: id})
	if err != nil {
		return SandboxJob{}, err
	}
	return s.finishJobWait(ctx, tx, account, w, reason)
}

func (s *Store) finishJobWait(ctx context.Context, tx pgx.Tx, account string, w sqlc.LockSandboxJobWaiterRow, reason string) (SandboxJob, error) {
	at := w.ObservedAt.Time.UTC()
	p := SandboxJobProgress{Queue: &api.SandboxJobQueue{Deadline: w.Deadline.Time.UTC(), EndedAt: &at, Reason: reason}}
	state := api.SandboxJobQueued
	if reason != "released" {
		if _, err := s.q.CloseQueuedSandboxSession(ctx, tx, sqlc.CloseQueuedSandboxSessionParams{AccountID: account, SessionID: w.SandboxID}); err != nil {
			return SandboxJob{}, err
		}
		state = api.SandboxJobCancelled
		p.Outcome = &api.SandboxJobOutcome{Category: api.SandboxJobOutcomeCancelled, CommandStatus: api.SandboxJobCommandNotStarted, RetryDisposition: api.SandboxJobRetryNotRecommended}
		if reason == "timeout" {
			state = api.SandboxJobFailed
			p.Outcome.Category = api.SandboxJobOutcomeSetup
			p.Failure = &api.SandboxJobFailure{Phase: api.SandboxJobPhaseWaiting, Code: api.CodeSandboxJobQueueTimeout, Message: "The job timed out waiting for its concurrency group.", NextAction: "Retry when the group is free or increase queue_timeout_seconds."}
		}
	}
	data, err := json.Marshal(p)
	if err != nil {
		return SandboxJob{}, err
	}
	return decodeSandboxJob(s.q.FinishSandboxJobWait(ctx, tx, sqlc.FinishSandboxJobWaitParams{AccountID: account, JobID: w.JobID, NewProgress: data, NewState: state, Cancelled: state == api.SandboxJobCancelled}))
}
