package agents

import (
	"context"
	"errors"
	"fmt"

	"github.com/jackc/pgx/v5"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/state/agents/sqlc"
)

// Exec sessions (ADR-20261207200000): gregale_sandbox drives a session with
// the browser's action rows, one exec kind per call. The session's first
// action lists its workspace once it is ready, which tells the agent what
// it booted with; that kind also marks the session as gregale_sandbox's
// (SandboxThread.Exec).

// ExecOpen is what a gregale_sandbox open asks for: what the session boots
// (one of a preset, the account's template or a public image; the first
// preset when none is named), its network mode, RAM and lifetime.
type ExecOpen struct {
	CheckpointID  string
	WorkspaceFork bool
	Preset        string
	Image         string
	Template      string
	Network       string
	RAMMB         int
	LifetimeS     int
	// Credentials are brokered secret group values (ADR-20261208174206 §8).
	Credentials []api.SandboxCredential
}

// ExecSessionForCall is the session a tool call already opened; found is
// false when it opened none. A retried open with credentials finds it
// before secretd seals the values again (ADR-20261208174206 §8).
func (s *Store) ExecSessionForCall(ctx context.Context, accountID string, call SandboxTaskCall) (sb Sandbox, found bool, err error) {
	if !isUUID(call.EndpointID) || call.ThreadID == "" || call.ToolCallID == "" {
		return Sandbox{}, false, errors.New("exec session for call: incomplete call")
	}
	row, err := s.q.SandboxActionByCall(ctx, s.pool, sqlc.SandboxActionByCallParams{EndpointID: call.EndpointID,
		ThreadID: call.ThreadID, ToolCallID: call.ToolCallID})
	if errors.Is(err, pgx.ErrNoRows) {
		return Sandbox{}, false, nil
	}
	if err != nil {
		return Sandbox{}, false, fmt.Errorf("read sandbox action: %w", err)
	}
	sb, err = s.Sandbox(ctx, accountID, row.SessionID)
	if errors.Is(err, ErrNotFound) {
		return Sandbox{}, false, nil
	}
	return sb, err == nil, err
}

// CreateExecSession admits a gregale_sandbox session for a tool call with
// its first action, a file_list of the workspace. A retried call finds the
// session its first try created.
func (s *Store) CreateExecSession(ctx context.Context, a SandboxAdmission, call SandboxTaskCall) (sb Sandbox, existing bool, err error) {
	if a.Browser || a.DesktopResolution != "" || a.Task != nil {
		return Sandbox{}, false, errors.New("create exec session: a browser, desktop or task session")
	}
	args := SandboxActionArgs{Exec: &api.SandboxExecAction{}, CheckpointID: a.WorkspaceSnapshotID, WorkspaceFork: a.WorkspaceFork}
	return s.createActionSession(ctx, a, api.SandboxExecActionFileList, args, call)
}
