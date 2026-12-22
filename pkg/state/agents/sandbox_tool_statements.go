package agents

// Sandbox tool statements (ADR-20261218142233 §9): what grantees owe a
// tool's owner for priced, succeeded calls, counted per month in
// sandbox_tool_charges and frozen per grantee when the owner finalizes a
// closed month. Statements export to the owner's own billing provider;
// Gregale never holds the money.

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgtype"

	"github.com/onebox-faas/faas/pkg/state/agents/sqlc"
)

// ErrSandboxToolPeriodOpen refuses to finalize a month that has not ended,
// or whose priced grantee calls have not all finished.
var ErrSandboxToolPeriodOpen = errors.New("agents: the month is still open")

// ErrSandboxToolStatementHandedOff refuses a handoff of a statement
// already handed off to another invoice.
var ErrSandboxToolStatementHandedOff = errors.New("agents: the statement was handed off to another invoice")

// SandboxToolStatementCurrency is the one currency tool prices are in.
const SandboxToolStatementCurrency = "usd"

// SandboxToolStatementLine is one tool version's succeeded calls at one
// price.
type SandboxToolStatementLine struct {
	Tool             string `json:"tool"`
	Version          int    `json:"version"`
	PriceMillicents  int64  `json:"price_millicents"`
	Calls            int64  `json:"calls"`
	AmountMillicents int64  `json:"amount_millicents"`
}

// SandboxToolStatement is one grantee's charges of one month. An open one
// (ID empty) is the month's charges so far; a finalized one is frozen.
type SandboxToolStatement struct {
	ID               string
	AccountID        string
	GranteeKind      string
	GranteeID        string
	GranteeLabel     string
	PeriodStart      time.Time
	Currency         string
	Lines            []SandboxToolStatementLine
	TotalMillicents  int64
	HandoffInvoiceID string
	FinalizedAt      *time.Time
}

// PeriodEnd is the start of the month after the statement's.
func (st SandboxToolStatement) PeriodEnd() time.Time { return st.PeriodStart.AddDate(0, 1, 0) }

// SandboxToolPeriod is the UTC month that holds t.
func SandboxToolPeriod(t time.Time) time.Time {
	t = t.UTC()
	return time.Date(t.Year(), t.Month(), 1, 0, 0, 0, 0, time.UTC)
}

// SandboxToolChargeStatements groups the owner's charges of the month
// starting period by grantee, as open statements.
func (s *Store) SandboxToolChargeStatements(ctx context.Context, accountID string, period time.Time) ([]SandboxToolStatement, error) {
	return s.chargeStatements(ctx, s.pool, accountID, period)
}

func (s *Store) chargeStatements(ctx context.Context, db sqlc.DBTX, accountID string, period time.Time) ([]SandboxToolStatement, error) {
	rows, err := s.q.SandboxToolCharges(ctx, db, sqlc.SandboxToolChargesParams{AccountID: accountID, PeriodStart: pgTime(period)})
	if err != nil {
		return nil, fmt.Errorf("list tool charges: %w", err)
	}
	var out []SandboxToolStatement
	for _, r := range rows {
		if len(out) == 0 || out[len(out)-1].GranteeKind != r.GranteeKind || out[len(out)-1].GranteeID != r.GranteeID {
			out = append(out, SandboxToolStatement{AccountID: accountID, GranteeKind: r.GranteeKind, GranteeID: r.GranteeID,
				PeriodStart: period, Currency: SandboxToolStatementCurrency})
		}
		st := &out[len(out)-1]
		st.GranteeLabel = r.GranteeLabel
		amount := r.PriceMillicents * r.Calls
		if r.Calls != 0 && amount/r.Calls != r.PriceMillicents {
			return nil, fmt.Errorf("tool charge for %s@%d overflows", r.ToolName, r.VersionN)
		}
		st.Lines = append(st.Lines, SandboxToolStatementLine{Tool: r.ToolName, Version: int(r.VersionN),
			PriceMillicents: r.PriceMillicents, Calls: r.Calls, AmountMillicents: amount})
		st.TotalMillicents += amount
	}
	return out, nil
}

// FinalizeSandboxToolStatements freezes one statement per grantee with
// charges in the month starting period, which must have ended by now with
// no priced grantee call of it still running. Finalizing again keeps the
// statements already made. It returns the month's statements.
func (s *Store) FinalizeSandboxToolStatements(ctx context.Context, accountID string, period, now time.Time) ([]SandboxToolStatement, error) {
	end := period.AddDate(0, 1, 0)
	if now.Before(end) {
		return nil, ErrSandboxToolPeriodOpen
	}
	err := s.locked(ctx, accountID, func(tx pgx.Tx) error {
		open, err := s.q.CountOpenSandboxToolGrantCalls(ctx, tx, sqlc.CountOpenSandboxToolGrantCallsParams{AccountID: accountID,
			PeriodStart: pgTime(period), PeriodEnd: pgTime(end)})
		if err != nil {
			return fmt.Errorf("count open tool calls: %w", err)
		}
		if open > 0 {
			return ErrSandboxToolPeriodOpen
		}
		pending, err := s.chargeStatements(ctx, tx, accountID, period)
		if err != nil {
			return err
		}
		for _, st := range pending {
			lines, err := json.Marshal(st.Lines)
			if err != nil {
				return fmt.Errorf("encode statement lines: %w", err)
			}
			if err := s.q.InsertSandboxToolStatement(ctx, tx, sqlc.InsertSandboxToolStatementParams{AccountID: accountID,
				GranteeKind: st.GranteeKind, GranteeID: st.GranteeID, GranteeLabel: st.GranteeLabel, PeriodStart: pgTime(period),
				Lines: lines, TotalMillicents: st.TotalMillicents}); err != nil {
				return fmt.Errorf("insert tool statement: %w", err)
			}
		}
		return nil
	})
	if err != nil {
		return nil, err
	}
	return s.SandboxToolStatements(ctx, accountID, &period)
}

// SandboxToolStatements lists the owner's finalized statements, newest
// month first; period narrows to one month.
func (s *Store) SandboxToolStatements(ctx context.Context, accountID string, period *time.Time) ([]SandboxToolStatement, error) {
	var p pgtype.Timestamptz
	if period != nil {
		p = pgTime(*period)
	}
	rows, err := s.q.ListSandboxToolStatements(ctx, s.pool, sqlc.ListSandboxToolStatementsParams{AccountID: accountID, PeriodStart: p})
	if err != nil {
		return nil, fmt.Errorf("list tool statements: %w", err)
	}
	out := make([]SandboxToolStatement, 0, len(rows))
	for _, r := range rows {
		st, err := sandboxToolStatementFrom(sqlc.GetSandboxToolStatementRow(r))
		if err != nil {
			return nil, err
		}
		out = append(out, st)
	}
	return out, nil
}

// SandboxToolStatement reads one of the owner's finalized statements.
func (s *Store) SandboxToolStatement(ctx context.Context, accountID, id string) (SandboxToolStatement, error) {
	if !isUUID(id) {
		return SandboxToolStatement{}, ErrNotFound
	}
	r, err := s.q.GetSandboxToolStatement(ctx, s.pool, sqlc.GetSandboxToolStatementParams{AccountID: accountID, ID: id})
	if errors.Is(err, pgx.ErrNoRows) {
		return SandboxToolStatement{}, ErrNotFound
	}
	if err != nil {
		return SandboxToolStatement{}, fmt.Errorf("get tool statement: %w", err)
	}
	return sandboxToolStatementFrom(r)
}

// HandoffSandboxToolStatement records the provider invoice a statement
// was exported as; the same invoice again is a no-op.
func (s *Store) HandoffSandboxToolStatement(ctx context.Context, accountID, id, invoiceID string) error {
	n, err := s.q.HandoffSandboxToolStatement(ctx, s.pool, sqlc.HandoffSandboxToolStatementParams{AccountID: accountID, ID: id,
		InvoiceID: invoiceID})
	if err != nil {
		return fmt.Errorf("hand off tool statement: %w", err)
	}
	if n == 0 {
		if _, err := s.SandboxToolStatement(ctx, accountID, id); err != nil {
			return err
		}
		return ErrSandboxToolStatementHandedOff
	}
	return nil
}

func sandboxToolStatementFrom(r sqlc.GetSandboxToolStatementRow) (SandboxToolStatement, error) {
	st := SandboxToolStatement{ID: r.ID, AccountID: r.AccountID, GranteeKind: r.GranteeKind, GranteeID: r.GranteeID,
		GranteeLabel: r.GranteeLabel, PeriodStart: r.PeriodStart.Time.UTC(), Currency: r.Currency, TotalMillicents: r.TotalMillicents,
		HandoffInvoiceID: r.HandoffInvoiceID, FinalizedAt: optTime(r.FinalizedAt)}
	if err := json.Unmarshal(r.Lines, &st.Lines); err != nil {
		return SandboxToolStatement{}, fmt.Errorf("decode statement lines: %w", err)
	}
	return st, nil
}
