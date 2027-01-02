package agents_test

// adr: 20261224213000 — amendment 8: a message that replaces the last one, a
// reply that does not wait for its turn's files, and another agent version.

import (
	"errors"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"

	"github.com/onebox-faas/faas/pkg/state/agents"
)

func (c conversationTest) replace(id string, m agents.NewMessage) (agents.Message, error) {
	c.Helper()
	got, _, err := c.s.SendMessage(c.ctx, c.account, id, m, c.limits)
	return got, err
}

func (c conversationTest) seqs(id string) []int64 {
	c.Helper()
	found, err := c.s.ConversationMessages(c.ctx, c.account, id, 0, 100)
	if err != nil {
		c.Fatal(err)
	}
	var out []int64
	for _, m := range found {
		out = append(out, m.Seq)
	}
	return out
}

func TestReplaceLastMessage(t *testing.T) {
	c := openConversations(t)
	conv := c.start("one")
	first := c.claim()
	c.end(first, agents.StateSucceeded, "ONE", true)
	c.send(conv.ID, "two") // seq 3
	second := c.claim()
	if _, err := c.replace(conv.ID, agents.NewMessage{Replaces: 3}); !errors.Is(err, agents.ErrConversationBusy) {
		t.Fatalf("replaced a message whose turn runs: %v", err)
	}
	c.end(second, agents.StateSucceeded, "WRONG", true) // seq 4
	for _, seq := range []int64{1, 2, 4, 99} {
		if _, err := c.replace(conv.ID, agents.NewMessage{Content: "x", Replaces: seq}); !errors.Is(err, agents.ErrMessageNotLast) {
			t.Fatalf("replaced message %d: %v", seq, err)
		}
	}

	// The same text again starts from the first turn, as the second did.
	again, err := c.replace(conv.ID, agents.NewMessage{Replaces: 3, DedupeKey: "again"})
	if err != nil || again.Seq != 5 || again.Content != "two" || again.Replaces != 3 || again.RunID == "" {
		t.Fatalf("again %+v %v", again, err)
	}
	third := c.claim()
	if third.Continue == nil || third.Continue.FromRunID != first.RunID || !third.Continue.Session || *third.Prompt != "two" {
		t.Fatalf("the new turn %+v continues %+v", *third.Prompt, third.Continue)
	}
	c.end(third, agents.StateSucceeded, "STILL WRONG", true) // seq 6

	// Another text, twice replaced: it stands for the first one as well.
	edited, err := c.replace(conv.ID, agents.NewMessage{Content: "two, but better", Replaces: 5})
	if err != nil || edited.Replaces != 3 {
		t.Fatalf("edited %+v %v", edited, err)
	}
	fourth := c.claim()
	if fourth.Continue == nil || fourth.Continue.FromRunID != first.RunID || *fourth.Prompt != "two, but better" {
		t.Fatalf("the edited turn %q continues %+v", *fourth.Prompt, fourth.Continue)
	}
	c.end(fourth, agents.StateSucceeded, "TWO", true)
	if got, want := c.transcript(conv.ID), "user:one:succeeded assistant:ONE:succeeded user:two, but better:succeeded assistant:TWO:succeeded"; got != want {
		t.Fatalf("transcript\n%s\nwant\n%s", got, want)
	}
	// A key used by a message that was replaced still returns it.
	if m, existing, err := c.s.SendMessage(c.ctx, c.account, conv.ID, agents.NewMessage{Replaces: 3, DedupeKey: "again"}, c.limits); err != nil || !existing || m.Seq != 5 {
		t.Errorf("the same key: %+v %v %v", m, existing, err)
	}

	// Nor does a turn without files hear of what was replaced.
	c.exec(`UPDATE agent_run_workspaces SET expires_at=now()`)
	c.send(conv.ID, "three")
	fifth := c.claim()
	if p := *fifth.Prompt; strings.Contains(p, "WRONG") || !strings.Contains(p, `"TWO"`) || !strings.Contains(p, `"ONE"`) {
		t.Errorf("history %q", p)
	}
}

// A reply to an earlier message may come after the replaced one, and stays.
func TestReplaceKeepsEarlierReplies(t *testing.T) {
	c := openConversations(t)
	conv := c.start("one")
	c.send(conv.ID, "two")
	c.end(c.claim(), agents.StateSucceeded, "ONE", false)
	c.end(c.claim(), agents.StateSucceeded, "TWO", false)
	if m, err := c.replace(conv.ID, agents.NewMessage{Content: "2", Replaces: 2}); err != nil || m.Replaces != 2 {
		t.Fatalf("%+v %v", m, err)
	}
	if got := c.seqs(conv.ID); !slices.Equal(got, []int64{1, 3, 5}) {
		t.Errorf("messages %v", got)
	}
	c.end(c.claim(), agents.StateSucceeded, "2!", false)

	// The first message can be replaced while it is the only one.
	only := c.start("hello")
	c.end(c.claim(), agents.StateFailed, "", false)
	if _, err := c.replace(only.ID, agents.NewMessage{Replaces: 1}); err != nil {
		t.Fatal(err)
	}
	if turn := c.claim(); turn.Continue != nil || *turn.Prompt != "hello" {
		t.Errorf("turn %q continues %+v", *turn.Prompt, turn.Continue)
	}
}

func TestReplaceForgetsTheTurn(t *testing.T) {
	c := openConversations(t)
	conv := c.start("one")
	c.end(c.claim(), agents.StateSucceeded, "ONE", false)
	c.send(conv.ID, "two")
	bad := c.claim()
	c.exec(`INSERT INTO agent_run_capability_summaries (run_id, account_id, tainted_at, taint_source) VALUES ($1, $2, now(), 'web_fetch')`, bad.RunID, c.account)
	c.exec(`INSERT INTO agent_run_memories (account_id, agent_id, body, state, source_run_id, expires_at)
		VALUES ($1, $2, 'a wrong fact', 'active', $3, now() + interval '9 days')`, c.account, bad.AgentID, bad.RunID)
	c.end(bad, agents.StateSucceeded, "WRONG", true)
	if _, err := c.replace(conv.ID, agents.NewMessage{Replaces: 3}); err != nil {
		t.Fatal(err)
	}
	turn := c.claim()
	if tainted, err := c.s.RunTainted(c.ctx, c.account, turn.RunID); err != nil || tainted {
		t.Errorf("the new turn is tainted by what it does not know: %v %v", tainted, err)
	}
	if n := c.count(`SELECT count(*) FROM agent_run_memories`); n != 0 {
		t.Errorf("%d facts of the replaced turn are left", n)
	}
	if n := c.count(`SELECT count(*) FROM agent_run_workspaces WHERE expires_at > now()`); n != 0 {
		t.Errorf("%d workspaces of the replaced turn are left", n)
	}
	// Its run stays, for the bill.
	if n := c.count(`SELECT count(*) FROM agent_runs WHERE id=$1::text::uuid AND state='succeeded'`, bad.RunID); n != 1 {
		t.Error("the replaced run is gone")
	}
}

// A fact that the replaced turn put in the place of an older one brings the
// older one back; what a person decided stays.
func TestReplaceRestoresFacts(t *testing.T) {
	c := openConversations(t)
	conv := c.start("one")
	first := c.claim()
	c.end(first, agents.StateSucceeded, "ONE", false)
	c.send(conv.ID, "two")
	bad := c.claim()
	other := uuid.NewString() // a run outside the conversation
	fact := func(body, source string, decided *string, superseded, supersededBy, by, expires string) {
		c.exec(`INSERT INTO agent_run_memories (account_id, agent_id, body, state, source_run_id, decided_by, expires_at, superseded)
			VALUES ($1, $2, $3, 'active', $4, $5, now() + interval '9 days', CASE WHEN $6::text <> '' THEN jsonb_build_object('id', gen_random_uuid(), 'body', $6::text,
			 'source_run_id', $7::text, 'decided_by', 'account', 'created_at', now(), 'confirmed_at', now(), 'expires_at', now() + $9::text::interval, 'by_run', $8::text) END)`,
			c.account, bad.AgentID, body, source, decided, superseded, supersededBy, by, expires)
	}
	person := "account"
	fact("new", bad.RunID, nil, "old", other, bad.RunID, "3 days")
	fact("known before, took over", other, nil, "old 2", other, bad.RunID, "3 days")
	fact("edited by a person", bad.RunID, &person, "", "", "", "")
	fact("new 3", bad.RunID, nil, "of the same turn", bad.RunID, bad.RunID, "3 days")
	fact("new 4", bad.RunID, nil, "expired", other, bad.RunID, "-1 day")
	fact("of another turn", first.RunID, nil, "kept aside", other, other, "3 days")
	c.end(bad, agents.StateSucceeded, "WRONG", false)
	if _, err := c.replace(conv.ID, agents.NewMessage{Replaces: 3}); err != nil {
		t.Fatal(err)
	}
	list, err := c.s.RunMemories(c.ctx, c.account, "triage", agents.RunMemoryFilter{Limit: 100})
	if err != nil {
		t.Fatal(err)
	}
	var texts []string
	for _, m := range list {
		texts = append(texts, m.Text)
		if m.Text == "old" && (m.DecidedBy != "account" || m.SourceRunID != other || time.Until(m.ExpiresAt) > 73*time.Hour) {
			t.Errorf("restored %+v", m)
		}
	}
	slices.Sort(texts)
	if want := []string{"edited by a person", "known before, took over", "of another turn", "old", "old 2"}; !slices.Equal(texts, want) {
		t.Errorf("facts %q, want %q", texts, want)
	}
	if n := c.count(`SELECT count(*) FROM agent_run_memories WHERE superseded IS NOT NULL`); n != 1 {
		t.Errorf("%d facts still keep an older one, want the other run's", n)
	}

	// Once a later turn starts, nothing can come back, so nothing is kept.
	turn := c.claim()
	fact("later", turn.RunID, nil, "older", other, turn.RunID, "3 days")
	c.end(turn, agents.StateSucceeded, "RIGHT", false)
	c.send(conv.ID, "three")
	if n := c.count(`SELECT count(*) FROM agent_run_memories WHERE superseded->>'body'='older'`); n != 0 {
		t.Error("a fact is kept for a turn that cannot be replaced")
	}

	// What the deleted conversation taught is not kept behind another fact.
	fact("elsewhere", other, nil, "said here", first.RunID, other, "3 days")
	c.end(c.claim(), agents.StateSucceeded, "THREE", false)
	if err := c.s.DeleteConversation(c.ctx, c.account, conv.ID); err != nil {
		t.Fatal(err)
	}
	ended, err := c.s.EndedConversations(c.ctx)
	if err != nil || len(ended) != 1 {
		t.Fatalf("ended %+v %v", ended, err)
	}
	if err := c.s.RemoveConversation(c.ctx, ended[0]); err != nil {
		t.Fatal(err)
	}
	if n := c.count(`SELECT count(*) FROM agent_run_memories WHERE superseded->>'body'='said here'`); n != 0 {
		t.Error("a deleted conversation's fact is kept")
	}
}

func TestReplaceFilesAndTrust(t *testing.T) {
	c := openConversations(t)
	conv := c.start("")
	if err := c.sendFiles(conv.ID, "look", c.upload(conv.ID, "a.txt", 10)); err != nil {
		t.Fatal(err)
	}
	c.end(c.claim(), agents.StateSucceeded, "A", false)
	if _, err := c.replace(conv.ID, agents.NewMessage{Content: "look again", Replaces: 1}); err != nil {
		t.Fatal(err)
	}
	turn := c.claim()
	if got := turnFileNames(turn); got != "3/a.txt:true" {
		t.Errorf("files %q", got)
	}
	if tainted, err := c.s.RunTainted(c.ctx, c.account, turn.RunID); err != nil || !tainted {
		t.Errorf("a turn with files is not tainted: %v", err)
	}
	c.end(turn, agents.StateSucceeded, "B", false)
	if _, err := c.replace(conv.ID, agents.NewMessage{Content: "without", Replaces: 3, Files: []string{}}); err != nil {
		t.Fatal(err)
	}
	if turn = c.claim(); len(turn.ConversationFiles) != 0 {
		t.Errorf("files left %q", turnFileNames(turn))
	}
	c.end(turn, agents.StateSucceeded, "C", false)

	// What a page wrote stays untrusted when the owner sends it again.
	c.exec(`UPDATE agent_conversation_messages SET untrusted=true WHERE conversation_id=$1::text::uuid AND seq=5`, conv.ID)
	if _, err := c.replace(conv.ID, agents.NewMessage{Replaces: 5}); err != nil {
		t.Fatal(err)
	}
	if tainted, err := c.s.RunTainted(c.ctx, c.account, c.claim().RunID); err != nil || !tainted {
		t.Errorf("a page's message became trusted: %v", err)
	}
}

// The turn before the last keeps its files too, and a plan's count is of
// conversations.
func TestConversationKeepsTwoWorkspaces(t *testing.T) {
	c := openConversations(t)
	c.exec(`UPDATE accounts SET plan='hobby' WHERE id=$1`, c.account) // 20 conversations
	c.limits.Open = 100
	var last agents.Conversation
	for range 21 {
		last = c.start("one")
		c.end(c.claim(), agents.StateSucceeded, "ONE", true)
		c.send(last.ID, "two")
		c.end(c.claim(), agents.StateSucceeded, "TWO", true)
	}
	if n := c.count(`SELECT count(*) FROM agent_run_workspaces WHERE expires_at > now()`); n != 40 {
		t.Errorf("%d workspaces kept, want two for each of 20 conversations", n)
	}
	c.send(last.ID, "three")
	c.end(c.claim(), agents.StateSucceeded, "THREE", true)
	if n := c.count(`SELECT count(*) FROM agent_run_workspaces WHERE conversation_id=$1::text::uuid AND expires_at > now()`, last.ID); n != 2 {
		t.Errorf("%d workspaces kept of three turns", n)
	}
}

// A turn ends with its reply before its files are stored, and only the next
// turn waits for them.
func TestReplyDoesNotWaitForFiles(t *testing.T) {
	for _, tc := range []struct {
		name      string
		saved     *agents.SavedWorkspace // nil: the replica died
		continues bool
	}{
		{"stored", &agents.SavedWorkspace{SHA256: strings.Repeat("ab", 32), Bytes: 42, Session: true}, true},
		{"not stored", &agents.SavedWorkspace{Reason: "failed"}, false},
		{"never settled", nil, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			c := openConversations(t)
			conv := c.start("one")
			first := c.claim()
			c.exec(`INSERT INTO agent_run_ai_spend (run_id, account_id, calls) VALUES ($1, $2, 1)`, first.RunID, c.account)
			if err := c.s.ReserveWorkspace(c.ctx, c.account, first.RunID, first.LeaseToken, "k/1"); err != nil {
				t.Fatal(err)
			}
			// The wait is counted from the turn's end, however long ago the
			// files were named.
			c.exec(`UPDATE agent_run_workspaces SET created_at=now() - interval '1 hour'`)
			if err := c.s.FinishRun(c.ctx, c.account, first.RunID, first.LeaseToken, agents.Finish{State: agents.StateSucceeded, Reply: agents.Reply{Text: "ONE"},
				Workspace: &agents.SavedWorkspace{SHA256: strings.Repeat("ab", 32), Bytes: 42, Session: true, Storing: true}}); err != nil {
				t.Fatal(err)
			}
			if got := c.transcript(conv.ID); !strings.HasSuffix(got, "assistant:ONE:succeeded") {
				t.Fatalf("no reply yet: %s", got)
			}
			if run, err := c.s.Run(c.ctx, c.account, first.RunID); err != nil || run.Workspace != nil {
				t.Errorf("the run shows %+v while its files are stored: %v", run.Workspace, err)
			}
			if m := c.send(conv.ID, "two"); m.RunID != "" || m.ErrorCode != "" {
				t.Fatalf("the next turn did not wait: %+v", m)
			}
			if err := c.s.AdvanceConversations(c.ctx); err != nil {
				t.Fatal(err)
			}
			if got := c.get(conv.ID); got.RunID != "" || got.Queued != 1 {
				t.Fatalf("the sweep started it: %+v", got)
			}
			if tc.saved == nil {
				c.exec(`UPDATE agent_runs SET finished_at=now() - interval '2 minutes' WHERE id=$1`, first.RunID)
			} else if err := c.s.SettleWorkspace(c.ctx, c.account, first.RunID, true, *tc.saved); err != nil {
				t.Fatal(err)
			}
			if err := c.s.AdvanceConversations(c.ctx); err != nil {
				t.Fatal(err)
			}
			turn := c.claim()
			if tc.continues != (turn.Continue != nil) || tc.continues == strings.Contains(*turn.Prompt, `"ONE"`) {
				t.Errorf("turn %q continues %+v", *turn.Prompt, turn.Continue)
			}
		})
	}
}

func TestMoveConversationToVersion(t *testing.T) {
	c := openConversations(t)
	conv := c.start("one")
	first := c.claim()
	if _, _, err := c.s.AddVersion(c.ctx, c.account, "triage", spec(), 10); err != nil {
		t.Fatal(err)
	}
	move := func(version int) (agents.Conversation, error) {
		return c.s.UpdateConversation(c.ctx, c.account, conv.ID, agents.ConversationUpdate{Version: &version, Limits: c.limits})
	}
	if got, err := move(0); err != nil || got.AgentVersion != 2 || got.RunID != first.RunID {
		t.Fatalf("moved %+v %v", got, err)
	}
	c.end(first, agents.StateSucceeded, "ONE", true)

	// The new version has the files and the messages, and its own
	// instructions: the old session holds those of version 1.
	c.send(conv.ID, "two")
	second := c.claim()
	if second.AgentVersion != 2 || second.Continue == nil || second.Continue.FromRunID != first.RunID || second.Continue.Session ||
		!strings.Contains(*second.Prompt, `"ONE"`) {
		t.Fatalf("second turn %q of version %d continues %+v", *second.Prompt, second.AgentVersion, second.Continue)
	}
	// It made no model call, so what it left holds no session of its own.
	if err := c.s.ReserveWorkspace(c.ctx, c.account, second.RunID, second.LeaseToken, "k/2"); err != nil {
		t.Fatal(err)
	}
	if err := c.s.FinishRun(c.ctx, c.account, second.RunID, second.LeaseToken, agents.Finish{State: agents.StateFailed,
		Workspace: &agents.SavedWorkspace{SHA256: strings.Repeat("ab", 32), Bytes: 42, Session: true}}); err != nil {
		t.Fatal(err)
	}
	c.send(conv.ID, "three")
	third := c.claim()
	if third.Continue == nil || third.Continue.Session || !strings.Contains(*third.Prompt, `"ONE"`) {
		t.Fatalf("third turn %q continues %+v", *third.Prompt, third.Continue)
	}
	c.end(third, agents.StateSucceeded, "THREE", true)
	c.send(conv.ID, "four")
	if fourth := c.claim(); fourth.Continue == nil || !fourth.Continue.Session || *fourth.Prompt != "four" {
		t.Fatalf("fourth turn %q continues %+v", *fourth.Prompt, fourth.Continue)
	}

	if got, err := move(1); err != nil || got.AgentVersion != 1 {
		t.Errorf("back to a version by its number: %+v %v", got, err)
	}
	if _, err := move(9); !errors.Is(err, agents.ErrNotFound) {
		t.Errorf("a version that does not exist: %v", err)
	}
	if _, err := c.s.UpdateConversation(c.ctx, uuid.NewString(), conv.ID, agents.ConversationUpdate{Version: new(int), Limits: c.limits}); !errors.Is(err, agents.ErrConversationNotFound) {
		t.Errorf("another account's conversation: %v", err)
	}
	c.exec(`UPDATE agent_conversations SET customer_started=true WHERE id=$1`, conv.ID)
	if _, err := move(2); !errors.Is(err, agents.ErrCustomerConversation) {
		t.Errorf("a customer's conversation: %v", err)
	}
}
