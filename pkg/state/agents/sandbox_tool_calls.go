package agents

// Sandbox tool calls (ADR-20261218142233 §6). A call names a ready version
// and its input; apid's call worker leases it step by step: start a session
// from the version's ready checkpoint, run the command with the input,
// record the result, close the session.

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgtype"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/state/agents/sqlc"
)

// SandboxToolCallLease is how long the call worker holds a call for one
// step.
const SandboxToolCallLease = 60 * time.Second

// ErrSandboxToolCallLeaseLost: the worker's lease on a call ended.
var ErrSandboxToolCallLeaseLost = errors.New("agents: sandbox tool call lease lost")

// SandboxToolCall is one call: its outcome, and when claimed what its
// version runs and the worker's lease.
type SandboxToolCall struct {
	ID string
	// AccountID owns the tool: the call runs in and is billed to it.
	// CallerAccountID made the call: the owner, or a grantee through GrantID.
	AccountID       string
	CallerAccountID string
	GrantID         string
	ToolID          string
	VersionID       string
	ToolName        string
	N               int
	// PriceMillicents is the per-call price agreed when the call was made
	// (USD millicents); the caller owes it only for a succeeded call.
	PriceMillicents int64
	State           string
	Input           json.RawMessage
	Run             SandboxToolRun
	Output          json.RawMessage
	// Files is the api.PersistSandboxWorkspaceResponse of the archive of
	// the files the command left, when it left any.
	Files          json.RawMessage
	ExitCode       *int
	StderrTail     string
	ErrorCode      string
	ErrorMessage   string
	IdempotencyKey string
	CreatedAt      time.Time
	StartedAt      *time.Time
	FinishedAt     *time.Time

	// Set on a claimed call, from its version.
	Command           []string
	TimeoutSec        int
	OutputSchema      json.RawMessage
	ReadyCheckpointID string
	// Deleted: the tool or version was deleted.
	Deleted bool
	Lease   string
	// PlanLimited is set by the worker, not stored: the owner's plan limit
	// kept the call's session from starting.
	PlanLimited bool
}

// SandboxToolCallCreate asks for a call of AccountID's ready version
// VersionID with Input, by CallerAccountID: the owner itself, or a grantee
// through GrantID, whose calls of the last day GrantCallsPerDay bounds. A
// repeated IdempotencyKey of the caller answers with the call it made.
// ActiveMax is the owner's plan's SandboxToolCallsActiveMax and
// GrantActiveMax its SandboxToolGrantCallsActiveMax, which a grantee's call
// counts against too.
type SandboxToolCallCreate struct {
	AccountID        string
	CallerAccountID  string
	GrantID          string
	GrantCallsPerDay int
	VersionID        string
	Input            json.RawMessage
	IdempotencyKey   string
	// PriceMillicents is the agreed price: the grant's or the version's,
	// 0 for the owner's own calls.
	PriceMillicents int64
	ActiveMax       int
	GrantActiveMax  int
}

// CreateSandboxToolCall records a queued call, or returns the call a
// repeated key made (created false), which may be another tool's: the
// caller checks. ErrNotFound when the version is no longer ready,
// ErrSandboxToolSpendCap when a grantee's call does not fit the tool's month.
func (s *Store) CreateSandboxToolCall(ctx context.Context, a SandboxToolCallCreate) (SandboxToolCall, bool, error) {
	if !isUUID(a.VersionID) {
		return SandboxToolCall{}, false, ErrNotFound
	}
	var id string
	created := false
	err := s.locked(ctx, a.AccountID, func(tx pgx.Tx) error {
		if a.IdempotencyKey != "" {
			existing, err := s.q.SandboxToolCallIDByKey(ctx, tx, sqlc.SandboxToolCallIDByKeyParams{CallerAccountID: a.CallerAccountID,
				IdempotencyKey: a.IdempotencyKey})
			if err == nil {
				id = existing
				return nil
			}
			if !errors.Is(err, pgx.ErrNoRows) {
				return fmt.Errorf("find tool call by key: %w", err)
			}
		}
		n, err := s.q.CountActiveSandboxToolCalls(ctx, tx, a.AccountID)
		if err != nil {
			return fmt.Errorf("count tool calls: %w", err)
		}
		if int(n.Total) >= a.ActiveMax {
			return &LimitError{Limit: "SandboxToolCallsActiveMax", Max: a.ActiveMax, Observed: int(n.Total) + 1}
		}
		if a.GrantID != "" && int(n.Granted) >= a.GrantActiveMax {
			return &LimitError{Limit: "SandboxToolGrantCallsActiveMax", Max: a.GrantActiveMax, Observed: int(n.Granted) + 1}
		}
		if a.GrantID != "" {
			day, err := s.q.CountSandboxToolGrantCalls(ctx, tx, a.GrantID)
			if err != nil {
				return fmt.Errorf("count grant calls: %w", err)
			}
			if int(day) >= a.GrantCallsPerDay {
				return &LimitError{Limit: "SandboxToolGrantCallsPerDay", Max: a.GrantCallsPerDay, Observed: int(day) + 1}
			}
		}
		var reserved int64
		if a.GrantID != "" {
			if reserved, err = s.reserveSandboxToolCall(ctx, tx, a.AccountID, a.VersionID); err != nil {
				return err
			}
		}
		id, err = s.q.InsertSandboxToolCall(ctx, tx, sqlc.InsertSandboxToolCallParams{CallerAccountID: a.CallerAccountID,
			GrantID: a.GrantID, IdempotencyKey: a.IdempotencyKey, Input: a.Input, VersionID: a.VersionID, AccountID: a.AccountID,
			PriceMillicents: a.PriceMillicents, ReservedMbMs: reserved})
		if errors.Is(err, pgx.ErrNoRows) {
			return ErrNotFound
		}
		if err != nil {
			return fmt.Errorf("insert tool call: %w", err)
		}
		created = true
		return nil
	})
	if a.IdempotencyKey != "" && isUniqueIndexViolation(err, "sandbox_tool_calls_idempotency") {
		// The same key on a tool of another owner, under another lock: the
		// call it made answers, and the caller compares the tool.
		c, keyErr := s.SandboxToolCallByKey(ctx, a.CallerAccountID, a.IdempotencyKey)
		return c, false, keyErr
	}
	if err != nil {
		return SandboxToolCall{}, false, err
	}
	c, err := s.SandboxToolCall(ctx, a.CallerAccountID, id)
	return c, created, err
}

// SandboxToolCallByKey reads the call the caller made with idempotency key
// key, of whichever tool; ErrNotFound when there is none.
func (s *Store) SandboxToolCallByKey(ctx context.Context, callerAccountID, key string) (SandboxToolCall, error) {
	id, err := s.q.SandboxToolCallIDByKey(ctx, s.pool, sqlc.SandboxToolCallIDByKeyParams{CallerAccountID: callerAccountID,
		IdempotencyKey: key})
	if errors.Is(err, pgx.ErrNoRows) {
		return SandboxToolCall{}, ErrNotFound
	}
	if err != nil {
		return SandboxToolCall{}, fmt.Errorf("find tool call by key: %w", err)
	}
	return s.SandboxToolCall(ctx, callerAccountID, id)
}

// SandboxToolCall reads a call the account made, or one of its tools.
func (s *Store) SandboxToolCall(ctx context.Context, accountID, id string) (SandboxToolCall, error) {
	if !isUUID(id) {
		return SandboxToolCall{}, ErrNotFound
	}
	r, err := s.q.GetSandboxToolCall(ctx, s.pool, sqlc.GetSandboxToolCallParams{AccountID: accountID, ID: id})
	if errors.Is(err, pgx.ErrNoRows) {
		return SandboxToolCall{}, ErrNotFound
	}
	if err != nil {
		return SandboxToolCall{}, fmt.Errorf("read tool call: %w", err)
	}
	c := SandboxToolCall{ID: r.ID, AccountID: r.AccountID, CallerAccountID: r.CallerAccountID, GrantID: r.GrantID, ToolID: r.ToolID,
		VersionID: r.VersionID, ToolName: r.ToolName, N: int(r.N), State: r.State, Input: r.Input, Output: r.Output, Files: r.Files, ExitCode: int4Ptr(r.ExitCode), StderrTail: r.StderrTail,
		ErrorCode: r.ErrorCode, ErrorMessage: r.ErrorMessage, IdempotencyKey: r.IdempotencyKey, CreatedAt: r.CreatedAt.Time.UTC(),
		StartedAt: optTime(r.StartedAt), FinishedAt: optTime(r.FinishedAt), PriceMillicents: r.PriceMillicents}
	if err := json.Unmarshal(r.Progress, &c.Run); err != nil {
		return SandboxToolCall{}, fmt.Errorf("decode tool call progress: %w", err)
	}
	return c, nil
}

// ClaimSandboxToolCall leases one call with a step due; ErrNotFound when
// none is.
func (s *Store) ClaimSandboxToolCall(ctx context.Context) (SandboxToolCall, error) {
	token := uuid.NewString()
	r, err := s.q.ClaimSandboxToolCall(ctx, s.pool, sqlc.ClaimSandboxToolCallParams{Token: token,
		LeaseSeconds: int32(SandboxToolCallLease / time.Second)})
	if errors.Is(err, pgx.ErrNoRows) {
		return SandboxToolCall{}, ErrNotFound
	}
	if err != nil {
		return SandboxToolCall{}, fmt.Errorf("claim tool call: %w", err)
	}
	c := SandboxToolCall{ID: r.ID, AccountID: r.AccountID, ToolID: r.ToolID, VersionID: r.VersionID, ToolName: r.ToolName,
		N: int(r.N), State: r.State, Input: r.Input, CreatedAt: r.CreatedAt.Time.UTC(), StartedAt: optTime(r.StartedAt),
		Command: r.Command, TimeoutSec: int(r.TimeoutSec), OutputSchema: r.OutputSchema,
		ReadyCheckpointID: r.ReadyCheckpointID, Deleted: r.Deleted, Lease: token}
	if err := json.Unmarshal(r.Progress, &c.Run); err != nil {
		return SandboxToolCall{}, fmt.Errorf("decode tool call progress: %w", err)
	}
	return c, nil
}

// SaveSandboxToolCall records c's state, run and outcome under its lease,
// due again delay from now; release ends the lease, otherwise the worker
// keeps it (a fence before a command it must not repeat).
func (s *Store) SaveSandboxToolCall(ctx context.Context, c SandboxToolCall, delay time.Duration, release bool) error {
	progress, err := json.Marshal(c.Run)
	if err != nil {
		return fmt.Errorf("encode tool call progress: %w", err)
	}
	var exit pgtype.Int4
	if c.ExitCode != nil {
		exit = pgtype.Int4{Int32: int32(*c.ExitCode), Valid: true} //nolint:gosec // G115: an exit code.
	}
	params := sqlc.SaveSandboxToolCallParams{NewState: c.State, NewProgress: progress,
		Output: nullJSON(c.Output), Files: nullJSON(c.Files), ExitCode: exit, StderrTail: c.StderrTail, ErrorCode: c.ErrorCode, ErrorMessage: toolErrorMessage(c.ErrorMessage),
		DelaySeconds: delay.Seconds(), Release: release, CallID: c.ID, Token: c.Lease}
	if c.State != api.SandboxToolCallSucceeded {
		return s.saveSandboxToolCall(ctx, s.pool, params)
	}
	// A call that succeeds now adds its charge in the same transaction, so a
	// priced call is charged exactly once (ADR-20261218142233 §9).
	return pgx.BeginFunc(ctx, s.pool, func(tx pgx.Tx) error {
		old, err := s.q.SandboxToolCallStateForUpdate(ctx, tx, c.ID)
		if errors.Is(err, pgx.ErrNoRows) {
			return ErrSandboxToolCallLeaseLost
		}
		if err != nil {
			return fmt.Errorf("lock tool call: %w", err)
		}
		if err := s.saveSandboxToolCall(ctx, tx, params); err != nil {
			return err
		}
		if old == api.SandboxToolCallSucceeded {
			return nil
		}
		if _, err := s.q.AddSandboxToolCharge(ctx, tx, c.ID); err != nil {
			return fmt.Errorf("add tool charge: %w", err)
		}
		return nil
	})
}

// RenewSandboxToolCallLease extends the worker's lease on a call by
// SandboxToolCallLease; ErrSandboxToolCallLeaseLost when it ended.
func (s *Store) RenewSandboxToolCallLease(ctx context.Context, id, token string) error {
	n, err := s.q.RenewSandboxToolCallLease(ctx, s.pool, sqlc.RenewSandboxToolCallLeaseParams{CallID: id, Token: token,
		LeaseSeconds: int32(SandboxToolCallLease / time.Second)})
	if err != nil {
		return fmt.Errorf("renew tool call lease: %w", err)
	}
	if n == 0 {
		return ErrSandboxToolCallLeaseLost
	}
	return nil
}

// SandboxDiskOnlyBooted reports whether an agentd that checks disk-only
// starts saw the session boot its disk only (ADR-20261218142233 §5).
func (s *Store) SandboxDiskOnlyBooted(ctx context.Context, accountID, sessionID string) (bool, error) {
	ok, err := s.q.SandboxDiskOnlyBooted(ctx, s.pool, sqlc.SandboxDiskOnlyBootedParams{SessionID: sessionID, AccountID: accountID})
	if errors.Is(err, pgx.ErrNoRows) {
		return false, ErrNotFound
	}
	if err != nil {
		return false, fmt.Errorf("read disk-only boot: %w", err)
	}
	return ok, nil
}

func (s *Store) saveSandboxToolCall(ctx context.Context, db sqlc.DBTX, params sqlc.SaveSandboxToolCallParams) error {
	n, err := s.q.SaveSandboxToolCall(ctx, db, params)
	if err != nil {
		return fmt.Errorf("save tool call: %w", err)
	}
	if n == 0 {
		return ErrSandboxToolCallLeaseLost
	}
	return nil
}

// PruneSandboxToolCalls deletes one batch of calls finished more than
// SandboxToolCallRetentionDays ago.
func (s *Store) PruneSandboxToolCalls(ctx context.Context) error {
	days := int32(api.SandboxToolCallRetentionDays) //nolint:gosec // G115: a few days.
	if _, err := s.q.PruneSandboxToolCalls(ctx, s.pool, days); err != nil {
		return fmt.Errorf("prune tool calls: %w", err)
	}
	return nil
}

func int4Ptr(v pgtype.Int4) *int {
	if !v.Valid {
		return nil
	}
	n := int(v.Int32)
	return &n
}

func int8Ptr(v pgtype.Int8) *int64 {
	if !v.Valid {
		return nil
	}
	return &v.Int64
}

// sandboxToolErrorMessageMax is the error_message columns' bound.
const sandboxToolErrorMessageMax = 4096

// toolErrorMessage fits msg to the error_message columns: valid UTF-8, no
// NUL, at most sandboxToolErrorMessageMax characters. A schema error can
// quote a whole enum, so a message is cut rather than fail every save.
func toolErrorMessage(msg string) string {
	msg = strings.ReplaceAll(strings.ToValidUTF8(msg, "\uFFFD"), "\x00", "")
	if utf8.RuneCountInString(msg) <= sandboxToolErrorMessageMax {
		return msg
	}
	r := []rune(msg)
	return string(r[:sandboxToolErrorMessageMax-1]) + "…"
}
