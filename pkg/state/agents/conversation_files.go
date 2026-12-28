package agents

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"slices"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/state/agents/sqlc"
)

// Files users send in a conversation (ADR-20261224213000 amendment 6). Each
// is uploaded first, and then taken by one message.

var (
	// ErrConversationFileNotFound means a message names a file that was not
	// uploaded to its conversation, was sent already or is too old.
	ErrConversationFileNotFound = errors.New("agents: conversation file not found")
	// ErrConversationFilesTooLarge means one message has too much in files.
	ErrConversationFilesTooLarge = errors.New("agents: the message's files are too large together")
	// ErrConversationFileNames means two files of a message share a name.
	ErrConversationFileNames = errors.New("agents: two files of the message have the same name")
	// ErrConversationBudget means a conversation's model budget is spent.
	ErrConversationBudget = errors.New("agents: the conversation's model budget is spent")
)

// NewConversationFile is a file about to be stored.
type NewConversationFile struct {
	Name  string
	Bytes int64
	// AccountBytes is what the account's plan lets it store.
	AccountBytes int64
}

// ConversationFile is a file a user sent.
type ConversationFile struct {
	Seq     int64 // the message it came with
	Current bool  // that is the turn's own message
	Name    string
	Bytes   int64
	SHA256  string // "sha256:" and the digest in hex
	Key     string // of its contents in the artifact store
}

// ReserveConversationFile records a file before its contents are stored, so
// the sweep finds every object. It returns the file's ID and object key; the
// file can be sent once CompleteConversationFile has its digest.
func (s *Store) ReserveConversationFile(ctx context.Context, accountID, conversationID string, f NewConversationFile) (id, key string, err error) {
	err = s.locked(ctx, accountID, func(tx pgx.Tx) error {
		c, err := s.conversation(ctx, tx, accountID, conversationID)
		if err != nil {
			return err
		}
		if c.CustomerStarted {
			return ErrCustomerConversation
		}
		used, err := s.q.AgentConversationFileUse(ctx, tx, sqlc.AgentConversationFileUseParams{ConversationID: c.ID, AccountID: accountID})
		if err != nil {
			return fmt.Errorf("read stored conversation files: %w", err)
		}
		switch {
		case used.ConversationFiles >= api.AgentConversationFilesMax:
			return &LimitError{Limit: "AgentConversationFilesMax", Max: api.AgentConversationFilesMax, Observed: int(used.ConversationFiles)}
		case used.ConversationBytes+f.Bytes > api.AgentConversationFileBytesMax:
			return &LimitError{Limit: "AgentConversationFileBytesMax", Max: api.AgentConversationFileBytesMax, Observed: int(used.ConversationBytes + f.Bytes)}
		case used.AccountBytes+f.Bytes > f.AccountBytes:
			return &LimitError{Limit: "AgentConversationFileBytesPerAccount", Max: int(f.AccountBytes), Observed: int(used.AccountBytes + f.Bytes)}
		}
		id = uuid.NewString()
		key = "agents/conversation-files/" + accountID + "/" + id
		if err := s.q.InsertAgentConversationFile(ctx, tx, sqlc.InsertAgentConversationFileParams{ID: id, AccountID: accountID, ConversationID: c.ID,
			Name: f.Name, Bytes: f.Bytes, ObjectKey: key}); err != nil {
			return fmt.Errorf("record conversation file: %w", err)
		}
		return nil
	})
	return id, key, err
}

// CompleteConversationFile makes a stored file ready to send.
func (s *Store) CompleteConversationFile(ctx context.Context, id, sha256 string) error {
	n, err := s.q.CompleteAgentConversationFile(ctx, s.pool, sqlc.CompleteAgentConversationFileParams{Sha256: sha256, ID: id})
	if err != nil {
		return fmt.Errorf("complete conversation file: %w", err)
	}
	if n != 1 {
		return ErrConversationFileNotFound
	}
	return nil
}

// ForgetConversationFile drops a file whose object is gone.
func (s *Store) ForgetConversationFile(ctx context.Context, id string) error {
	if err := s.q.DeleteAgentConversationFile(ctx, s.pool, id); err != nil {
		return fmt.Errorf("forget conversation file: %w", err)
	}
	return nil
}

// attachFiles gives uploaded files to a new message, all or none of them.
func (s *Store) attachFiles(ctx context.Context, tx pgx.Tx, conversationID string, seq int64, ids []string) error {
	if len(ids) == 0 {
		return nil
	}
	if slices.ContainsFunc(ids, func(id string) bool { return !isUUID(id) }) {
		return ErrConversationFileNotFound
	}
	found, err := s.q.UnsentAgentConversationFiles(ctx, tx, sqlc.UnsentAgentConversationFilesParams{ConversationID: conversationID, Ids: ids,
		TtlSeconds: api.AgentConversationFileUnsentTTLSec})
	if err != nil {
		return fmt.Errorf("read the message's files: %w", err)
	}
	if len(found) != len(ids) {
		return ErrConversationFileNotFound
	}
	var total int64
	names := map[string]bool{}
	for _, f := range found {
		if names[f.Name] {
			return ErrConversationFileNames
		}
		names[f.Name] = true
		total += f.Bytes
	}
	if total > api.AgentConversationTurnFileBytesMax {
		return ErrConversationFilesTooLarge
	}
	if err := s.q.AttachAgentConversationFiles(ctx, tx, sqlc.AttachAgentConversationFilesParams{Seq: seq, ConversationID: conversationID, Ids: ids}); err != nil {
		return fmt.Errorf("attach the message's files: %w", err)
	}
	return nil
}

// turnFiles are the files a turn gets: its message's own, then the newest
// earlier ones that still fit.
func (s *Store) turnFiles(ctx context.Context, tx pgx.Tx, runID string) ([]ConversationFile, error) {
	rows, err := s.q.AgentConversationTurnFiles(ctx, tx, sqlc.AgentConversationTurnFilesParams{RunID: runID, MaxRows: api.AgentConversationTurnFilesMax})
	if err != nil {
		return nil, fmt.Errorf("read the turn's files: %w", err)
	}
	var out []ConversationFile
	var total int64
	for _, r := range rows {
		if total+r.Bytes > api.AgentConversationTurnFileBytesMax {
			continue
		}
		total += r.Bytes
		out = append(out, ConversationFile{Seq: r.Seq, Current: r.IsCurrent, Name: r.Name, Bytes: r.Bytes, SHA256: r.Sha256, Key: r.ObjectKey})
	}
	return out, nil
}

// LeftoverFile is a file to delete, object first.
type LeftoverFile struct{ ID, Key string }

// LeftoverConversationFiles lists up to api.AgentConversationBatch files whose
// conversation is gone, or that no message took in time.
func (s *Store) LeftoverConversationFiles(ctx context.Context) ([]LeftoverFile, error) {
	rows, err := s.q.ListLeftoverAgentConversationFiles(ctx, s.pool, sqlc.ListLeftoverAgentConversationFilesParams{
		TtlSeconds: api.AgentConversationFileUnsentTTLSec, MaxRows: api.AgentConversationBatch})
	if err != nil {
		return nil, fmt.Errorf("list leftover conversation files: %w", err)
	}
	out := make([]LeftoverFile, 0, len(rows))
	for _, r := range rows {
		out = append(out, LeftoverFile{ID: r.ID, Key: r.ObjectKey})
	}
	return out, nil
}

// SetConversationBudget changes what a conversation's model calls may cost
// together; 0 takes the limit away. A turn that runs keeps the one it got.
func (s *Store) SetConversationBudget(ctx context.Context, accountID, id string, millicents int64) (Conversation, error) {
	var out Conversation
	err := s.locked(ctx, accountID, func(tx pgx.Tx) error {
		c, err := s.conversation(ctx, tx, accountID, id)
		if err != nil {
			return err
		}
		if err := s.q.SetAgentConversationBudget(ctx, tx, sqlc.SetAgentConversationBudgetParams{AiBudgetMillicents: optInt8(millicents),
			ConversationID: c.ID}); err != nil {
			return fmt.Errorf("set conversation budget: %w", err)
		}
		c.BudgetMillicents = millicents
		out = c
		return nil
	})
	return out, err
}

// budgetSpent reports whether a conversation may start no more turns.
func (c Conversation) budgetSpent() bool {
	return c.BudgetMillicents > 0 && c.SpentMillicents >= c.BudgetMillicents
}

func messageFiles(raw []byte) ([]OutputFile, error) {
	var files []OutputFile
	if err := json.Unmarshal(raw, &files); err != nil {
		return nil, fmt.Errorf("decode a message's files: %w", err)
	}
	return files, nil
}
