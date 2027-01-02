package agents

import (
	"context"
	"errors"
	"fmt"
	"slices"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgtype"

	"github.com/onebox-faas/faas/pkg/state/agents/sqlc"
)

// Edits of a conversation (ADR-20261224213000 amendment 8). A user's message
// may take the place of the last one: the turn of that one is taken back, so
// no later turn reads its messages or starts from its files. The messages stay
// stored, for the runs they paid for.

// replacedMessage is what a new message takes over from the one it replaces.
type replacedMessage struct {
	untrusted bool
	files     bool // the old message's files go with the new one
}

// replaceable checks that m may take the place of the message it names, and
// gives m that message's text when it has none of its own.
func (s *Store) replaceable(ctx context.Context, tx pgx.Tx, c Conversation, m *NewMessage) (replacedMessage, error) {
	if c.RunID != "" || c.Queued > 0 {
		return replacedMessage{}, ErrConversationBusy
	}
	row, err := s.q.ReplaceableAgentConversationMessage(ctx, tx, sqlc.ReplaceableAgentConversationMessageParams{ConversationID: c.ID, Seq: m.Replaces})
	if errors.Is(err, pgx.ErrNoRows) {
		return replacedMessage{}, ErrMessageNotLast
	}
	if err != nil {
		return replacedMessage{}, fmt.Errorf("read the message to replace: %w", err)
	}
	if m.Content == "" {
		m.Content = row.Content
	}
	return replacedMessage{untrusted: row.Untrusted, files: m.Files == nil && row.Files > 0}, nil
}

// replace takes the message m names and all after it out of the conversation,
// for the message at seq. It returns the first message that one stands for.
func (s *Store) replace(ctx context.Context, tx pgx.Tx, c Conversation, m NewMessage, seq int64, last replacedMessage) (pgtype.Int8, error) {
	first, err := s.q.ReplaceAgentConversationMessages(ctx, tx, sqlc.ReplaceAgentConversationMessagesParams{ConversationID: c.ID, Seq: m.Replaces, ReplacedBy: seq})
	if err != nil {
		return pgtype.Int8{}, fmt.Errorf("replace messages: %w", err)
	}
	if last.files {
		if err := s.q.MoveAgentConversationFiles(ctx, tx, sqlc.MoveAgentConversationFilesParams{ConversationID: c.ID, FromSeq: m.Replaces, Seq: seq}); err != nil {
			return pgtype.Int8{}, fmt.Errorf("move the message's files: %w", err)
		}
	}
	for _, forget := range []func(context.Context, sqlc.DBTX, string) error{s.q.ExpireOlderConversationWorkspaces, s.q.DropReplacedMemoryJobs,
		s.undoMemories} {
		if err := forget(ctx, tx, c.ID); err != nil {
			return pgtype.Int8{}, fmt.Errorf("forget the replaced turn: %w", err)
		}
	}
	return pgtype.Int8{Int64: first, Valid: true}, nil
}

// undoMemories deletes what replaced turns taught the agent, and brings back
// the facts they had replaced.
func (s *Store) undoMemories(ctx context.Context, tx sqlc.DBTX, conversationID string) error {
	superseded, err := s.q.TakeSupersededMemories(ctx, tx, conversationID)
	if err != nil {
		return err
	}
	if err := s.q.EraseReplacedMemories(ctx, tx, conversationID); err != nil {
		return err
	}
	for _, m := range superseded {
		if err := s.q.RestoreAgentRunMemory(ctx, tx, sqlc.RestoreAgentRunMemoryParams{AccountID: m.AccountID, AgentID: m.AgentID,
			TenantID: optText(m.TenantID), Fact: m.Fact}); err != nil {
			return err
		}
	}
	return nil
}

// ConversationUpdate is what to change; nil keeps a field.
type ConversationUpdate struct {
	// BudgetMillicents is what the model calls of all turns may cost together;
	// 0 takes the limit away.
	BudgetMillicents *int64
	// Version is the agent version of the next turns; 0 is the one a new
	// conversation gets. While a new version rolls out, 0 keeps the version
	// the conversation has if it is one of the two, and is the old one
	// otherwise: a move is no run that the rollout may count.
	Version *int
	Limits  ConversationLimits
}

// UpdateConversation changes an open conversation. A turn that runs keeps the
// version and the budget it started with.
func (s *Store) UpdateConversation(ctx context.Context, accountID, id string, u ConversationUpdate) (Conversation, error) {
	var out Conversation
	err := s.locked(ctx, accountID, func(tx pgx.Tx) error {
		c, err := s.conversation(ctx, tx, accountID, id)
		if err != nil {
			return err
		}
		if c.CustomerStarted { // the customer pays for each message, and bought the version it talks to
			return ErrCustomerConversation
		}
		if u.Version != nil {
			if err := s.moveToVersion(ctx, tx, accountID, c, u); err != nil {
				return err
			}
		}
		if u.BudgetMillicents != nil {
			if err := s.q.SetAgentConversationBudget(ctx, tx, sqlc.SetAgentConversationBudgetParams{AiBudgetMillicents: optInt8(*u.BudgetMillicents),
				ConversationID: c.ID}); err != nil {
				return fmt.Errorf("set conversation budget: %w", err)
			}
		}
		out, err = s.conversation(ctx, tx, accountID, id)
		return err
	})
	return out, err
}

func (s *Store) moveToVersion(ctx context.Context, tx pgx.Tx, accountID string, c Conversation, u ConversationUpdate) error {
	if !c.AgentActive { // another agent may have its name now
		return ErrNotFound
	}
	agent, err := s.activeAgent(ctx, tx, accountID, c.AgentName)
	if err != nil {
		return err
	}
	number, fixed := *u.Version, true
	if number == 0 {
		if number, fixed, err = s.defaultVersion(ctx, tx, accountID, c, agent); err != nil {
			return err
		}
	}
	version, _, err := s.conversationVersion(ctx, tx, NewConversation{AccountID: accountID, Version: number, TenantID: c.TenantID, Limits: u.Limits}, agent)
	if err != nil {
		return err
	}
	if err := s.q.SetAgentConversationVersion(ctx, tx, sqlc.SetAgentConversationVersionParams{ConversationID: c.ID, AgentVersion: int32(version.Version),
		VersionFixed: fixed}); err != nil {
		return fmt.Errorf("set conversation version: %w", err)
	}
	return nil
}

// defaultVersion is the version of a conversation that names none, and whether
// an offer fixes it. It writes nothing.
func (s *Store) defaultVersion(ctx context.Context, tx pgx.Tx, accountID string, c Conversation, agent Agent) (int, bool, error) {
	if c.TenantID != "" {
		offer, active, err := s.offer(ctx, tx, accountID, agent.ID)
		if err != nil && !errors.Is(err, ErrOfferNotFound) {
			return 0, false, err
		}
		if active {
			return offer.Version, true, nil
		}
	}
	versions, err := s.runnableVersions(ctx, tx, agent, accountID)
	if err != nil {
		return 0, false, err
	}
	if slices.Contains(versions, c.AgentVersion) {
		return c.AgentVersion, false, nil
	}
	return versions[len(versions)-1], false, nil
}
