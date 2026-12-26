package agents

// An agent run's tool calls through the capability gateway
// (ADR-20261027090016 amendment 4). outboundd verifies the run and applies
// its policy and budget; apid, which owns sandbox sessions, checks the run's
// lease again here and links the session it admits to the run and the call.

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"

	"github.com/jackc/pgx/v5"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/state/agents/sqlc"
)

// ErrRunNotRunning means no run is running under the caller's lease: it
// ended, was cancelled, or the lease is another's.
var ErrRunNotRunning = errors.New("agents: run is not running under this lease")

// RunCaller identifies an agent run and agentd's lease on it, as the
// capability gateway verified them. LeaseToken is internal capability
// material: it is never logged and never reaches a guest.
type RunCaller struct {
	AccountID    string
	RunID        string
	LeaseToken   string
	TenantID     string
	AgentID      string
	AgentVersion int
}

func (c RunCaller) valid() bool {
	return isUUID(c.AccountID) && isUUID(c.RunID) && isUUID(c.LeaseToken) && isUUID(c.AgentID) && c.AgentVersion >= 1 &&
		(c.TenantID == "" || isUUID(c.TenantID))
}

// RunToolCall is the gateway tool call a sandbox session answers.
type RunToolCall struct {
	Run    RunCaller
	CallID string
	Tool   string
}

// RunCapabilityPolicy is the capability policy of the run's agent version,
// nil when it has none. ok is false unless the run is running under the
// caller's lease, so a cancelled or finished run admits nothing more.
func (s *Store) RunCapabilityPolicy(ctx context.Context, run RunCaller) (policy *api.AgentCapabilityPolicy, ok bool, err error) {
	if !run.valid() {
		return nil, false, nil
	}
	raw, err := s.q.RunCapabilityPolicy(ctx, s.pool, sqlc.RunCapabilityPolicyParams{RunID: run.RunID, AccountID: run.AccountID,
		LeaseToken: run.LeaseToken, AgentID: run.AgentID, AgentVersion: int32(run.AgentVersion), TenantID: run.TenantID})
	if errors.Is(err, pgx.ErrNoRows) {
		return nil, false, nil
	}
	if err != nil {
		return nil, false, fmt.Errorf("read run capability policy: %w", err)
	}
	if len(raw) == 0 {
		return nil, true, nil
	}
	policy = &api.AgentCapabilityPolicy{}
	if err := json.Unmarshal(raw, policy); err != nil {
		return nil, false, fmt.Errorf("decode capability policy: %w", err)
	}
	return policy, true, nil
}

// RunTainted reports whether the run has read content an outsider may have
// written (ADR-20261027090016 amendment 5).
func (s *Store) RunTainted(ctx context.Context, accountID, runID string) (bool, error) {
	if !isUUID(accountID) || !isUUID(runID) {
		return false, ErrNotFound
	}
	tainted, err := s.q.RunTainted(ctx, s.pool, sqlc.RunTaintedParams{RunID: runID, AccountID: accountID})
	if errors.Is(err, pgx.ErrNoRows) {
		return false, ErrNotFound
	}
	if err != nil {
		return false, fmt.Errorf("read run taint: %w", err)
	}
	return tainted, nil
}

// CreateRunSandboxTask admits a task session linked to a run's gateway
// call. A call already linked returns its session with existing set, so a
// retried call admits nothing more. The link is written only while the run
// is still running under the caller's lease; otherwise nothing is admitted
// and the error is ErrRunNotRunning.
func (s *Store) CreateRunSandboxTask(ctx context.Context, a SandboxAdmission, call RunToolCall) (sb Sandbox, existing bool, err error) {
	if !call.Run.valid() || call.Run.AccountID != a.AccountID || call.CallID == "" || call.Tool == "" {
		return Sandbox{}, false, errors.New("create run sandbox task: incomplete call")
	}
	return s.createLinkedSandboxTask(ctx, a, sandboxTaskLink{
		find: func(tx pgx.Tx) (string, error) {
			return s.q.RunSandboxTaskCallByCall(ctx, tx, sqlc.RunSandboxTaskCallByCallParams{RunID: call.Run.RunID,
				AccountID: a.AccountID, CallID: call.CallID})
		},
		insert: func(tx pgx.Tx, id string) error {
			n, err := s.q.InsertRunSandboxTaskCall(ctx, tx, sqlc.InsertRunSandboxTaskCallParams{SandboxID: id, AccountID: a.AccountID,
				RunID: call.Run.RunID, LeaseToken: call.Run.LeaseToken, CallID: call.CallID, Tool: call.Tool})
			if err == nil && n == 0 {
				return ErrRunNotRunning
			}
			return err
		},
	})
}

// RunSandboxTask reads a task session that one of the run's gateway calls
// admitted. A session the run did not admit is ErrNotFound, whatever
// account owns it, so no ID a run sends can name another run's session.
func (s *Store) RunSandboxTask(ctx context.Context, accountID, runID, sandboxID string) (SandboxTaskResult, error) {
	if !isUUID(accountID) || !isUUID(runID) || !isUUID(sandboxID) {
		return SandboxTaskResult{}, ErrNotFound
	}
	row, err := s.q.GetRunSandboxTaskResult(ctx, s.pool, sqlc.GetRunSandboxTaskResultParams{SandboxID: sandboxID, RunID: runID,
		AccountID: accountID})
	if errors.Is(err, pgx.ErrNoRows) {
		return SandboxTaskResult{}, ErrNotFound
	}
	if err != nil {
		return SandboxTaskResult{}, fmt.Errorf("read run sandbox task: %w", err)
	}
	out := SandboxTaskResult{State: row.State, Kind: row.TaskKind, URL: row.TaskUrl, OutcomeCode: row.OutcomeCode,
		OutcomeMessage: row.OutcomeMessage, Output: row.TaskOutput}
	if row.TaskExitCode.Valid {
		code := int(row.TaskExitCode.Int32)
		out.ExitCode = &code
	}
	return out, nil
}

// Ended reports whether the task's session has ended, so its result is
// final.
func (r SandboxTaskResult) Ended() bool {
	return r.State == SandboxClosed || r.State == SandboxExpired || r.State == SandboxFailed
}

// CloseEndedRunSandboxSessions ends the sessions that runs opened through
// the gateway once their run is no longer running or was asked to cancel,
// and those a one-call browser run opened once it ended:
// a queued session closes here, and a claimed one is asked to close, which
// its agentd carries out. It returns how many of each.
func (s *Store) CloseEndedRunSandboxSessions(ctx context.Context) (closed, asked int64, err error) {
	if closed, err = s.q.CloseQueuedSandboxSessionsOfEndedRuns(ctx, s.pool); err != nil {
		return 0, 0, fmt.Errorf("close queued sessions of ended runs: %w", err)
	}
	ids, err := s.q.RequestSandboxSessionsCloseOfEndedRuns(ctx, s.pool)
	if err != nil {
		return closed, 0, fmt.Errorf("ask sessions of ended runs to close: %w", err)
	}
	// Tell each holder at once, as every other close request does, rather
	// than leave the VM running until its next lease renewal.
	for _, id := range ids {
		s.nudgeSandboxSession(ctx, id)
	}
	queued, err := s.q.CloseQueuedSessionsOfEndedOneCallRuns(ctx, s.pool)
	if err != nil {
		return closed, int64(len(ids)), fmt.Errorf("close queued sessions of ended browser runs: %w", err)
	}
	oneCall, err := s.requestOneCallCloses(ctx, []string{})
	return closed + queued, int64(len(ids) + oneCall), err
}
