package outbound

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"mime"
	"strings"
	"time"

	"github.com/google/uuid"

	"github.com/onebox-faas/faas/pkg/agentcontent"
	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/safetext"
)

// Live text (ADR-20261224213000 §11): while a model answers a conversation's
// turn, the gateway keeps what it has said so far, and the tool it asked for
// last (amendment 5), as a draft that clients follow. A draft is best effort: it never delays or fails a call, and the
// saved reply replaces it.

// AgentConversationDrafts stores the text a turn's model is writing. The run
// spend ledger may implement it.
type AgentConversationDrafts interface {
	// SaveConversationDraft replaces the run's draft with what one model
	// call said and does, while the run holds its lease.
	SaveConversationDraft(ctx context.Context, run AgentRunIdentity, callID string, said turnDraft) error
}

// turnDraft is what a model call said so far, and the tool it asked for since.
type turnDraft struct{ text, activity string }

const (
	draftFlushEvery  = 300 * time.Millisecond
	draftSaveTimeout = 2 * time.Second
	// draftMessageMatch is how much of the user's message a request must
	// repeat to be the conversation's own.
	draftMessageMatch = 200
	// draftToolNameMaxBytes is the longest tool name a draft repeats.
	draftToolNameMaxBytes = 128
)

// conversationDraft follows one streamed answer. Write runs on the call's
// goroutine and only parses; saves run on their own, one at a time.
type conversationDraft struct {
	save   func(turnDraft)
	now    func() time.Time
	stream answerStream
	line   []byte
	said   strings.Builder
	tool   string // asked for last, if nothing was said since
	saved  time.Time
	last   *turnDraft    // the last save
	busy   chan struct{} // holds one token while a save runs
	ended  bool          // the provider finished the answer
}

func newConversationDraft(save func(turnDraft)) *conversationDraft {
	d := &conversationDraft{save: save, now: time.Now, busy: make(chan struct{}, 1)}
	d.stream.heard = d.hear
	d.stream.called = func(tool string) { d.tool = toolName(tool) }
	return d
}

// conversationDraft returns nil when the call shows nothing: it is no
// conversation's, its answer is not a text stream, or it is one of the
// harness's side calls.
func (h *Handler) conversationDraft(ctx context.Context, run AgentRunIdentity, grant AgentRunGrant, ai *aiRequest, contentType string) *conversationDraft {
	drafts, ok := h.AgentRunSpend.(AgentConversationDrafts)
	mediaType, _, err := mime.ParseMediaType(contentType)
	if !ok || grant.TurnMessage == "" || ai == nil || err != nil || mediaType != "text/event-stream" || !answersMessage(ai.body, grant.TurnMessage) {
		return nil
	}
	ctx, callID := context.WithoutCancel(ctx), uuid.NewString()
	return newConversationDraft(func(said turnDraft) {
		ctx, cancel := context.WithTimeout(ctx, draftSaveTimeout)
		defer cancel()
		_ = drafts.SaveConversationDraft(ctx, run, callID, said)
	})
}

// answersMessage reports whether a request is the agent's own work on the
// user's message. A harness also asks models for titles and summaries, which
// declare no tools, and starts subagents, which get other prompts.
func answersMessage(body []byte, message string) bool {
	var request struct {
		Tools []json.RawMessage `json:"tools"`
	}
	if json.Unmarshal(body, &request) != nil || len(request.Tools) == 0 {
		return false
	}
	head := strings.TrimSpace(safetext.Truncate(strings.TrimSpace(message), draftMessageMatch))
	var quoted bytes.Buffer
	enc := json.NewEncoder(&quoted)
	enc.SetEscapeHTML(false) // as JavaScript and Rust write JSON
	if head == "" || enc.Encode(head) != nil {
		return false
	}
	return bytes.Contains(body, bytes.Trim(bytes.TrimSpace(quoted.Bytes()), `"`))
}

// hear takes prose as the stream parser reads it; a tool call ends a
// paragraph and is told as "".
func (d *conversationDraft) hear(text string) {
	if strings.TrimSpace(text) != "" {
		d.tool = ""
	}
	if text == "" && d.said.Len() > 0 {
		text = "\n\n"
	}
	if d.said.Len() < api.AgentConversationDraftMaxBytes {
		d.said.WriteString(text)
	}
}

func (d *conversationDraft) Write(p []byte) {
	if d == nil {
		return
	}
	d.line = append(d.line, p...)
	for {
		end := bytes.IndexByte(d.line, '\n')
		if end < 0 {
			break
		}
		if payload, ok := bytes.CutPrefix(bytes.TrimSpace(d.line[:end]), []byte("data:")); ok {
			d.stream.add(bytes.TrimSpace(payload))
		}
		d.line = d.line[end+1:]
	}
	if len(d.line) > api.AgentRunContentCaptureMaxBytes {
		d.line = nil
	}
	if d.now().Sub(d.saved) < draftFlushEvery {
		return
	}
	// The first save also ends what the call before it did.
	now := d.draft()
	if d.last != nil && now == *d.last {
		return
	}
	select {
	case d.busy <- struct{}{}:
		d.saved, d.last = d.now(), &now
		go d.flush(now)
	default: // the next write tries again
	}
}

// end notes that the provider finished the answer.
func (d *conversationDraft) end() {
	if d != nil {
		d.ended = true
	}
}

// Close saves the last draft after the save that runs, without making the
// call wait for either.
func (d *conversationDraft) Close() {
	if d == nil {
		return
	}
	now := d.draft()
	if d.last == nil && now == (turnDraft{}) {
		return
	}
	go func() {
		d.busy <- struct{}{}
		d.flush(now)
	}()
}

// draft is what was said so far. Until the answer has ended its last word is
// held back: half a secret would not be recognized.
func (d *conversationDraft) draft() turnDraft {
	text := d.said.String()
	if !d.ended {
		text = text[:strings.LastIndexAny(text, agentcontent.WordEnds)+1]
	}
	return turnDraft{text: text, activity: d.tool}
}

func (d *conversationDraft) flush(said turnDraft) {
	defer func() { <-d.busy }()
	if said.text != "" {
		said.text = agentcontent.Clean(said.text)
	}
	d.save(said)
}

// toolName is a tool as clients may see it. The model writes the name, so
// one that cannot be a tool's is not repeated.
func toolName(name string) string {
	plain := func(r rune) bool {
		return r >= 'a' && r <= 'z' || r >= 'A' && r <= 'Z' || r >= '0' && r <= '9' || strings.ContainsRune("_-.:", r)
	}
	if len(name) > draftToolNameMaxBytes || strings.TrimFunc(name, plain) != "" || agentcontent.Clean(name) != name {
		return "tool"
	}
	return name
}

// SaveConversationDraft implements AgentConversationDrafts. A run that ended
// writes nothing. A call that has said nothing yet keeps the text of the one
// before it, so that clients do not see it vanish.
func (a *PostgresAgentRuns) SaveConversationDraft(ctx context.Context, run AgentRunIdentity, callID string, said turnDraft) error {
	if _, err := a.pool.Exec(ctx, `
		INSERT INTO agent_conversation_drafts AS d (run_id, call_id, content, activity)
		SELECT run.id, $3::uuid, $4, $5 FROM agent_runs run
		 WHERE run.id = $1::uuid AND run.lease_token = $2 AND run.state = 'running'
		ON CONFLICT (run_id) DO UPDATE SET
		       call_id = CASE WHEN excluded.content = '' THEN d.call_id ELSE excluded.call_id END,
		       content = CASE WHEN excluded.content = '' THEN d.content ELSE excluded.content END,
		       activity = excluded.activity, updated_at = now()`,
		run.RunID, run.LeaseToken, callID, safetext.Truncate(said.text, api.AgentConversationDraftMaxBytes), said.activity); err != nil {
		return fmt.Errorf("save conversation draft: %w", err)
	}
	return nil
}
