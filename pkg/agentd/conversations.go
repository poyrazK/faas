package agentd

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"sync"

	"github.com/onebox-faas/faas/pkg/agentcontent"
	"github.com/onebox-faas/faas/pkg/api"
	agentstore "github.com/onebox-faas/faas/pkg/state/agents"
	"github.com/onebox-faas/faas/pkg/storage"
)

// Conversations (ADR-20261224213000). A run that is a conversation's turn
// saves what its harness answered. agentd then starts the next waiting turn,
// and removes conversations that were deleted or expired.

// ConversationStore is what agentd needs of conversations;
// *agentstore.Store implements it.
type ConversationStore interface {
	AdvanceRunConversation(ctx context.Context, accountID, runID string) error
	AdvanceConversations(ctx context.Context) error
	EndedConversations(ctx context.Context) ([]agentstore.EndedConversation, error)
	ConversationFiles(ctx context.Context, id string) ([]string, error)
	RemoveConversation(ctx context.Context, c agentstore.EndedConversation) error
	PruneConversationLeftovers(ctx context.Context) error
	LeftoverConversationFiles(ctx context.Context) ([]agentstore.LeftoverFile, error)
	ForgetConversationFile(ctx context.Context, id string) error
}

// WithConversations starts conversations' waiting turns and removes ended
// conversations. open is called when there is an output file to delete.
func (a *Agentd) WithConversations(store ConversationStore, open func(context.Context) (storage.StorageBackend, error)) *Agentd {
	a.conversations = &conversations{store: store, open: open}
	return a
}

type conversations struct {
	store   ConversationStore
	open    func(context.Context) (storage.StorageBackend, error)
	mu      sync.Mutex
	backend storage.StorageBackend // opened by the first who needs it
}

func (c *conversations) storage(ctx context.Context) (storage.StorageBackend, error) {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.backend == nil {
		backend, err := c.open(context.WithoutCancel(ctx)) // it outlives the first run that needs it
		if err != nil {
			return nil, fmt.Errorf("open the artifact store: %w", err)
		}
		c.backend = backend
	}
	return c.backend, nil
}

// replyOutputBytes bounds the standard output kept to find a turn's reply:
// Claude Code prints its answer inside one JSON object that also lists usage.
const replyOutputBytes = 256 << 10

// tailBuffer keeps the last max bytes written to it.
type tailBuffer struct {
	max     int
	buf     []byte
	dropped bool
}

func (t *tailBuffer) write(p []byte) {
	t.buf = append(t.buf, p...)
	if over := len(t.buf) - t.max; over > 0 {
		t.buf = append(t.buf[:0], t.buf[over:]...)
		t.dropped = true
	}
}

// noteReply keeps a conversation turn's standard output.
func (r *run) noteReply(stream string, chunk []byte) {
	if r.claim.ConversationID != "" && stream == "stdout" {
		r.reply.max = replyOutputBytes
		r.reply.write(chunk)
	}
}

// savedReply is the text a turn answered: `reply` of its result.json, else
// the result Claude Code prints as JSON, else its standard output
// (ADR-20261224213000 §4). Credentials are redacted, and a long reply keeps
// its end. `question` of its result.json is what it asks the user
// (amendment 5); one that is not valid is left out, like such a reply.
func savedReply(result json.RawMessage, stdout []byte, dropped bool) agentstore.Reply {
	text, cut := string(stdout), dropped
	if named, ok := namedReply(result); ok {
		text, cut = named, false
	} else if printed, ok := claudeReply(stdout); ok {
		text, cut = printed, false
	}
	text = strings.TrimSpace(agentcontent.CleanTail(text, cut))
	if len(text) > api.AgentConversationReplyMaxBytes {
		text, cut = strings.ToValidUTF8(text[len(text)-api.AgentConversationReplyMaxBytes:], ""), true
	}
	return agentstore.Reply{Text: text, Truncated: cut, Question: namedQuestion(result)}
}

func namedQuestion(result json.RawMessage) *api.AgentConversationQuestion {
	var out struct {
		Question *api.AgentConversationQuestion `json:"question"`
	}
	if len(result) == 0 || json.Unmarshal(result, &out) != nil || out.Question == nil {
		return nil
	}
	q, err := agentcontent.Question(*out.Question)
	if err != nil {
		return nil
	}
	return &q
}

func namedReply(result json.RawMessage) (string, bool) {
	var out struct {
		Reply *string `json:"reply"`
	}
	if len(result) == 0 || json.Unmarshal(result, &out) != nil || out.Reply == nil {
		return "", false
	}
	return *out.Reply, true
}

// claudeReply reads `claude -p --output-format json`. An error result has
// no text; its run's outcome says what went wrong.
func claudeReply(stdout []byte) (string, bool) {
	var out struct {
		Type   string `json:"type"`
		Result string `json:"result"`
	}
	stdout = bytes.TrimSpace(stdout)
	if len(stdout) == 0 || stdout[0] != '{' || json.Unmarshal(stdout, &out) != nil || out.Type != "result" {
		return "", false
	}
	return out.Result, true
}

// advanceConversation starts the next turn after a run ended. The sweep
// starts it when this fails.
func (a *Agentd) advanceConversation(ctx context.Context, claim agentstore.Claim) {
	if a.conversations == nil || claim.ConversationID == "" {
		return
	}
	if err := a.conversations.store.AdvanceRunConversation(ctx, claim.AccountID, claim.RunID); err != nil && ctx.Err() == nil {
		a.log.Warn("agentd: start the next conversation turn", "run_id", claim.RunID, "err", err)
	}
}

// AdvanceConversationsOnce starts turns that no run's end started.
func (a *Agentd) AdvanceConversationsOnce(ctx context.Context) error {
	if a.conversations == nil {
		return nil
	}
	return a.conversations.store.AdvanceConversations(ctx)
}

// PruneConversationsOnce removes ended conversations: their output files
// first, then what was said. One that fails is tried again next time.
func (a *Agentd) PruneConversationsOnce(ctx context.Context) error {
	c := a.conversations
	if c == nil {
		return nil
	}
	total := 0
	var firstErr error
	for range pruneBatches {
		batch, err := c.store.EndedConversations(ctx)
		if err != nil {
			return errors.Join(firstErr, err)
		}
		removed := 0
		for _, ended := range batch {
			if err := c.remove(ctx, ended); err == nil {
				removed++
			} else if firstErr == nil {
				firstErr = err
			}
		}
		total += removed
		if removed == 0 {
			break
		}
	}
	if total > 0 {
		a.log.Info("agentd: removed ended conversations", "count", total)
	}
	return errors.Join(firstErr, c.removeLeftoverFiles(ctx), c.store.PruneConversationLeftovers(ctx))
}

func (c *conversations) remove(ctx context.Context, ended agentstore.EndedConversation) error {
	keys, err := c.store.ConversationFiles(ctx, ended.ID)
	if err != nil {
		return err
	}
	for _, key := range keys {
		if err := c.deleteObject(ctx, key); err != nil {
			return fmt.Errorf("delete an output file of conversation %s: %w", ended.ID, err)
		}
	}
	return c.store.RemoveConversation(ctx, ended)
}
