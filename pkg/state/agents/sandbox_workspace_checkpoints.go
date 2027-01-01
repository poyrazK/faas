package agents

import (
	"context"
	"fmt"
	"strings"
	"time"

	"github.com/jackc/pgx/v5/pgtype"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/state/agents/sqlc"
)

// WorkspaceCheckpoint describes one recorded /workspace archive. Fork uses
// only the original boot selector and shape, never its credentials.
type WorkspaceCheckpoint struct {
	ID        string    `json:"checkpoint_id"`
	SessionID string    `json:"session_id"`
	Bytes     int64     `json:"bytes"`
	SHA256    string    `json:"sha256"`
	CreatedAt time.Time `json:"created_at"`
	ExpiresAt time.Time `json:"expires_at"`
	Boot      ExecOpen  `json:"-"`
}

// WorkspaceCheckpoints returns a single named checkpoint or one page plus
// a lookahead row. Callers cannot use an unrelated snapshot as a cursor.
func (s *Store) WorkspaceCheckpoints(ctx context.Context, accountID string, call SandboxTaskCall, id, before string) ([]WorkspaceCheckpoint, error) {
	return s.workspaceCheckpoints(ctx, s.pool, accountID, call, id, before)
}

func (s *Store) workspaceCheckpoints(ctx context.Context, db sqlc.DBTX, accountID string, call SandboxTaskCall, id, before string) ([]WorkspaceCheckpoint, error) {
	rows, err := s.q.AgentWorkspaceCheckpoints(ctx, db, sqlc.AgentWorkspaceCheckpointsParams{
		AccountID: accountID, EndpointID: call.EndpointID, ThreadID: call.ThreadID,
		CallerIssuedAt: pgtype.Timestamptz{Time: call.IssuedAt, Valid: true},
		CheckpointID:   id, BeforeID: before, PageSize: api.SandboxCheckpointPageSize + 1,
	})
	if err != nil {
		return nil, fmt.Errorf("read workspace checkpoints: %w", err)
	}
	if id != "" && len(rows) == 0 {
		return nil, ErrSnapshotUnavailable
	}
	out := make([]WorkspaceCheckpoint, 0, len(rows))
	for _, r := range rows {
		boot := ExecOpen{Network: r.NetworkMode, RAMMB: int(r.RamMb)}
		switch {
		case r.Template != "":
			boot.Template = r.Template
		case strings.HasPrefix(r.Image, api.SandboxTemplateRefPrefix):
			// The template was deleted; opening it says so.
			boot.Template = strings.TrimPrefix(r.Image, api.SandboxTemplateRefPrefix)
		case r.Image != "":
			boot.Image = r.Image
		default:
			boot.Preset = r.Preset
		}
		out = append(out, WorkspaceCheckpoint{ID: r.ID, SessionID: r.SessionID, Bytes: r.Bytes, SHA256: r.Sha256,
			CreatedAt: r.CreatedAt.Time.UTC(), ExpiresAt: r.ExpiresAt.Time.UTC(), Boot: boot})
	}
	return out, nil
}
