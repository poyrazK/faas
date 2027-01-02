package agents_test

// adr: 20261224213000 — one turn at a time, one reply per turn however it
// ends, the transcript when there is no workspace, and nothing said is left
// after a conversation is removed.

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/state/agents"
)

type conversationTest struct {
	*testing.T
	ctx     context.Context
	pool    *pgxpool.Pool
	s       *agents.Store
	account string
	limits  agents.ConversationLimits
}

func openConversations(t *testing.T) conversationTest {
	t.Helper()
	pool := open(t)
	c := conversationTest{T: t, ctx: context.Background(), pool: pool, s: agents.New(pool), account: uuid.NewString(),
		limits: agents.ConversationLimits{Open: 5, Runs: roomy}}
	c.exec(`INSERT INTO accounts (id, plan) VALUES ($1, 'pro')`, c.account)
	if _, _, err := c.s.CreateAgent(c.ctx, c.account, "triage", "", spec(), 10); err != nil {
		t.Fatal(err)
	}
	return c
}

func (c conversationTest) exec(sql string, args ...any) {
	c.Helper()
	if _, err := c.pool.Exec(c.ctx, sql, args...); err != nil {
		c.Fatal(err)
	}
}

func (c conversationTest) start(message string) agents.Conversation {
	c.Helper()
	n := agents.NewConversation{AccountID: c.account, Agent: "triage", Inputs: json.RawMessage(`{"pr": 7}`), Limits: c.limits}
	if message != "" {
		n.Message = &agents.NewMessage{Content: message}
	}
	got, existing, err := c.s.StartConversation(c.ctx, n)
	if err != nil || existing {
		c.Fatalf("start: %v %v", existing, err)
	}
	return got
}

func (c conversationTest) send(id, content string) agents.Message {
	c.Helper()
	m, _, err := c.s.SendMessage(c.ctx, c.account, id, agents.NewMessage{Content: content}, c.limits)
	if err != nil {
		c.Fatal(err)
	}
	return m
}

func (c conversationTest) claim() agents.Claim {
	c.Helper()
	lease := uuid.NewString()
	claim, found, err := c.s.ClaimRun(c.ctx, "agentd-1", lease, time.Minute, func(string) int { return 5 })
	if err != nil || !found {
		c.Fatalf("claim %v %v", found, err)
	}
	if err := c.s.MarkRunning(c.ctx, claim.RunID, lease, "agents-1", "agent-"+claim.RunID, 1000); err != nil {
		c.Fatal(err)
	}
	return claim
}

// end ends a claimed turn, with a workspace that holds the harness's session
// when keep is set, and starts the next one as agentd does.
func (c conversationTest) end(claim agents.Claim, state, reply string, keep bool) {
	c.Helper()
	f := agents.Finish{State: state, Reply: agents.Reply{Text: reply}, LogTail: "log of " + reply, Result: json.RawMessage(`{"a":1}`)}
	if keep {
		c.exec(`INSERT INTO agent_run_ai_spend (run_id, account_id, calls) VALUES ($1, $2, 1)`, claim.RunID, c.account)
		if err := c.s.ReserveWorkspace(c.ctx, c.account, claim.RunID, claim.LeaseToken, "k/"+claim.RunID); err != nil {
			c.Fatal(err)
		}
		f.Workspace = &agents.SavedWorkspace{SHA256: strings.Repeat("ab", 32), Bytes: 42, Session: true}
	}
	if err := c.s.FinishRun(c.ctx, c.account, claim.RunID, claim.LeaseToken, f); err != nil {
		c.Fatal(err)
	}
	if err := c.s.AdvanceRunConversation(c.ctx, c.account, claim.RunID); err != nil {
		c.Fatal(err)
	}
}

func (c conversationTest) get(id string) agents.Conversation {
	c.Helper()
	got, err := c.s.Conversation(c.ctx, c.account, id)
	if err != nil {
		c.Fatal(err)
	}
	return got
}

// transcript is each message as "role:content:run state or error".
func (c conversationTest) transcript(id string) string {
	c.Helper()
	found, err := c.s.ConversationMessages(c.ctx, c.account, id, 0, 100)
	if err != nil {
		c.Fatal(err)
	}
	var out []string
	for _, m := range found {
		out = append(out, fmt.Sprintf("%s:%s:%s", m.Role, m.Content, m.RunState+m.ErrorCode))
	}
	return strings.Join(out, " ")
}

func (c conversationTest) count(sql string, args ...any) int {
	c.Helper()
	var n int
	if err := c.pool.QueryRow(c.ctx, sql, args...).Scan(&n); err != nil {
		c.Fatal(err)
	}
	return n
}

func TestConversationTurns(t *testing.T) {
	c := openConversations(t)
	conv := c.start("one")
	if conv.RunID == "" || conv.AgentVersion != 1 || conv.Messages != 1 || time.Until(conv.ExpiresAt) < 29*24*time.Hour {
		t.Fatalf("conversation %+v", conv)
	}
	// Two more messages wait; a release does not change the conversation.
	c.send(conv.ID, "two")
	if m := c.send(conv.ID, "three"); m.RunID != "" || m.ErrorCode != "" {
		t.Fatalf("the third message did not wait: %+v", m)
	}
	if _, _, err := c.s.AddVersion(c.ctx, c.account, "triage", spec(), 10); err != nil {
		t.Fatal(err)
	}
	first := c.claim()
	if first.ConversationID != conv.ID || !first.KeepWorkspace || *first.Prompt != "one" || string(first.Inputs) != `{"pr": 7}` || first.Continue != nil {
		t.Fatalf("first turn %+v", first)
	}
	c.end(first, agents.StateSucceeded, "ONE", true)

	// The harness's session holds the first turn, so only the message goes in.
	second := c.claim()
	if second.AgentVersion != 1 || *second.Prompt != "two" || second.Continue == nil || second.Continue.FromRunID != first.RunID || !second.Continue.Session || second.Continue.FromUnsuccessful {
		t.Fatalf("second turn %+v continue %+v", second, second.Continue)
	}
	c.end(second, agents.StateFailed, "", false) // its VM was lost

	// The second turn left no workspace: the third continues the first and
	// is told what it missed.
	third := c.claim()
	if third.Continue == nil || third.Continue.FromRunID != first.RunID {
		t.Fatalf("third turn continues %+v", third.Continue)
	}
	if p := *third.Prompt; strings.Contains(p, `"one"`) || !strings.Contains(p, `{"content":"two","role":"user"}`) || !strings.HasSuffix(p, "\nthree") {
		t.Fatalf("third prompt %q", p)
	}
	c.end(third, agents.StateSucceeded, "THREE", true)
	if got := c.get(conv.ID); got.RunID != "" || got.Queued != 0 || got.Messages != 6 {
		t.Fatalf("conversation %+v", got)
	}
	if got, want := c.transcript(conv.ID), "user:one:succeeded user:two:failed user:three:succeeded assistant:ONE:succeeded assistant::failed assistant:THREE:succeeded"; got != want {
		t.Fatalf("transcript\n%s\nwant\n%s", got, want)
	}
	found, _ := c.s.ConversationMessages(c.ctx, c.account, conv.ID, 5, 100)
	if len(found) != 1 || found[0].ReplyTo != 3 || found[0].RunID != third.RunID {
		t.Fatalf("last reply %+v", found)
	}
	// Only the newest workspace is kept, for as long as the conversation.
	if n := c.count(`SELECT count(*) FROM agent_run_workspaces WHERE expires_at > now() + interval '29 days'`); n != 1 {
		t.Errorf("%d workspaces kept", n)
	}

	// With no workspace left, the next turn starts from the transcript.
	c.exec(`UPDATE agent_run_workspaces SET expires_at=now()`)
	c.send(conv.ID, "four")
	fourth := c.claim()
	if fourth.Continue != nil {
		t.Fatalf("continues an expired workspace: %+v", fourth.Continue)
	}
	p := *fourth.Prompt
	last := -1
	for _, want := range []string{`"one"`, `"ONE"`, `"two"`, `"three"`, `"THREE"`, "\nfour"} {
		i := strings.Index(p, want)
		if i <= last {
			t.Fatalf("%s out of order in %q", want, p)
		}
		last = i
	}
}

// adr: 20261224213000 amendment 3 — a workspace no turn can start from costs
// the conversation its files, not every later turn.
func TestConversationLeavesUnusableWorkspace(t *testing.T) {
	for _, tc := range []struct {
		name, outcome string
		booted        bool
		turns         int // that fail before the workspace is given up; 0: never
	}{
		{"the guest cannot restore it", "workspace", true, 1},
		{"agentd has none", "workspace_unavailable", false, 1},
		{"its setup cannot be mounted", "setup", true, 1},
		{"its setup is gone", "setup_unavailable", false, 1},
		{"its VM never boots", agents.LostTransport, false, 2},
		{"its VM is lost later", agents.LostTransport, true, 0},
		{"the harness fails", "", true, 0},
	} {
		t.Run(tc.name, func(t *testing.T) {
			c := openConversations(t)
			conv := c.start("one")
			first := c.claim()
			c.end(first, agents.StateSucceeded, "ONE", true)
			for i := 1; i <= 3; i++ {
				c.send(conv.ID, fmt.Sprintf("again %d", i))
				turn := c.claim()
				if gaveUp := tc.turns > 0 && i > tc.turns; gaveUp != (turn.Continue == nil) {
					t.Fatalf("turn %d after %d failures continues %+v", i+1, i-1, turn.Continue)
				} else if gaveUp && !strings.Contains(*turn.Prompt, `"ONE"`) {
					t.Fatalf("turn %d has no transcript: %q", i+1, *turn.Prompt)
				}
				if tc.booted {
					c.exec(`UPDATE agent_runs SET boot_ms=100 WHERE id=$1::text::uuid`, turn.RunID)
				}
				if err := c.s.FinishRun(c.ctx, c.account, turn.RunID, turn.LeaseToken, agents.Finish{State: agents.StateFailed, OutcomeCode: tc.outcome}); err != nil {
					t.Fatal(err)
				}
				if err := c.s.AdvanceRunConversation(c.ctx, c.account, turn.RunID); err != nil {
					t.Fatal(err)
				}
			}
		})
	}
}

func TestConversationEveryEndHasOneReply(t *testing.T) {
	c := openConversations(t)
	conv := c.start("one")
	c.send(conv.ID, "two")

	// Stop cancels a turn that has not started, and what waits behind it.
	if got, err := c.s.StopConversation(c.ctx, c.account, conv.ID); err != nil || got.RunID != "" || got.Queued != 0 {
		t.Fatalf("stopped %+v %v", got, err)
	}
	if err := c.s.AdvanceConversations(c.ctx); err != nil {
		t.Fatal(err)
	}
	if got, want := c.transcript(conv.ID), "user:one:cancelled user:two:cancelled assistant::cancelled"; got != want {
		t.Fatalf("transcript %s", got)
	}
	// A running turn is asked to stop and ends by itself.
	c.send(conv.ID, "three")
	claim := c.claim()
	if got, err := c.s.StopConversation(c.ctx, c.account, conv.ID); err != nil || got.RunID != claim.RunID {
		t.Fatalf("stopping %+v %v", got, err)
	}
	c.end(claim, agents.StateCancelled, "partly", false)

	// A lost lease fails the turn; the sweep starts the next one.
	c.send(conv.ID, "four")
	c.claim()
	c.send(conv.ID, "five")
	c.exec(`UPDATE agent_runs SET lease_expires_at=now() - interval '1 minute' WHERE state='running'`)
	if got, err := c.s.ExpireLeases(c.ctx, 1); err != nil || got.Failed != 1 {
		t.Fatalf("expired %+v %v", got, err)
	}
	if err := c.s.AdvanceConversations(c.ctx); err != nil {
		t.Fatal(err)
	}
	if got := c.get(conv.ID); got.RunID == "" || got.Queued != 0 {
		t.Fatalf("the next turn did not start: %+v", got)
	}
	if n := c.count(`SELECT count(*) FROM agent_conversation_messages WHERE role='assistant'`); n != 3 {
		t.Errorf("%d replies to 3 ended turns", n)
	}

	// A turn answers with its reply, so one without a result.json is no warning.
	claim = c.claim()
	if err := c.s.FinishRun(c.ctx, c.account, claim.RunID, claim.LeaseToken, agents.Finish{State: agents.StateSucceeded, Reply: agents.Reply{Text: "done"}}); err != nil {
		t.Fatal(err)
	}
	if run, err := c.s.Run(c.ctx, c.account, claim.RunID); err != nil || run.NoResult {
		t.Errorf("a turn that replied reads as a run without a result: %v %v", run.NoResult, err)
	}
}

func TestConversationRefusals(t *testing.T) {
	c := openConversations(t)
	conv := c.start("")
	if conv.RunID != "" || conv.Messages != 0 || !conv.LastMessageAt.IsZero() {
		t.Fatalf("empty conversation %+v", conv)
	}
	send := func(m agents.NewMessage, l agents.ConversationLimits) (agents.Message, bool, error) {
		return c.s.SendMessage(c.ctx, c.account, conv.ID, m, l)
	}
	// A refused message is not saved.
	none := c.limits
	none.Runs.RunsPerDay = 0
	var limit *agents.LimitError
	if _, _, err := send(agents.NewMessage{Content: "x"}, none); !errors.As(err, &limit) || limit.Limit != "AgentRunsPerDay" || c.get(conv.ID).Messages != 0 {
		t.Fatalf("over the day's runs: %v", err)
	}
	first, _, err := send(agents.NewMessage{Content: "one", DedupeKey: "k"}, c.limits)
	if err != nil {
		t.Fatal(err)
	}
	if again, existing, err := send(agents.NewMessage{Content: "one", DedupeKey: "k"}, c.limits); err != nil || !existing || again.Seq != first.Seq {
		t.Fatalf("sent twice: %+v %v %v", again, existing, err)
	}
	for range api.AgentConversationQueuedMax {
		c.send(conv.ID, "more")
	}
	if _, _, err := send(agents.NewMessage{Content: "x"}, c.limits); !errors.As(err, &limit) || limit.Limit != "AgentConversationQueuedMax" {
		t.Fatalf("queued without end: %v", err)
	}

	// A waiting message whose agent is gone fails, and so do those behind it.
	claim := c.claim()
	c.exec(`UPDATE agents SET state='deleted', deleted_at=now()`)
	c.end(claim, agents.StateSucceeded, "ONE", false)
	if got := c.get(conv.ID); got.Queued != 0 || got.RunID != "" {
		t.Fatalf("still waiting for a deleted agent: %+v", got)
	}
	if n := c.count(`SELECT count(*) FROM agent_conversation_messages WHERE error_code='agent_not_found'`); n != api.AgentConversationQueuedMax {
		t.Errorf("%d messages failed", n)
	}
	c.exec(`UPDATE agents SET state='active', deleted_at=NULL`)

	c.exec(`UPDATE agent_conversations SET next_seq=$1`, api.AgentConversationMessagesMax)
	if _, _, err := send(agents.NewMessage{Content: "x"}, c.limits); !errors.Is(err, agents.ErrConversationFull) {
		t.Errorf("a full conversation took a message: %v", err)
	}
	for range c.limits.Open - 1 {
		c.start("")
	}
	if _, _, err := c.s.StartConversation(c.ctx, agents.NewConversation{AccountID: c.account, Agent: "triage", Limits: c.limits}); !errors.As(err, &limit) || limit.Limit != "AgentConversationsPerAccount" {
		t.Errorf("opened too many: %v", err)
	}
	if _, err := c.s.Conversation(c.ctx, uuid.NewString(), conv.ID); !errors.Is(err, agents.ErrConversationNotFound) {
		t.Errorf("another account read it: %v", err)
	}
	page, err := c.s.Conversations(c.ctx, c.account, agents.ConversationFilter{Agent: "triage", Limit: 2})
	if err != nil || len(page) != 2 {
		t.Fatalf("page %+v %v", page, err)
	}
	rest, err := c.s.Conversations(c.ctx, c.account, agents.ConversationFilter{Before: &page[1], Limit: 10})
	if err != nil || len(rest) != c.limits.Open-2 || rest[len(rest)-1].ID != conv.ID {
		t.Fatalf("rest %d %v", len(rest), err)
	}
}

// Once a turn has read untrusted content, every later one starts tainted,
// also when it gets the transcript alone.
func TestConversationTaintIsSticky(t *testing.T) {
	c := openConversations(t)
	conv := c.start("one")
	first := c.claim()
	c.exec(`INSERT INTO agent_run_capability_summaries (run_id, account_id, tainted_at, taint_source) VALUES ($1, $2, now(), 'web_fetch')`, first.RunID, c.account)
	c.end(first, agents.StateSucceeded, "ONE", false)
	for _, content := range []string{"two", "three"} {
		c.send(conv.ID, content)
		claim := c.claim()
		if tainted, err := c.s.RunTainted(c.ctx, c.account, claim.RunID); err != nil || !tainted {
			t.Fatalf("turn %s lost its taint: %v", content, err)
		}
		c.end(claim, agents.StateSucceeded, content, false)
	}
}

// A turn that succeeded asks what its result names, else what it asked while
// it ran; one that failed asks nothing. The next turn knows the question.
func TestConversationQuestions(t *testing.T) {
	c := openConversations(t)
	conv := c.start("one")
	turn := func(state string, named *api.AgentConversationQuestion) *api.AgentConversationQuestion {
		t.Helper()
		claim := c.claim()
		c.exec(`INSERT INTO agent_conversation_drafts (run_id, call_id, content, question) VALUES ($1, gen_random_uuid(), '', '{"text":"Asked?"}')`, claim.RunID)
		if err := c.s.FinishRun(c.ctx, c.account, claim.RunID, claim.LeaseToken, agents.Finish{State: state, Reply: agents.Reply{Question: named}}); err != nil {
			t.Fatal(err)
		}
		found, err := c.s.ConversationMessages(c.ctx, c.account, conv.ID, 0, 100)
		if err != nil {
			t.Fatal(err)
		}
		return found[len(found)-1].Question
	}
	if q := turn(agents.StateFailed, nil); q != nil {
		t.Errorf("a failed turn asks %+v", q)
	}
	c.send(conv.ID, "two")
	if q := turn(agents.StateSucceeded, nil); q == nil || q.Text != "Asked?" {
		t.Errorf("asked while it ran: %+v", q)
	}
	c.send(conv.ID, "three")
	if q := turn(agents.StateSucceeded, &api.AgentConversationQuestion{Text: "Named?", Choices: []string{"Yes", "No"}}); q == nil || q.Text != "Named?" || len(q.Choices) != 2 {
		t.Errorf("named by its result: %+v", q)
	}
	c.send(conv.ID, "four")
	if p := *c.claim().Prompt; !strings.Contains(p, "Asked?") || !strings.Contains(p, `Named?\n- Yes\n- No`) {
		t.Errorf("prompt %q", p)
	}
}

// A turn that holds a call for its owner says so until it is decided.
func TestConversationWaitsForApproval(t *testing.T) {
	c := openConversations(t)
	conv := c.start("one")
	claim := c.claim()
	waits := func() string {
		t.Helper()
		live, err := c.s.FollowConversation(c.ctx, c.account, conv.ID)
		if err != nil {
			t.Fatal(err)
		}
		if got := c.get(conv.ID); got.WaitsApproval != (live.PendingApprovals != "") {
			t.Errorf("conversation waits %v, stream %q", got.WaitsApproval, live.PendingApprovals)
		}
		return live.PendingApprovals
	}
	if got := waits(); got != "" {
		t.Errorf("waits for %q", got)
	}
	id := uuid.NewString()
	c.exec(`INSERT INTO agent_run_approvals (id, run_id, account_id, tool, arguments_sha256, arguments_summary, expires_at)
		VALUES ($1, $2, $3, 'web_fetch', repeat('ab', 32), '{}', now() + interval '5 minutes')`, id, claim.RunID, c.account)
	if got := waits(); got != id {
		t.Errorf("waits for %q, not %s", got, id)
	}
	if _, err := c.s.DecideRunApproval(c.ctx, c.account, claim.RunID, id, api.AgentRunApprovalDecisionApprove, "", "account"); err != nil {
		t.Fatal(err)
	}
	if got := waits(); got != "" {
		t.Errorf("a decided call waits: %q", got)
	}
}

func TestConversationHistoryIsBounded(t *testing.T) {
	c := openConversations(t)
	conv := c.start("dropped")
	c.end(c.claim(), agents.StateSucceeded, strings.Repeat("a", api.AgentConversationHistoryMaxBytes), false)
	c.send(conv.ID, "newer")
	c.end(c.claim(), agents.StateSucceeded, "NEWER", false)
	c.send(conv.ID, strings.Repeat("m", api.AgentConversationMessageMaxBytes))
	p := *c.claim().Prompt
	if len(p) > api.AgentRunPromptMaxBytes || !strings.Contains(p, `"NEWER"`) || !strings.Contains(p, `"newer"`) || strings.Contains(p, "dropped") {
		t.Fatalf("prompt of %d bytes: %.200q", len(p), p)
	}
}

func TestDeletedConversationLeavesNothingSaid(t *testing.T) {
	c := openConversations(t)
	c.exec(`INSERT INTO app_webhooks (id, account_id, scope, event_filter) VALUES (gen_random_uuid(), $1, 'account', $2)`, c.account, api.AllowedAccountAgentWebhookEvents)
	conv, other := c.start("SECRETWORD"), c.start("")
	c.end(c.claim(), agents.StateSucceeded, "SECRETWORD", false)
	c.exec(`UPDATE app_webhook_deliveries SET payload=payload || '{"result":"SECRETWORD","outcome":{"code":"x","message":"SECRETWORD"}}' WHERE event='agent_run.finished'`)
	// Every delivery so far died, which copies its payload.
	c.exec(`INSERT INTO dead_letter_events SELECT 'webhook_delivery', id, payload FROM app_webhook_deliveries`)
	c.exec(`UPDATE app_webhook_deliveries SET status='dead'`)
	c.send(conv.ID, "SECRETWORD")
	claim := c.claim()
	if err := c.s.DeleteConversation(c.ctx, c.account, conv.ID); err != nil {
		t.Fatal(err)
	}
	if _, err := c.s.Conversation(c.ctx, c.account, conv.ID); !errors.Is(err, agents.ErrConversationNotFound) {
		t.Fatalf("still readable: %v", err)
	}
	if ended, err := c.s.EndedConversations(c.ctx); err != nil || len(ended) != 0 {
		t.Fatalf("removing one whose run goes on: %+v %v", ended, err)
	}
	c.end(claim, agents.StateCancelled, "SECRETWORD", true)
	c.exec(`UPDATE agent_run_outputs SET files='[{"name":"a","size":1,"sha256":"x","key":"agents/outputs/a"}]' WHERE run_id=$1`, claim.RunID)
	// Nothing said is left to send once the delete returned.
	const said = `SELECT (SELECT count(*) FROM app_webhook_deliveries WHERE payload::text LIKE '%SECRETWORD%' OR event LIKE 'agent_conversation.%')
		+ (SELECT count(*) FROM dead_letter_events WHERE event_payload::text LIKE '%SECRETWORD%' OR event_payload ? 'conversation_id')`
	if n := c.count(said); n != 0 {
		t.Errorf("%d events still hold what was said", n)
	}
	ended, err := c.s.EndedConversations(c.ctx)
	if err != nil || len(ended) != 1 || ended[0].ID != conv.ID {
		t.Fatalf("ended %+v %v", ended, err)
	}
	if keys, err := c.s.ConversationFiles(c.ctx, conv.ID); err != nil || len(keys) != 1 || keys[0] != "agents/outputs/a" {
		t.Fatalf("files %v %v", keys, err)
	}
	learned := func(runID, text string) {
		c.exec(`INSERT INTO agent_run_memories (account_id, agent_id, body, state, source_run_id, expires_at)
			SELECT account_id, agent_id, $2, 'active', id, now() + interval '1 day' FROM agent_runs WHERE id=$1`, runID, text)
	}
	learned(claim.RunID, "SECRETWORD")
	c.exec(`INSERT INTO agent_run_memory_jobs (run_id, account_id) VALUES ($1, $2)`, claim.RunID, c.account)
	c.exec(`INSERT INTO agent_run_gradings (run_id, account_id, agent_id, rubric_version) SELECT id, account_id, agent_id, agent_version FROM agent_runs WHERE id=$1`, claim.RunID)
	c.exec(`INSERT INTO agent_run_scores (run_id, account_id, name, source, value, comment) VALUES ($1, $2, 'accuracy', 'auto', 1, 'Said SECRETWORD')`, claim.RunID, c.account)
	if err := c.s.RemoveConversation(c.ctx, ended[0]); err != nil {
		t.Fatal(err)
	}
	if err := c.s.PruneConversationLeftovers(c.ctx); err != nil {
		t.Fatal(err)
	}
	for table, sql := range map[string]string{
		"runs":       `SELECT count(*) FROM agent_runs r WHERE r::text LIKE '%SECRETWORD%' OR r.inputs <> '{}'`,
		"outputs":    `SELECT count(*) FROM agent_run_outputs`,
		"timelines":  `SELECT count(*) FROM agent_run_timelines`,
		"memories":   `SELECT count(*) FROM agent_run_memories`,
		"jobs":       `SELECT count(*) FROM agent_run_memory_jobs`,
		"gradings":   `SELECT count(*) FROM agent_run_gradings`,
		"reasons":    `SELECT count(*) FROM agent_run_scores WHERE comment <> ''`,
		"webhooks":   said,
		"messages":   `SELECT count(*) FROM agent_conversation_messages`,
		"workspaces": `SELECT count(*) FROM agent_run_workspaces WHERE expires_at > now()`,
	} {
		if n := c.count(sql); n != 0 {
			t.Errorf("%d rows left in %s", n, table)
		}
	}
	if n := c.count(`SELECT count(*) FROM agent_runs`) + c.count(`SELECT count(*) FROM agent_run_ai_spend`) + c.count(`SELECT count(*) FROM app_webhook_deliveries`); n != 5 {
		t.Errorf("a run, its spend or its agent_run.finished is gone")
	}
	c.get(other.ID)
	c.exec(`UPDATE agent_conversations SET expires_at=now() - interval '1 second'`)
	if ended, err := c.s.EndedConversations(c.ctx); err != nil || len(ended) != 1 || ended[0].ID != other.ID {
		t.Errorf("expired %+v %v", ended, err)
	}
}

// adr: 20261224211500 — a turn takes no checkpoints, or a removed
// conversation would leave its files behind.
func TestConversationTurnsTakeNoCheckpoints(t *testing.T) {
	c := openConversations(t)
	c.exec(`UPDATE agent_versions SET keep_workspace=true, checkpoints=true`)
	c.start("hello")
	if claim := c.claim(); !claim.KeepWorkspace || claim.Checkpoints || claim.ConversationID == "" {
		t.Fatalf("claim keeps %v, checkpoints %v, conversation %q", claim.KeepWorkspace, claim.Checkpoints, claim.ConversationID)
	}
}

func TestConversationTokens(t *testing.T) {
	c := openConversations(t)
	conv, other := c.start(""), c.start("")
	hash := func(b byte) []byte { return []byte(strings.Repeat(string(b), 32)) }
	create := func(id string, h byte, messages int) error {
		_, err := c.s.CreateConversationToken(c.ctx, c.account, id, agents.NewConversationToken{Hash: hash(h),
			Origins: []string{"https://app.example.com"}, Messages: messages, TTL: time.Hour})
		return err
	}
	if err := create(conv.ID, 'a', 2); err != nil {
		t.Fatal(err)
	}
	token, err := c.s.ConversationTokenByHash(c.ctx, hash('a'))
	if err != nil || token.AccountID != c.account || token.ConversationID != conv.ID || token.MessagesLeft != 2 || len(token.Origins) != 1 {
		t.Fatalf("token %+v %v", token, err)
	}
	send := func(id, content, key string) error {
		_, _, err := c.s.SendMessage(c.ctx, c.account, id, agents.NewMessage{Content: content, DedupeKey: key, TokenID: token.ID}, c.limits)
		return err
	}
	// A token is for its own conversation, a resend is free, and what a
	// visitor wrote taints the run.
	if err := send(other.ID, "x", ""); !errors.Is(err, agents.ErrTokenSpent) || c.get(other.ID).Messages != 0 {
		t.Fatalf("sent to another conversation: %v", err)
	}
	for range 2 {
		if err := send(conv.ID, "one", "k"); err != nil {
			t.Fatal(err)
		}
	}
	if tainted, err := c.s.RunTainted(c.ctx, c.account, c.get(conv.ID).RunID); err != nil || !tainted {
		t.Errorf("a visitor's message is trusted: %v", err)
	}
	if err := send(conv.ID, "two", ""); err != nil {
		t.Fatal(err)
	}
	if err := send(conv.ID, "three", ""); !errors.Is(err, agents.ErrTokenSpent) || c.get(conv.ID).Messages != 2 {
		t.Fatalf("a spent token sent: %v", err)
	}
	// The pace is the conversation's, whichever token sends.
	c.exec(`UPDATE agent_conversation_tokens SET messages_left=100`)
	c.exec(`INSERT INTO agent_conversation_messages (conversation_id, seq, role, content, untrusted, error_code)
		SELECT $1, 1000+n, 'user', 'x', true, 'cancelled' FROM generate_series(1, $2::int) n`, conv.ID, api.AgentConversationBrowserPerMinute)
	var limit *agents.LimitError
	if err := send(conv.ID, "four", ""); !errors.As(err, &limit) || limit.Limit != "AgentConversationBrowserPerMinute" {
		t.Errorf("too fast: %v", err)
	}
	if err := c.s.RevokeConversationTokens(c.ctx, c.account, conv.ID); err != nil {
		t.Fatal(err)
	}
	if _, err := c.s.ConversationTokenByHash(c.ctx, hash('a')); !errors.Is(err, agents.ErrTokenInvalid) {
		t.Errorf("a revoked token works: %v", err)
	}
	if err := create(uuid.NewString(), 'b', 1); !errors.Is(err, agents.ErrConversationNotFound) {
		t.Errorf("a token for no conversation: %v", err)
	}
	for i := range api.AgentConversationTokensMax {
		if err := create(other.ID, byte('c'+i), 1); err != nil {
			t.Fatal(err)
		}
	}
	if err := create(other.ID, 'b', 1); !errors.As(err, &limit) || limit.Limit != "AgentConversationTokensMax" {
		t.Errorf("too many tokens: %v", err)
	}
	c.exec(`UPDATE agent_conversation_tokens SET expires_at=now() - interval '1 second' WHERE token_hash=$1`, hash('c'))
	if _, err := c.s.ConversationTokenByHash(c.ctx, hash('c')); !errors.Is(err, agents.ErrTokenInvalid) {
		t.Errorf("an expired token works: %v", err)
	}
	if err := c.s.DeleteConversation(c.ctx, c.account, other.ID); err != nil {
		t.Fatal(err)
	}
	if _, err := c.s.ConversationTokenByHash(c.ctx, hash('d')); !errors.Is(err, agents.ErrTokenInvalid) {
		t.Errorf("the token of a deleted conversation works: %v", err)
	}
}

// adr: 20261222164500 — a tenant's turn is charged under the agent's offer,
// and one that can no longer be billed does not start.
func TestConversationTurnsAreCharged(t *testing.T) {
	c := openConversations(t)
	tenant := uuid.NewString()
	c.exec(`INSERT INTO platform_tenants (id, account_id, status) VALUES ($1, $2, 'active')`, tenant, c.account)
	pinned := offer(500)
	pinned.Version = 1
	if _, _, err := c.s.PutOffer(c.ctx, c.account, "triage", pinned, 5); err != nil {
		t.Fatal(err)
	}
	if _, _, err := c.s.AddVersion(c.ctx, c.account, "triage", spec(), 10); err != nil {
		t.Fatal(err)
	}
	conv, _, err := c.s.StartConversation(c.ctx, agents.NewConversation{AccountID: c.account, Agent: "triage", TenantID: tenant,
		Message: &agents.NewMessage{Content: "one"}, Limits: c.limits})
	if err != nil || conv.AgentVersion != 1 {
		t.Fatalf("a tenant's conversation runs version %d, want the offered one: %v", conv.AgentVersion, err)
	}
	c.start("the seller's own")
	if n := c.count(`SELECT count(*) FROM agent_run_charge_queue q JOIN agent_runs r ON r.id=q.run_id WHERE r.offer_revision=1`); n != 1 {
		t.Fatalf("%d turns queued for a charge, want the tenant's", n)
	}
	c.send(conv.ID, "two")
	c.exec(`UPDATE platform_tenants SET status='suspended' WHERE id=$1`, tenant)
	if n, err := c.s.CancelSuspendedTenantRuns(c.ctx); err != nil || n != 1 {
		t.Fatalf("cancelled %d: %v", n, err)
	}
	if err := c.s.AdvanceConversations(c.ctx); err != nil {
		t.Fatal(err)
	}
	if got, want := c.transcript(conv.ID), "user:one:cancelled user:two:tenant_inactive assistant::cancelled"; got != want {
		t.Fatalf("transcript %s", got)
	}
}

// adr: 20261224213000 — an account at its spend cap gets no turn
// (ADR-20261214155209 amendment 4): a new message is refused, and a waiting
// one fails with the reason instead of being tried forever.
func TestConversationTurnsStopAtTheSpendCap(t *testing.T) {
	c := openConversations(t)
	conv, _, err := c.s.StartConversation(c.ctx, agents.NewConversation{AccountID: c.account, Agent: "triage",
		Message: &agents.NewMessage{Content: "one"}, Limits: c.limits})
	if err != nil {
		t.Fatal(err)
	}
	c.send(conv.ID, "two")
	c.exec(`UPDATE accounts SET overage_cap_cents=500 WHERE id=$1`, c.account)
	c.exec(`INSERT INTO account_spend_cap_holds (account_id, month, cap_cents, observed_cents)
		VALUES ($1, date_trunc('month', timezone('UTC', now()))::date, 500, 512)`, c.account)
	c.end(c.claim(), agents.StateSucceeded, "done", false)
	if err := c.s.AdvanceConversations(c.ctx); err != nil {
		t.Fatal(err)
	}
	if got := c.transcript(conv.ID); !strings.Contains(got, "user:two:spend_cap_reached") {
		t.Fatalf("transcript %s, want the waiting message failed for the spend cap", got)
	}
	_, _, err = c.s.StartConversation(c.ctx, agents.NewConversation{AccountID: c.account, Agent: "triage",
		Message: &agents.NewMessage{Content: "three"}, Limits: c.limits})
	var refused *agents.SpendCapError
	if !errors.As(err, &refused) || refused.CapCents != 500 || refused.ObservedCents != 512 {
		t.Fatalf("a new conversation's message at the cap: %v, want the spend cap refusal", err)
	}
}

// Amendment 1: a message queues its run aloud, and each message and reply
// names its conversation once.
func TestConversationChangesAreAnnounced(t *testing.T) {
	c := openConversations(t)
	ctx, cancel := context.WithCancel(c.ctx)
	defer cancel()
	conv := c.start("")
	changed, err := c.s.ConversationNudges(ctx, slog.Default())
	if err != nil {
		t.Fatal(err)
	}
	queued, err := c.s.QueuedRunNudges(ctx, slog.Default())
	if err != nil {
		t.Fatal(err)
	}
	expect := func(what string) {
		t.Helper()
		select {
		case id := <-changed:
			if id != conv.ID {
				t.Fatalf("%s announced %s, want %s", what, id, conv.ID)
			}
		case <-time.After(5 * time.Second):
			t.Fatalf("%s was not announced", what)
		}
	}
	c.send(conv.ID, "one")
	expect("the message")
	select {
	case <-queued:
	case <-time.After(5 * time.Second):
		t.Fatal("the queued run was not announced")
	}
	c.end(c.claim(), agents.StateSucceeded, "ONE", false)
	expect("the reply")
	select {
	case id := <-changed:
		t.Fatalf("one reply was announced again for %s", id)
	case <-time.After(200 * time.Millisecond):
	}
}

// adr: 20261224162000 — a turn is one run, whatever its agent's version says.
func TestConversationTurnsDoNotFanOut(t *testing.T) {
	c := openConversations(t)
	c.s.WithRunFanout(anyRunFanout)
	fanned := spec()
	fanned.Fanout = &api.AgentFanout{Count: 2, Pick: "cheapest"}
	if _, _, err := c.s.AddVersion(c.ctx, c.account, "triage", fanned, 10); err != nil {
		t.Fatal(err)
	}
	conversation := c.start("hello")
	claim := c.claim()
	if claim.RunID != conversation.RunID || claim.ConversationID != conversation.ID {
		t.Fatalf("claimed %+v for %+v", claim, conversation)
	}
}
