package agents

// Owner protections on granted sandbox tools (ADR-20261218142233 amendment
// 4): a monthly cap on what grantees' calls of a tool cost its owner, and
// refusing a grantee whose statement invoice is overdue.

import (
	"context"
	"errors"
	"fmt"
	"time"

	"github.com/jackc/pgx/v5"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/state/agents/sqlc"
)

// mbMsPerGBHour converts measured memory to the billed unit.
const mbMsPerGBHour = 1024 * 3600 * 1000

// sandboxToolSettleWait is how long a closed session's last usage frame may
// take to arrive before its call settles without it.
const sandboxToolSettleWait = 10 * time.Minute

// ErrSandboxToolSpendCap refuses a grantee's call that could take the
// tool's month past its owner's cap.
var ErrSandboxToolSpendCap = errors.New("agents: the tool reached its monthly spend cap")

// SandboxToolSpend is what grantees' calls of a tool cost its owner this UTC
// month, at the overage rate. HeldMillicents is the most the calls not
// settled yet may cost.
type SandboxToolSpend struct {
	SpentMillicents int64
	HeldMillicents  int64
}

func sandboxUseMillicents(mbMs int64) int64 {
	return mbMs / 1000 * api.OverageMillicentsPerGBHour / (mbMsPerGBHour / 1000)
}

// SetSandboxToolSpendCap sets a tool's monthly cap; 0 removes it.
func (s *Store) SetSandboxToolSpendCap(ctx context.Context, accountID, toolID string, capMillicents int64) error {
	n, err := s.q.SetSandboxToolSpendCap(ctx, s.pool, sqlc.SetSandboxToolSpendCapParams{SpendCapMillicents: capMillicents,
		ToolID: toolID, AccountID: accountID})
	if err != nil {
		return fmt.Errorf("set tool spend cap: %w", err)
	}
	if n == 0 {
		return ErrNotFound
	}
	return nil
}

// SandboxToolSpend reads a tool's month so far.
func (s *Store) SandboxToolSpend(ctx context.Context, toolID string) (SandboxToolSpend, error) {
	r, err := s.q.SandboxToolSpend(ctx, s.pool, toolID)
	if errors.Is(err, pgx.ErrNoRows) {
		return SandboxToolSpend{}, ErrNotFound
	}
	if err != nil {
		return SandboxToolSpend{}, fmt.Errorf("read tool spend: %w", err)
	}
	return SandboxToolSpend{SpentMillicents: sandboxUseMillicents(r.SettledMbMs), HeldMillicents: sandboxUseMillicents(r.HeldMbMs)}, nil
}

// reserveSandboxToolCall returns what a grantee's call of versionID holds
// against its tool's cap, or ErrSandboxToolSpendCap when the month has no
// room for it. The caller holds the owner's agent lock, so two calls never
// take the same room.
func (s *Store) reserveSandboxToolCall(ctx context.Context, tx pgx.Tx, accountID, versionID string) (int64, error) {
	r, err := s.q.SandboxToolCallReserve(ctx, tx, sqlc.SandboxToolCallReserveParams{GraceSeconds: int32(api.SandboxToolSpendGraceSec),
		VersionID: versionID, AccountID: accountID})
	if errors.Is(err, pgx.ErrNoRows) {
		return 0, ErrNotFound
	}
	if err != nil {
		return 0, fmt.Errorf("read tool call reserve: %w", err)
	}
	spend, err := s.q.SandboxToolSpend(ctx, tx, r.ToolID)
	if err != nil {
		return 0, fmt.Errorf("read tool spend: %w", err)
	}
	if limit := spend.SpendCapMillicents; limit > 0 &&
		sandboxUseMillicents(spend.SettledMbMs+spend.HeldMbMs+r.ReservedMbMs) > limit {
		return 0, ErrSandboxToolSpendCap
	}
	return r.ReservedMbMs, nil
}

// SettleSandboxToolCalls replaces what one batch of finished grantee calls
// held against their tools' caps with what their sessions measured.
func (s *Store) SettleSandboxToolCalls(ctx context.Context) error {
	if _, err := s.q.SettleSandboxToolCalls(ctx, s.pool, int32(sandboxToolSettleWait/time.Second)); err != nil {
		return fmt.Errorf("settle tool calls: %w", err)
	}
	return nil
}

// SandboxToolBillingPolicy reads how many days overdue a grantee's invoice
// may be before its calls are refused; ErrNotFound when it never matters.
func (s *Store) SandboxToolBillingPolicy(ctx context.Context, accountID string) (int, error) {
	days, err := s.q.GetSandboxToolBillingPolicy(ctx, s.pool, accountID)
	if errors.Is(err, pgx.ErrNoRows) {
		return 0, ErrNotFound
	}
	if err != nil {
		return 0, fmt.Errorf("read tool billing policy: %w", err)
	}
	return int(days), nil
}

// PutSandboxToolBillingPolicy sets the owner's overdue rule.
func (s *Store) PutSandboxToolBillingPolicy(ctx context.Context, accountID string, days int) error {
	if err := s.q.PutSandboxToolBillingPolicy(ctx, s.pool, sqlc.PutSandboxToolBillingPolicyParams{AccountID: accountID,
		BlockOverdueAfterDays: int32(days)}); err != nil { //nolint:gosec // G115: at most ConsumerOverdueBlockMaxDays.
		return fmt.Errorf("save tool billing policy: %w", err)
	}
	return nil
}

// DeleteSandboxToolBillingPolicy removes the rule; ErrNotFound when there
// is none.
func (s *Store) DeleteSandboxToolBillingPolicy(ctx context.Context, accountID string) error {
	n, err := s.q.DeleteSandboxToolBillingPolicy(ctx, s.pool, accountID)
	if err != nil {
		return fmt.Errorf("delete tool billing policy: %w", err)
	}
	if n == 0 {
		return ErrNotFound
	}
	return nil
}

// SandboxToolOverdue is the oldest overdue invoice that refuses a grantee's
// calls.
type SandboxToolOverdue struct {
	StatementID     string
	GranteeKind     string
	GranteeID       string
	GranteeLabel    string
	PeriodStart     time.Time
	TotalMillicents int64
	DueAt           time.Time
}

// OverdueSandboxToolGrantees lists the grantees the owner's rule refuses
// now, or only the one named (granteeID set). Naming one asks for its
// invoice's payment to be read again soon.
func (s *Store) OverdueSandboxToolGrantees(ctx context.Context, accountID, granteeKind, granteeID string) ([]SandboxToolOverdue, error) {
	rows, err := s.q.OverdueSandboxToolStatements(ctx, s.pool, sqlc.OverdueSandboxToolStatementsParams{AccountID: accountID,
		GranteeID: granteeID, GranteeKind: granteeKind, MaxAgeSeconds: int32(api.ConsumerOverdueStatusMaxAge / time.Second)})
	if err != nil {
		return nil, fmt.Errorf("list overdue tool statements: %w", err)
	}
	out := make([]SandboxToolOverdue, 0, len(rows))
	for _, r := range rows {
		out = append(out, SandboxToolOverdue{StatementID: r.ID, GranteeKind: r.GranteeKind, GranteeID: r.GranteeID,
			GranteeLabel: r.GranteeLabel, PeriodStart: r.PeriodStart.Time.UTC(), TotalMillicents: r.TotalMillicents, DueAt: r.DueAt.Time.UTC()})
		if granteeID == "" {
			continue
		}
		if err := s.q.HastenStatementInvoiceSync(ctx, s.pool, sqlc.HastenStatementInvoiceSyncParams{ExportID: r.ExportID,
			WaitSeconds: int32(api.ConsumerOverdueHeldSyncInterval / time.Second)}); err != nil {
			return nil, fmt.Errorf("hasten invoice sync: %w", err)
		}
	}
	return out, nil
}
