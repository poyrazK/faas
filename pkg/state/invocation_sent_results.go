// adr: 20261225120000
package state

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5/pgtype"

	"github.com/onebox-faas/faas/pkg/state/sqlc"
)

// SentInvocationState is one invocation an app sent, without its result.
type SentInvocationState struct {
	ID    string
	State InvocationState
	// ResultBytes is the size of a finished invocation's result.
	ResultBytes int64
}

// SentInvocationReader reads many invocations one app sent (a function's
// map()). Ids the app did not send, and ids that no longer exist, are left
// out of the answer, so the caller cannot tell them apart.
type SentInvocationReader interface {
	SentInvocationStates(ctx context.Context, senderAppID string, ids []string) ([]SentInvocationState, error)
	SentInvocationResults(ctx context.Context, senderAppID string, ids []string) ([]Invocation, error)
}

var (
	_ SentInvocationReader = (*PgStore)(nil)
	_ SentInvocationReader = (*MemStore)(nil)
)

// TerminalInvocationStates are the states no dispatch leaves on its own.
func TerminalInvocationStates() []InvocationState {
	return []InvocationState{InvocationCompleted, InvocationFailed, InvocationCancelled,
		InvocationSuperseded, InvocationExpired, InvocationDeadLetter}
}

func sentInvocationIDs(senderAppID string, ids []string) (pgtype.UUID, []pgtype.UUID, error) {
	sender, err := uuid.Parse(senderAppID)
	if err != nil {
		return pgtype.UUID{}, nil, fmt.Errorf("%w: sender app id must be a UUID", ErrInvalidArgument)
	}
	out := make([]pgtype.UUID, 0, len(ids))
	for _, raw := range ids {
		id, err := uuid.Parse(raw)
		if err != nil {
			continue // only uuid-keyed invocations can have a send record
		}
		out = append(out, pgtype.UUID{Bytes: id, Valid: true})
	}
	return pgtype.UUID{Bytes: sender, Valid: true}, out, nil
}

func (s *PgStore) SentInvocationStates(ctx context.Context, senderAppID string, ids []string) ([]SentInvocationState, error) {
	sender, parsed, err := sentInvocationIDs(senderAppID, ids)
	if err != nil {
		return nil, err
	}
	terminal := make([]string, 0, len(TerminalInvocationStates()))
	for _, st := range TerminalInvocationStates() {
		terminal = append(terminal, string(st))
	}
	rows, err := sqlc.New().ListSentInvocationStates(ctx, s.pool, sqlc.ListSentInvocationStatesParams{
		TerminalStates: terminal, InvocationIds: parsed, SenderAppID: sender})
	if err != nil {
		return nil, fmt.Errorf("state: sent invocation states: %w", err)
	}
	out := make([]SentInvocationState, 0, len(rows))
	for _, row := range rows {
		out = append(out, SentInvocationState{ID: row.ID, State: InvocationState(row.State), ResultBytes: row.ResultBytes})
	}
	return out, nil
}

// SentInvocationResults returns only the fields a sender may read: id, state,
// outcome, attempts, result, last error and completion time.
func (s *PgStore) SentInvocationResults(ctx context.Context, senderAppID string, ids []string) ([]Invocation, error) {
	sender, parsed, err := sentInvocationIDs(senderAppID, ids)
	if err != nil {
		return nil, err
	}
	rows, err := sqlc.New().ListSentInvocationResults(ctx, s.pool, sqlc.ListSentInvocationResultsParams{
		InvocationIds: parsed, SenderAppID: sender})
	if err != nil {
		return nil, fmt.Errorf("state: sent invocation results: %w", err)
	}
	out := make([]Invocation, 0, len(rows))
	for _, row := range rows {
		inv := Invocation{ID: row.ID, State: InvocationState(row.State), Attempts: int(row.Attempts),
			Result: json.RawMessage(row.Result), LastError: row.LastError}
		if row.Outcome != "" {
			outcome := InvocationOutcome(row.Outcome)
			inv.Outcome = &outcome
		}
		if row.CompletedAt.Valid {
			at := row.CompletedAt.Time.In(time.UTC)
			inv.CompletedAt = &at
		}
		out = append(out, inv)
	}
	return out, nil
}

func (m *MemStore) SentInvocationStates(ctx context.Context, senderAppID string, ids []string) ([]SentInvocationState, error) {
	rows, err := m.SentInvocationResults(ctx, senderAppID, ids)
	if err != nil {
		return nil, err
	}
	out := make([]SentInvocationState, 0, len(rows))
	for _, inv := range rows {
		out = append(out, SentInvocationState{ID: inv.ID, State: inv.State, ResultBytes: int64(len(inv.Result))})
	}
	return out, nil
}

func (m *MemStore) SentInvocationResults(ctx context.Context, senderAppID string, ids []string) ([]Invocation, error) {
	out := make([]Invocation, 0, len(ids))
	seen := make(map[string]bool, len(ids))
	for _, id := range ids {
		if seen[id] {
			continue
		}
		seen[id] = true
		send, err := m.InvocationSend(ctx, id)
		if errors.Is(err, ErrNotFound) || err == nil && send.SenderAppID != senderAppID {
			continue
		}
		if err != nil {
			return nil, err
		}
		inv, err := m.InvocationByID(ctx, id)
		if errors.Is(err, ErrNotFound) {
			continue
		}
		if err != nil {
			return nil, err
		}
		out = append(out, inv)
	}
	return out, nil
}
