package agents

// The sandbox sessions an agent run drives through the capability gateway
// (ADR-20261027090016 amendment 4, rollout step 5). An opening call admits
// a session linked to the run; the link is the proof of whose the session
// is, so every later read and action goes through it. The actions are
// sandbox_actions rows with an idempotency key made from the gateway's call
// ID, as the HTTP API's are: they answer no thread, and the gateway reads
// their end.

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"

	"github.com/jackc/pgx/v5"

	"github.com/onebox-faas/faas/pkg/db"
	"github.com/onebox-faas/faas/pkg/state/agents/sqlc"
)

// ErrRunToolSessionsFull is a run that already holds its plan's
// AgentRunToolSessionsMax sessions open.
var ErrRunToolSessionsFull = errors.New("agents: the run holds its plan's tool sessions open")

// runActionKey is the idempotency key of the action a gateway call
// records. A call ID is longer than a key may be, so it is hashed.
func runActionKey(callID string) string {
	sum := sha256.Sum256([]byte(callID))
	return "run-call:" + hex.EncodeToString(sum[:])
}

// CreateRunActionSession admits a session for a run's opening call and
// records its first action, in one transaction under the account's
// admission lock. A call already linked returns its session with existing
// set. A run that holds maxSessions open is ErrRunToolSessionsFull, and one
// no longer running under the caller's lease ErrRunNotRunning; neither
// admits anything.
func (s *Store) CreateRunActionSession(ctx context.Context, a SandboxAdmission, kind string, args SandboxActionArgs, call RunToolCall,
	maxSessions int) (sb Sandbox, existing bool, err error) {
	if !call.Run.valid() || call.Run.AccountID != a.AccountID || call.CallID == "" || call.Tool == "" || kind == "" || a.Task != nil {
		return Sandbox{}, false, errors.New("create run action session: incomplete call")
	}
	labels, err := json.Marshal(nonNilLabels(a.Labels))
	if err != nil {
		return Sandbox{}, false, fmt.Errorf("encode labels: %w", err)
	}
	// The first action always fits its session's caps.
	first, err := apiActionParams(a.AccountID, "", kind, args, runActionKey(call.CallID), 1)
	if err != nil {
		return Sandbox{}, false, err
	}
	var id string
	err = s.locked(ctx, a.AccountID, func(tx pgx.Tx) error {
		found, err := s.q.RunSandboxSessionByCall(ctx, tx, sqlc.RunSandboxSessionByCallParams{RunID: call.Run.RunID,
			AccountID: a.AccountID, CallID: call.CallID})
		if err == nil {
			id, existing = found, true
			return nil
		}
		if !errors.Is(err, pgx.ErrNoRows) {
			return fmt.Errorf("read run sandbox session: %w", err)
		}
		open, err := s.q.CountOpenRunSandboxSessions(ctx, tx, call.Run.RunID)
		if err != nil {
			return fmt.Errorf("count run sandbox sessions: %w", err)
		}
		if int(open) >= maxSessions {
			return ErrRunToolSessionsFull
		}
		if id, err = s.insertSandbox(ctx, tx, a, labels); err != nil {
			return err
		}
		n, err := s.q.InsertRunSandboxSession(ctx, tx, sqlc.InsertRunSandboxSessionParams{SandboxID: id, AccountID: a.AccountID,
			RunID: call.Run.RunID, LeaseToken: call.Run.LeaseToken, CallID: call.CallID, Tool: call.Tool})
		if err != nil {
			return fmt.Errorf("insert run sandbox session: %w", err)
		}
		if n == 0 {
			return ErrRunNotRunning
		}
		first.SessionID = id
		if _, err := s.q.InsertSandboxAPIAction(ctx, tx, first); err != nil {
			return fmt.Errorf("insert sandbox action: %w", err)
		}
		return nil
	})
	if err != nil {
		return Sandbox{}, false, err
	}
	if !existing {
		s.nudgeSandboxAction(ctx, db.NotifySandboxActionCreated, id)
	}
	sb, err = s.Sandbox(ctx, a.AccountID, id)
	return sb, existing, err
}

// RunSandboxSessionTool is the tool that opened the run's session. A
// session the run did not open is ErrNotFound, whatever account owns it, so
// no ID a run sends can name another run's session.
func (s *Store) RunSandboxSessionTool(ctx context.Context, accountID, runID, sandboxID string) (string, error) {
	if !isUUID(accountID) || !isUUID(runID) || !isUUID(sandboxID) {
		return "", ErrNotFound
	}
	tool, err := s.q.GetRunSandboxSession(ctx, s.pool, sqlc.GetRunSandboxSessionParams{SandboxID: sandboxID, RunID: runID,
		AccountID: accountID})
	if errors.Is(err, pgx.ErrNoRows) {
		return "", ErrNotFound
	}
	if err != nil {
		return "", fmt.Errorf("read run sandbox session: %w", err)
	}
	return tool, nil
}

// CreateRunSandboxAction records a gateway call's action as the next of a
// session the run opened, with CreateSandboxAPIAction's caps and refusals.
// A call already recorded returns its action with existing set. A session
// the run did not open is ErrNotFound, and a run no longer running under
// the caller's lease ErrRunNotRunning: the action is recorded in the
// transaction that holds the run, so it cannot outlive the run's end.
func (s *Store) CreateRunSandboxAction(ctx context.Context, run RunCaller, sessionID, kind string, args SandboxActionArgs, callID string,
	maxActions int) (SandboxAction, bool, error) {
	if !run.valid() || callID == "" {
		return SandboxAction{}, false, errors.New("create run sandbox action: incomplete call")
	}
	if _, err := s.RunSandboxSessionTool(ctx, run.AccountID, run.RunID, sessionID); err != nil {
		return SandboxAction{}, false, err
	}
	return s.createAPIAction(ctx, run.AccountID, sessionID, kind, args, runActionKey(callID), maxActions, &run)
}

// RunSandboxActionEnd is one action of a session a run opened. ExitCode is
// nil when the action never ran to its end.
type RunSandboxActionEnd struct {
	Kind         string
	ExitCode     *int
	Output       []byte
	SessionState string
	OutcomeCode  string
	// Args are the action's own, and ScreenshotBytes the size of the
	// screenshot it kept, or 0.
	Args            SandboxActionArgs
	ScreenshotBytes int64
}

// RunSandboxAction reads action seq of a session the run opened. done is
// false while the action can still end: it is not done and its session is
// live. A session the run did not open, or an action it does not have, is
// ErrNotFound.
func (s *Store) RunSandboxAction(ctx context.Context, accountID, runID, sandboxID string, seq int) (end RunSandboxActionEnd, done bool, err error) {
	if !isUUID(accountID) || !isUUID(runID) || !isUUID(sandboxID) || seq < 1 {
		return RunSandboxActionEnd{}, false, ErrNotFound
	}
	row, err := s.q.GetRunSandboxAction(ctx, s.pool, sqlc.GetRunSandboxActionParams{SandboxID: sandboxID, RunID: runID,
		AccountID: accountID, Seq: int32(seq)}) //nolint:gosec // G115: an action's sequence number.
	if errors.Is(err, pgx.ErrNoRows) {
		return RunSandboxActionEnd{}, false, ErrNotFound
	}
	if err != nil {
		return RunSandboxActionEnd{}, false, fmt.Errorf("read run sandbox action: %w", err)
	}
	end = RunSandboxActionEnd{Kind: row.Kind, Output: row.Output, SessionState: row.SessionState, OutcomeCode: row.OutcomeCode,
		ScreenshotBytes: row.ScreenshotBytes}
	if err := json.Unmarshal(row.Args, &end.Args); err != nil {
		return RunSandboxActionEnd{}, false, fmt.Errorf("decode run sandbox action: %w", err)
	}
	if row.ExitCode.Valid {
		code := int(row.ExitCode.Int32)
		end.ExitCode = &code
	}
	return end, row.State == SandboxActionDone || SandboxTerminal(row.SessionState), nil
}

// RunToolSessionRoom is ErrRunToolSessionsFull when the run already holds
// maxSessions open and call opened none of them. CreateRunActionSession
// decides under the account's lock; this lets its caller skip work, such as
// caching an image, for an open that would be refused.
func (s *Store) RunToolSessionRoom(ctx context.Context, accountID string, call RunToolCall, maxSessions int) error {
	if !call.Run.valid() || call.Run.AccountID != accountID {
		return ErrNotFound
	}
	if _, err := s.RunSandboxSessionOfCall(ctx, accountID, call.Run.RunID, call.CallID); !errors.Is(err, ErrNotFound) {
		return err
	}
	open, err := s.q.CountOpenRunSandboxSessions(ctx, s.pool, call.Run.RunID)
	if err != nil {
		return fmt.Errorf("count run sandbox sessions: %w", err)
	}
	if int(open) >= maxSessions {
		return ErrRunToolSessionsFull
	}
	return nil
}

// RunSandboxSessionOfCall is the session a run's opening call admitted;
// ErrNotFound when it admitted none. The capability gateway reads it to
// close a session whose open it admitted but whose answer it lost.
func (s *Store) RunSandboxSessionOfCall(ctx context.Context, accountID, runID, callID string) (string, error) {
	if !isUUID(accountID) || !isUUID(runID) || callID == "" {
		return "", ErrNotFound
	}
	id, err := s.q.RunSandboxSessionByCall(ctx, s.pool, sqlc.RunSandboxSessionByCallParams{RunID: runID, AccountID: accountID, CallID: callID})
	if errors.Is(err, pgx.ErrNoRows) {
		return "", ErrNotFound
	}
	if err != nil {
		return "", fmt.Errorf("read run sandbox session: %w", err)
	}
	return id, nil
}

// RunToolCallApproved reports whether the seller approved approvalID for
// the run's call of tool with arguments whose SHA-256 is one of sums (hex).
// An ID that is no UUID is no approval.
func (s *Store) RunToolCallApproved(ctx context.Context, accountID, runID, approvalID, tool string, sums []string) (bool, error) {
	if !isUUID(accountID) || !isUUID(runID) || !isUUID(approvalID) || tool == "" || len(sums) == 0 {
		return false, nil
	}
	ok, err := s.q.RunToolCallApproved(ctx, s.pool, sqlc.RunToolCallApprovedParams{ApprovalID: approvalID, RunID: runID,
		AccountID: accountID, Tool: tool, ArgumentsSha256: sums})
	if err != nil {
		return false, fmt.Errorf("read run tool call approval: %w", err)
	}
	return ok, nil
}
