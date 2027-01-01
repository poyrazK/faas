package agents

import (
	"context"
	"errors"
	"fmt"
	"time"

	"github.com/jackc/pgx/v5"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/state/agents/sqlc"
)

// A version with checkpoints also keeps a run's workspace as it was before
// each model call (ADR-20261224211500). Each checkpoint holds what changed
// since the one before, so going back to a step needs all of them up to it.

// SavedCheckpoint is one checkpoint's archive, stored at Key.
type SavedCheckpoint struct {
	Step    int
	Key     string
	SHA256  string
	Bytes   int64
	Session bool
	// Checkout is set for step 0 when it holds only what changed since the
	// run's checkout.
	Checkout *CheckoutArchive
}

// Rewind is the step a claimed run goes back to, and the checkpoints that
// lead there, first to last. None: they are gone.
type Rewind struct {
	Step        int
	Checkpoints []SavedCheckpoint
}

// ExpiredCheckpoint is a checkpoint to delete. ImageKey is empty when no
// input image was made for its step.
type ExpiredCheckpoint struct {
	RunID         string
	Attempt, Step int
	Key, ImageKey string
}

// RunSteps are the steps a run can be taken back to, in order. ExpiresAt is
// when they are deleted, and Stopped why the run took no more checkpoints
// before it ended.
type RunSteps struct {
	Steps     []int
	ExpiresAt time.Time
	Stopped   string
}

// RunSteps reads the steps a run can be taken back to.
func (s *Store) RunSteps(ctx context.Context, accountID, runID string) (RunSteps, error) {
	rows, err := s.q.ListAgentRunSteps(ctx, s.pool, sqlc.ListAgentRunStepsParams{RunID: runID, AccountID: accountID})
	if err != nil {
		return RunSteps{}, fmt.Errorf("list the run's steps: %w", err)
	}
	stopped, err := s.q.GetAgentRunCheckpointsStopped(ctx, s.pool, sqlc.GetAgentRunCheckpointsStoppedParams{RunID: runID, AccountID: accountID})
	if err != nil {
		return RunSteps{}, fmt.Errorf("read why the run's checkpoints stopped: %w", err)
	}
	out := RunSteps{Stopped: stopped}
	for _, r := range rows {
		out.Steps, out.ExpiresAt = append(out.Steps, int(r.Step)), r.ExpiresAt.Time
	}
	return out, nil
}

// ToolCallsAfterStep counts the tool calls a run finished after a step:
// what going back to the step does not undo. It is nil when the run's
// timeline cannot tell.
func (s *Store) ToolCallsAfterStep(ctx context.Context, accountID, runID string, step int) (*int64, error) {
	row, err := s.q.CountAgentRunToolCallsAfterStep(ctx, s.pool, sqlc.CountAgentRunToolCallsAfterStepParams{RunID: runID, AccountID: accountID, Step: int32(step)})
	if errors.Is(err, pgx.ErrNoRows) || err == nil && !row.Known {
		return nil, nil
	}
	if err != nil {
		return nil, fmt.Errorf("count the run's tool calls after a step: %w", err)
	}
	return &row.Calls, nil
}

// ReserveCheckpoint records the object a checkpoint is about to be written
// to. A run's first one expires those of the account's oldest runs past its
// plan's count. It returns ErrLeaseLost once token no longer holds the run.
func (s *Store) ReserveCheckpoint(ctx context.Context, accountID, runID, token string, cp SavedCheckpoint) error {
	return pgx.BeginFunc(ctx, s.pool, func(tx pgx.Tx) error {
		checkoutSHA256, checkoutBytes := cp.Checkout.columns()
		n, err := s.q.ReserveAgentRunCheckpoint(ctx, tx, sqlc.ReserveAgentRunCheckpointParams{RunID: runID, AccountID: accountID, LeaseToken: token,
			Step: int32(cp.Step), StorageKey: cp.Key, Sha256: cp.SHA256, SizeBytes: cp.Bytes, HasSession: cp.Session,
			RetentionDays: api.AgentRunWorkspaceRetentionDays, CheckoutSha256: checkoutSHA256, CheckoutBytes: checkoutBytes})
		if err := fenced(n, err, "reserve run checkpoint"); err != nil || cp.Step != 0 {
			return err
		}
		kept, err := s.workspacesKept(ctx, tx, accountID)
		if err != nil {
			return err
		}
		if err := s.q.ExpireExtraAgentRunCheckpoints(ctx, tx, sqlc.ExpireExtraAgentRunCheckpointsParams{AccountID: accountID, Kept: kept}); err != nil {
			return fmt.Errorf("expire older checkpoints: %w", err)
		}
		return nil
	})
}

// KeepCheckpoint records that a checkpoint an attempt reserved is stored.
func (s *Store) KeepCheckpoint(ctx context.Context, accountID, runID string, attempt, step int) error {
	n, err := s.q.KeepAgentRunCheckpoint(ctx, s.pool, sqlc.KeepAgentRunCheckpointParams{RunID: runID, AccountID: accountID, Attempt: int32(attempt), Step: int32(step)})
	return oneCheckpoint(n, err, "keep run checkpoint")
}

// ReserveRewindImage records the object the input image of a step is about
// to be written to.
func (s *Store) ReserveRewindImage(ctx context.Context, accountID, runID string, step int, key string) error {
	n, err := s.q.ReserveAgentRunRewindImage(ctx, s.pool, sqlc.ReserveAgentRunRewindImageParams{RunID: runID, AccountID: accountID,
		Step: int32(step), ImageKey: key})
	return oneCheckpoint(n, err, "reserve rewind image")
}

// KeepRewindImage records that a step's input image is stored, so the next
// run that goes back there uses it as it is.
func (s *Store) KeepRewindImage(ctx context.Context, accountID, runID string, step int, sha256 string, bytes int64) error {
	n, err := s.q.KeepAgentRunRewindImage(ctx, s.pool, sqlc.KeepAgentRunRewindImageParams{RunID: runID, AccountID: accountID,
		Step: int32(step), Sha256: sha256, SizeBytes: bytes})
	return oneCheckpoint(n, err, "keep rewind image")
}

func oneCheckpoint(n int64, err error, op string) error {
	if err != nil {
		return fmt.Errorf("%s: %w", op, err)
	}
	if n != 1 {
		return fmt.Errorf("%s: %w", op, ErrCheckpointUnavailable)
	}
	return nil
}

// ExpiredCheckpoints lists up to api.AgentRunWorkspacePruneBatch expired
// checkpoints that no unfinished run goes back to.
func (s *Store) ExpiredCheckpoints(ctx context.Context) ([]ExpiredCheckpoint, error) {
	rows, err := s.q.ListExpiredAgentRunCheckpoints(ctx, s.pool, api.AgentRunWorkspacePruneBatch)
	if err != nil {
		return nil, fmt.Errorf("list expired checkpoints: %w", err)
	}
	out := make([]ExpiredCheckpoint, 0, len(rows))
	for _, r := range rows {
		out = append(out, ExpiredCheckpoint{RunID: r.RunID, Attempt: int(r.Attempt), Step: int(r.Step), Key: r.StorageKey, ImageKey: r.ImageKey})
	}
	return out, nil
}

// DeleteCheckpoint forgets a checkpoint whose objects are gone.
func (s *Store) DeleteCheckpoint(ctx context.Context, cp ExpiredCheckpoint) error {
	if err := s.q.DeleteAgentRunCheckpoint(ctx, s.pool, sqlc.DeleteAgentRunCheckpointParams{RunID: cp.RunID, Attempt: int32(cp.Attempt), Step: int32(cp.Step)}); err != nil {
		return fmt.Errorf("delete run checkpoint: %w", err)
	}
	return nil
}

func (s *Store) checkpointAvailable(ctx context.Context, tx pgx.Tx, a Admission) (bool, error) {
	if *a.FromStep < 0 || *a.FromStep > maxStep {
		return false, nil
	}
	ok, err := s.q.AgentRunCheckpointAvailable(ctx, tx, sqlc.AgentRunCheckpointAvailableParams{RunID: a.ContinueFrom, AccountID: a.AccountID,
		Step: int32(*a.FromStep)})
	if err != nil {
		return false, fmt.Errorf("read the run's checkpoints: %w", err)
	}
	return ok, nil
}

// maxStep keeps a step within its column.
const maxStep = 1<<31 - 1

// rewind reads what a claimed run goes back to.
func (s *Store) rewind(ctx context.Context, tx pgx.Tx, accountID, fromRunID string, step int) (*Continuation, error) {
	rows, err := s.q.ListAgentRunCheckpointsTo(ctx, tx, sqlc.ListAgentRunCheckpointsToParams{RunID: fromRunID, AccountID: accountID, Step: int32(step)})
	if err != nil {
		return nil, fmt.Errorf("read the run's checkpoints: %w", err)
	}
	c := &Continuation{FromRunID: fromRunID, Rewind: &Rewind{Step: step}}
	if len(rows) == 0 || rows[0].Step != 0 || int(rows[len(rows)-1].Step) != step {
		return c, nil
	}
	saved := make([]SavedCheckpoint, 0, len(rows))
	for _, r := range rows {
		if r.Status != "kept" {
			return c, nil
		}
		saved = append(saved, SavedCheckpoint{Step: int(r.Step), Key: r.StorageKey, SHA256: r.Sha256, Bytes: r.SizeBytes, Session: r.HasSession,
			Checkout: checkoutArchive(r.CheckoutSha256, r.CheckoutBytes)})
	}
	last := rows[len(rows)-1]
	c.Rewind.Checkpoints, c.Session, c.Checkout = saved, last.HasSession, saved[0].Checkout
	if last.ImageSha256 != "" {
		c.Key, c.SHA256, c.Bytes = last.ImageKey, last.ImageSha256, last.ImageBytes
	}
	return c, nil
}
