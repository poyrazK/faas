package agents

// The owner's history of a sandbox tool's calls (ADR-20261218142233
// amendment 3). Calls are kept SandboxToolCallRetentionDays after they
// finish; what grantees owe outlives them in sandbox_tool_charges.

import (
	"context"
	"fmt"

	"github.com/onebox-faas/faas/pkg/state/agents/sqlc"
)

// SandboxToolCallQuery picks calls of one tool of AccountID's.
type SandboxToolCallQuery struct {
	AccountID string
	ToolID    string
	// Caller is a grantee as the owner named it (an email or an org slug);
	// Own picks the owner's own calls instead.
	Caller string
	Own    bool
	// State, Before (the last call of the page before) and Limit bound the
	// list only, not the totals.
	State  string
	Before string
	Limit  int
}

// SandboxToolCallRecord is one call in the history: SandboxToolCall without
// its input, result and files, with the grantee it was made for (empty for
// the owner's own).
type SandboxToolCallRecord struct {
	SandboxToolCall
	GranteeKind  string
	GranteeLabel string
}

// SandboxToolCallTotals adds up the calls still kept.
type SandboxToolCallTotals struct {
	Calls             int64
	Succeeded         int64
	Failed            int64
	Active            int64
	ChargedMillicents int64
	// AverageMS is the succeeded calls' mean run time.
	AverageMS int64
}

// SandboxToolCalls lists a tool's calls, newest first.
func (s *Store) SandboxToolCalls(ctx context.Context, q SandboxToolCallQuery) ([]SandboxToolCallRecord, error) {
	if !isUUID(q.ToolID) || (q.Before != "" && !isUUID(q.Before)) {
		return nil, ErrNotFound
	}
	rows, err := s.q.ListSandboxToolCalls(ctx, s.pool, sqlc.ListSandboxToolCallsParams{ToolID: q.ToolID, AccountID: q.AccountID,
		State: q.State, Caller: q.Caller, Own: q.Own, BeforeID: q.Before, MaxRows: int32(q.Limit)}) //nolint:gosec // G115: bounded by SandboxToolCallsPageMax.
	if err != nil {
		return nil, fmt.Errorf("list tool calls: %w", err)
	}
	out := make([]SandboxToolCallRecord, 0, len(rows))
	for _, r := range rows {
		out = append(out, SandboxToolCallRecord{GranteeKind: r.GranteeKind, GranteeLabel: r.GranteeLabel,
			SandboxToolCall: SandboxToolCall{ID: r.ID, AccountID: q.AccountID, ToolID: q.ToolID, N: int(r.N), State: r.State,
				ExitCode: int4Ptr(r.ExitCode), ErrorCode: r.ErrorCode, ErrorMessage: r.ErrorMessage,
				CreatedAt: r.CreatedAt.Time.UTC(), StartedAt: optTime(r.StartedAt), FinishedAt: optTime(r.FinishedAt),
				PriceMillicents: r.PriceMillicents}})
	}
	return out, nil
}

// SandboxToolCallTotals adds up the calls q's tool and caller pick, in
// every state.
func (s *Store) SandboxToolCallTotals(ctx context.Context, q SandboxToolCallQuery) (SandboxToolCallTotals, error) {
	if !isUUID(q.ToolID) {
		return SandboxToolCallTotals{}, ErrNotFound
	}
	r, err := s.q.SandboxToolCallTotals(ctx, s.pool, sqlc.SandboxToolCallTotalsParams{ToolID: q.ToolID, AccountID: q.AccountID,
		Caller: q.Caller, Own: q.Own})
	if err != nil {
		return SandboxToolCallTotals{}, fmt.Errorf("total tool calls: %w", err)
	}
	return SandboxToolCallTotals{Calls: r.Calls, Succeeded: r.Succeeded, Failed: r.Failed, Active: r.Active,
		ChargedMillicents: r.ChargedMillicents, AverageMS: r.AverageMs}, nil
}
