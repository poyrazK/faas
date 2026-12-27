package agents

// adr: 20261227155200 — exit snapshots: an ephemeral session created with
// snapshot_on_exit has its disk captured as it closes, and the capture is
// kept as a checkpoint that expires.

import (
	"context"
	"errors"
	"fmt"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgtype"

	"github.com/onebox-faas/faas/pkg/state/agents/sqlc"
)

// SandboxExitCheckpointName names a session's exit snapshot.
func SandboxExitCheckpointName(sessionID string) string { return "exit-" + sessionID }

// SandboxExitSnapshot is the disk vmmd captured as a held session closed.
type SandboxExitSnapshot struct {
	AccountID  string
	SessionID  string
	LeaseToken string
	Capture    SandboxCapture
	// Max is the plan's SandboxCheckpointsMax, checked under the account's
	// agent lock.
	Max int
	// Retention is how long the checkpoint is kept.
	Retention time.Duration
}

// RecordSandboxExitSnapshot keeps the capture as a saving checkpoint and
// names it on the session, whole or not at all. At the plan's cap it is a
// *LimitError and nothing else is deleted.
func (s *Store) RecordSandboxExitSnapshot(ctx context.Context, e SandboxExitSnapshot) (string, error) {
	var id string
	err := s.locked(ctx, e.AccountID, func(tx pgx.Tx) error {
		n, err := s.q.CountSandboxCheckpoints(ctx, tx, e.AccountID)
		if err != nil {
			return fmt.Errorf("count checkpoints: %w", err)
		}
		if int(n) >= e.Max {
			return &LimitError{Limit: "SandboxCheckpointsMax", Max: e.Max, Observed: int(n) + 1}
		}
		c := e.Capture
		held, err := s.q.InsertSandboxExitCapture(ctx, tx, sqlc.InsertSandboxExitCaptureParams{CaptureID: c.ID, NodeID: c.NodeID,
			StorageKey: c.StorageKey, VmstateStorageKey: c.VMStateStorageKey, FcVersion: c.FCVersion, SessionID: e.SessionID,
			LeaseToken: e.LeaseToken})
		if err != nil {
			return fmt.Errorf("insert exit capture: %w", err)
		}
		if held == 0 {
			return ErrLeaseLost
		}
		id, err = s.q.InsertSandboxExitCheckpoint(ctx, tx, sqlc.InsertSandboxExitCheckpointParams{Name: SandboxExitCheckpointName(e.SessionID),
			CaptureID: c.ID, ExpiresAt: pgtype.Timestamptz{Time: time.Now().Add(e.Retention), Valid: true}, SessionID: e.SessionID})
		if errors.Is(err, pgx.ErrNoRows) {
			return ErrCheckpointExists
		}
		if err != nil {
			return fmt.Errorf("insert exit checkpoint: %w", err)
		}
		return s.setExitSnapshot(ctx, tx, e.SessionID, e.LeaseToken, id, "")
	})
	if err != nil {
		return "", err
	}
	return id, nil
}

// FailSandboxExitSnapshot records why a held session's exit snapshot was not
// kept. A session that did not ask, or already has a result, is left as is.
func (s *Store) FailSandboxExitSnapshot(ctx context.Context, sessionID, token, code string) error {
	return s.setExitSnapshot(ctx, s.pool, sessionID, token, "", code)
}

func (s *Store) setExitSnapshot(ctx context.Context, db sqlc.DBTX, sessionID, token, checkpointID, code string) error {
	if _, err := s.q.SetSandboxExitSnapshot(ctx, db, sqlc.SetSandboxExitSnapshotParams{SessionID: sessionID, LeaseToken: token,
		CheckpointID: checkpointID, Error: code}); err != nil {
		return fmt.Errorf("record exit snapshot: %w", err)
	}
	return nil
}
