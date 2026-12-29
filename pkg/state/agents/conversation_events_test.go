package agents_test

// adr: 20261224213000 amendment 7 — each message a user sent ends in one
// event, however it ends, and a deleted conversation sends none.

import (
	"encoding/json"
	"fmt"
	"strings"
	"testing"

	"github.com/google/uuid"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/state/agents"
)

func (c conversationTest) listen(account string, events ...string) {
	c.Helper()
	c.exec(`INSERT INTO app_webhooks (id, account_id, scope, event_filter) VALUES (gen_random_uuid(), $1, 'account', $2)`, account, events)
}

// heard returns the conversation events queued so far, by the user's message.
func (c conversationTest) heard(id string) (string, map[int64]api.AgentConversationWebhookPayload) {
	c.Helper()
	rows, err := c.pool.Query(c.ctx, `SELECT event, payload FROM app_webhook_deliveries WHERE event LIKE 'agent_conversation.%' AND account_id=$1
		ORDER BY (payload->>'message_seq')::bigint`, c.account)
	if err != nil {
		c.Fatal(err)
	}
	defer rows.Close()
	var out []string
	payloads := map[int64]api.AgentConversationWebhookPayload{}
	for rows.Next() {
		var event string
		var raw []byte
		var p api.AgentConversationWebhookPayload
		if err := rows.Scan(&event, &raw); err != nil {
			c.Fatal(err)
		}
		if err := json.Unmarshal(raw, &p); err != nil || p.ConversationID != id || p.Agent != "triage" || p.AgentID == "" {
			c.Fatalf("payload %s: %v", raw, err)
		}
		out = append(out, fmt.Sprintf("%d:%s:%s:%s", p.MessageSeq, strings.TrimPrefix(event, "agent_conversation."), p.Message.State, p.Message.Content))
		payloads[p.MessageSeq] = p
	}
	return strings.Join(out, " "), payloads
}

func TestConversationEvents(t *testing.T) {
	c := openConversations(t)
	c.listen(c.account, api.AgentConversationRepliedWebhookEvent, api.AgentConversationMessageFailedWebhookEvent, api.AgentRunFinishedWebhookEvent)
	c.listen(uuid.NewString(), api.AgentConversationRepliedWebhookEvent) // another account's
	conv := c.start("one")

	// The reply comes with its files and its question.
	claim := c.claim()
	if err := c.s.FinishRun(c.ctx, c.account, claim.RunID, claim.LeaseToken, agents.Finish{State: agents.StateSucceeded,
		Reply: agents.Reply{Text: "ONE", Question: &api.AgentConversationQuestion{Text: "Which?", Choices: []string{"a", "b"}}},
		Files: []agents.OutputFile{{Name: "a.csv", Size: 3, SHA256: strings.Repeat("ab", 32), Key: "agents/outputs/a"}}}); err != nil {
		t.Fatal(err)
	}
	c.send(conv.ID, "two") // seq 3
	c.end(c.claim(), agents.StateFailed, "partly", false)
	// Stopped: one before its VM started, one that waited.
	c.send(conv.ID, "three") // seq 5
	c.send(conv.ID, "four")  // seq 6
	if _, err := c.s.StopConversation(c.ctx, c.account, conv.ID); err != nil {
		t.Fatal(err)
	}
	// Refused when its turn comes.
	c.send(conv.ID, "five") // seq 8
	c.send(conv.ID, "six")  // seq 9
	c.exec(`UPDATE agents SET state='deleted', deleted_at=now() WHERE account_id=$1`, c.account)
	c.end(c.claim(), agents.StateSucceeded, "FIVE", false)

	got, payloads := c.heard(conv.ID)
	want := "1:replied:done:ONE 3:message_failed:failed:partly 5:message_failed:cancelled: 6:message_failed:cancelled:four 8:replied:done:FIVE 9:message_failed:failed:six"
	if got != want {
		t.Fatalf("heard %s\nwant  %s", got, want)
	}
	first := payloads[1].Message
	if first.Seq != 2 || first.ReplyTo != 1 || first.RunID != claim.RunID || first.Question == nil || first.Question.Text != "Which?" ||
		len(first.Files) != 1 || first.Files[0].Name != "a.csv" {
		t.Errorf("reply %+v", first)
	}
	if e := payloads[3].Message.Error; e == nil || e.Code != agents.StateFailed {
		t.Errorf("a failed turn's error %+v", e)
	}
	if e := payloads[9].Message.Error; e == nil || e.Code != "agent_not_found" || e.Message == "" {
		t.Errorf("a refused message's error %+v", e)
	}
	if n := c.count(`SELECT count(*) FROM app_webhook_deliveries WHERE event='agent_run.finished'`); n != 4 {
		t.Errorf("%d runs announced, want 4", n)
	}
}

func TestDeletedConversationIsNotAnnounced(t *testing.T) {
	c := openConversations(t)
	c.listen(c.account, api.AgentConversationRepliedWebhookEvent, api.AgentConversationMessageFailedWebhookEvent, api.AgentRunFinishedWebhookEvent)
	conv := c.start("one")
	c.send(conv.ID, "two")
	if err := c.s.DeleteConversation(c.ctx, c.account, conv.ID); err != nil {
		t.Fatal(err)
	}
	if got, _ := c.heard(conv.ID); got != "" {
		t.Errorf("heard %s", got)
	}
	if n := c.count(`SELECT count(*) FROM app_webhook_deliveries WHERE event='agent_run.finished'`); n != 1 {
		t.Errorf("the cancelled run was announced %d times", n)
	}
}
