package agents

import (
	"context"
	"fmt"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgtype"

	"github.com/onebox-faas/faas/pkg/state/agents/sqlc"
)

// CreatorCaps bounds the open sessions an agent connection, and the keyless
// CI run it acts for, may hold (ADR-20261213183141 §1, §2). The zero value
// caps nothing: a person's sign-in and a key that is not an agent
// connection have no such cap.
type CreatorCaps struct {
	// Enforce turns the caps on.
	Enforce bool
	// KeyMax caps the connection's open sessions.
	KeyMax int
	// RunTokenID is the keyless CI run token creating the sessions, recorded
	// on each; RunTokenIDs are every token of its run, and RunMax caps the
	// open sessions they created.
	RunTokenID  string
	RunTokenIDs []string
	RunMax      int
}

// Limit names of the caps, as a LimitError and the API name them.
const (
	LimitAgentConnectionSandboxes = "AgentConnectionSandboxes"
	LimitKeylessRunSandboxes      = "KeylessRunSandboxes"
)

// checkCreatorCaps refuses adding sessions past keyID's caps. It runs under
// the account's agent lock, which every session insert holds, so the count
// includes the inserts before it in the same transaction.
func (s *Store) checkCreatorCaps(ctx context.Context, tx pgx.Tx, keyID string, c CreatorCaps, adding int) error {
	if !c.Enforce || keyID == "" {
		return nil
	}
	open, err := s.q.CountOpenSandboxSessionsByKey(ctx, tx, keyID)
	if err != nil {
		return fmt.Errorf("count the connection's open sessions: %w", err)
	}
	if need := int(open) + adding; need > c.KeyMax {
		return &LimitError{Limit: LimitAgentConnectionSandboxes, Max: c.KeyMax, Observed: need}
	}
	if c.RunTokenID == "" {
		return nil
	}
	ids := make([]pgtype.UUID, 0, len(c.RunTokenIDs)+1)
	for _, id := range append([]string{c.RunTokenID}, c.RunTokenIDs...) {
		if u, err := uuid.Parse(id); err == nil {
			ids = append(ids, pgtype.UUID{Bytes: u, Valid: true})
		}
	}
	run, err := s.q.CountOpenSandboxSessionsByRunTokens(ctx, tx, sqlc.CountOpenSandboxSessionsByRunTokensParams{KeyID: keyID, TokenIds: ids})
	if err != nil {
		return fmt.Errorf("count the run's open sessions: %w", err)
	}
	if need := int(run) + adding; need > c.RunMax {
		return &LimitError{Limit: LimitKeylessRunSandboxes, Max: c.RunMax, Observed: need}
	}
	return nil
}
