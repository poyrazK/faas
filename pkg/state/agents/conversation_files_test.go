package agents_test

// adr: 20261224213000 — amendment 6: files users send, and what a
// conversation's model calls may cost.

import (
	"errors"
	"fmt"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/state/agents"
)

const plenty = 1 << 30

func (c conversationTest) upload(conv, name string, size int64) string {
	c.Helper()
	id, key, err := c.s.ReserveConversationFile(c.ctx, c.account, conv, agents.NewConversationFile{Name: name, Bytes: size, AccountBytes: plenty})
	if err != nil {
		c.Fatal(err)
	}
	if !strings.HasSuffix(key, c.account+"/"+id) {
		c.Errorf("key %q of file %s", key, id)
	}
	if err := c.s.CompleteConversationFile(c.ctx, id, "sha256:"+strings.Repeat("a", 64)); err != nil {
		c.Fatal(err)
	}
	return id
}

func (c conversationTest) sendFiles(conv, content string, ids ...string) error {
	_, _, err := c.s.SendMessage(c.ctx, c.account, conv, agents.NewMessage{Content: content, Files: ids}, c.limits)
	return err
}

func budgetUpdate(millicents int64) agents.ConversationUpdate {
	return agents.ConversationUpdate{BudgetMillicents: &millicents}
}

func turnFileNames(claim agents.Claim) string {
	var out []string
	for _, f := range claim.ConversationFiles {
		out = append(out, fmt.Sprintf("%d/%s:%v", f.Seq, f.Name, f.Current))
	}
	return strings.Join(out, " ")
}

func TestConversationFiles(t *testing.T) {
	c := openConversations(t)
	conv := c.start("")
	a, b := c.upload(conv.ID, "b.txt", 5), c.upload(conv.ID, "a.txt", 7)
	if err := c.sendFiles(conv.ID, "one", a, b); err != nil {
		t.Fatal(err)
	}
	if err := c.sendFiles(conv.ID, "again", a); !errors.Is(err, agents.ErrConversationFileNotFound) {
		t.Errorf("a file was sent twice: %v", err)
	}
	found, err := c.s.ConversationMessages(c.ctx, c.account, conv.ID, 0, 10)
	if err != nil || len(found) != 1 || len(found[0].Files) != 2 || found[0].Files[0].Name != "a.txt" || found[0].Files[0].Size != 7 || found[0].Files[0].Key == "" {
		t.Fatalf("messages %+v %v", found, err)
	}
	first := c.claim()
	if got := turnFileNames(first); got != "1/a.txt:true 1/b.txt:true" {
		t.Errorf("the first turn got %q", got)
	}
	if n := c.count(`SELECT count(*) FROM agent_runs WHERE id=$1 AND input_untrusted`, first.RunID); n != 1 {
		t.Error("a turn with files is trusted")
	}
	// A message that waits is as untrusted, and its turn also gets the earlier files.
	if err := c.sendFiles(conv.ID, "two", c.upload(conv.ID, "a.txt", 9)); err != nil {
		t.Fatal(err)
	}
	c.end(first, agents.StateSucceeded, "ONE", false)
	second := c.claim()
	if got := turnFileNames(second); got != "2/a.txt:true 1/a.txt:false 1/b.txt:false" && got != "3/a.txt:true 1/a.txt:false 1/b.txt:false" {
		t.Errorf("the second turn got %q", got)
	}
	if n := c.count(`SELECT count(*) FROM agent_runs WHERE id=$1 AND input_untrusted`, second.RunID); n != 1 {
		t.Error("a waiting message's files are trusted")
	}
}

func TestConversationTurnFilesFit(t *testing.T) {
	c := openConversations(t)
	conv := c.start("")
	const most = api.AgentConversationTurnFileBytesMax
	for _, sizes := range [][]int64{{most / 2}, {most - 10}, {8}} {
		var ids []string
		for i, size := range sizes {
			ids = append(ids, c.upload(conv.ID, fmt.Sprintf("f%d-%d", size, i), size))
		}
		if err := c.sendFiles(conv.ID, "m", ids...); err != nil {
			t.Fatal(err)
		}
		claim := c.claim()
		var total int64
		for i, f := range claim.ConversationFiles {
			total += f.Bytes
			if (i == 0) != f.Current {
				t.Errorf("file %d of the turn: %+v", i, f)
			}
		}
		if total > most {
			t.Errorf("a turn got %d bytes", total)
		}
		c.end(claim, agents.StateSucceeded, "ok", false)
	}
}

func TestConversationFileRefusals(t *testing.T) {
	c := openConversations(t)
	conv, other := c.start(""), c.start("")
	pending, _, err := c.s.ReserveConversationFile(c.ctx, c.account, conv.ID, agents.NewConversationFile{Name: "p", Bytes: 1, AccountBytes: plenty})
	if err != nil {
		t.Fatal(err)
	}
	old := c.upload(conv.ID, "old", 1)
	c.exec(`UPDATE agent_conversation_files SET created_at=now()-interval '61 minutes' WHERE id=$1`, old)
	const most = api.AgentConversationTurnFileBytesMax
	for name, tc := range map[string]struct {
		ids  []string
		want error
	}{
		"not an ID":                  {[]string{"x"}, agents.ErrConversationFileNotFound},
		"unknown":                    {[]string{uuid.NewString()}, agents.ErrConversationFileNotFound},
		"of another conversation":    {[]string{c.upload(other.ID, "o", 1)}, agents.ErrConversationFileNotFound},
		"not stored yet":             {[]string{pending}, agents.ErrConversationFileNotFound},
		"too old":                    {[]string{old}, agents.ErrConversationFileNotFound},
		"one name twice":             {[]string{c.upload(conv.ID, "same", 1), c.upload(conv.ID, "same", 1)}, agents.ErrConversationFileNames},
		"too large together":         {[]string{c.upload(conv.ID, "l1", most), c.upload(conv.ID, "l2", 1)}, agents.ErrConversationFilesTooLarge},
		"one good and one not known": {[]string{c.upload(conv.ID, "good", 1), uuid.NewString()}, agents.ErrConversationFileNotFound},
	} {
		if err := c.sendFiles(conv.ID, name, tc.ids...); !errors.Is(err, tc.want) {
			t.Errorf("%s: %v", name, err)
		}
	}
	if n := c.count(`SELECT count(*) FROM agent_conversation_messages`) + c.count(`SELECT count(*) FROM agent_conversation_files WHERE message_seq IS NOT NULL`); n != 0 {
		t.Errorf("a refused message left %d rows", n)
	}

	reserve := func(account, conv string, size, accountBytes int64) error {
		_, _, err := c.s.ReserveConversationFile(c.ctx, account, conv, agents.NewConversationFile{Name: "x", Bytes: size, AccountBytes: accountBytes})
		return err
	}
	if err := reserve(uuid.NewString(), conv.ID, 1, plenty); !errors.Is(err, agents.ErrConversationNotFound) {
		t.Errorf("another account's conversation: %v", err)
	}
	limit := func(want string, err error) {
		t.Helper()
		var got *agents.LimitError
		if !errors.As(err, &got) || got.Limit != want {
			t.Errorf("want %s: %v", want, err)
		}
	}
	limit("AgentConversationFileBytesPerAccount", reserve(c.account, conv.ID, 100, 100))
	stored := func(n int, bytes int64) {
		c.exec(`DELETE FROM agent_conversation_files WHERE conversation_id=$1`, other.ID)
		c.exec(`INSERT INTO agent_conversation_files (account_id, conversation_id, name, bytes, object_key, created_at)
			SELECT $1, $2, 'n', $4, 'k', now()-interval '2 hours' FROM generate_series(1, $3)`, c.account, other.ID, n, bytes)
	}
	stored(1, api.AgentConversationFileBytesMax)
	limit("AgentConversationFileBytesMax", reserve(c.account, other.ID, 1, plenty))
	stored(api.AgentConversationFilesMax, 1)
	limit("AgentConversationFilesMax", reserve(c.account, other.ID, 1, plenty))
	c.exec(`UPDATE agent_conversations SET customer_started=true WHERE id=$1`, conv.ID)
	if err := reserve(c.account, conv.ID, 1, plenty); !errors.Is(err, agents.ErrCustomerConversation) {
		t.Errorf("a customer's conversation: %v", err)
	}
}

// Files that no message takes must not fill the account.
func TestUnsentConversationFiles(t *testing.T) {
	c := openConversations(t)
	reserve := func(conv string, size int64, browser bool) string {
		_, _, err := c.s.ReserveConversationFile(c.ctx, c.account, conv, agents.NewConversationFile{Name: "x", Bytes: size, AccountBytes: plenty, Browser: browser})
		var limit *agents.LimitError
		if errors.As(err, &limit) {
			return limit.Limit
		}
		if err != nil {
			t.Fatal(err)
		}
		return ""
	}
	want := func(want, got string) {
		t.Helper()
		if got != want {
			t.Errorf("refused by %q, want %q", got, want)
		}
	}
	large := c.start("").ID
	const most = api.AgentConversationTurnFileBytesMax
	for held := int64(0); held+most <= api.AgentConversationFileUnsentBytesMax; held += most {
		want("", reserve(large, most, false))
	}
	want("AgentConversationFileUnsentBytesMax", reserve(large, 1, false))

	many := c.start("").ID
	var ids []string
	for range api.AgentConversationFilesUnsentMax {
		ids = append(ids, c.upload(many, fmt.Sprintf("f%d", len(ids)), 1))
	}
	want("AgentConversationFilesUnsentMax", reserve(many, 1, false))
	if err := c.sendFiles(many, "m", ids[0]); err != nil {
		t.Fatal(err)
	}
	want("", reserve(many, 1, false)) // a sent file makes room
	c.exec(`UPDATE agent_conversation_files SET created_at=now()-interval '61 minutes' WHERE conversation_id=$1`, many)
	want("", reserve(many, 1, true)) // and so does one that is too old to send

	c.exec(`INSERT INTO agent_conversation_files (account_id, conversation_id, message_seq, name, bytes, sha256, object_key)
		SELECT $1, $2, 9, 'n'||i, 1, 'sha256:'||repeat('a', 64), 'k' FROM generate_series(1, $3) i`, c.account, many, api.AgentConversationUploadsPerMinute)
	want("AgentConversationUploadsPerMinute", reserve(many, 1, true))
	want("", reserve(many, 1, false)) // the app's own uploads have no pace
}

func TestLeftoverConversationFiles(t *testing.T) {
	c := openConversations(t)
	conv, gone := c.start(""), c.start("")
	sent, fresh, unsent := c.upload(conv.ID, "sent", 1), c.upload(conv.ID, "fresh", 1), c.upload(conv.ID, "unsent", 1)
	if err := c.sendFiles(conv.ID, "m", sent); err != nil {
		t.Fatal(err)
	}
	orphan := c.upload(gone.ID, "orphan", 1)
	reserve := func() string {
		id, _, err := c.s.ReserveConversationFile(c.ctx, c.account, conv.ID, agents.NewConversationFile{Name: "p", Bytes: 1, AccountBytes: plenty})
		if err != nil {
			t.Fatal(err)
		}
		return id
	}
	storing, broken := reserve(), reserve()
	age := func(id string, d time.Duration) {
		c.exec(`UPDATE agent_conversation_files SET created_at=now()-make_interval(secs=>$2) WHERE id=$1`, id, d.Seconds())
	}
	age(sent, 100*time.Hour)
	age(unsent, 26*time.Hour)
	age(broken, 2*time.Hour)
	if err := c.s.DeleteConversation(c.ctx, c.account, gone.ID); err != nil {
		t.Fatal(err)
	}
	ended, err := c.s.EndedConversations(c.ctx)
	if err != nil || len(ended) != 1 {
		t.Fatalf("ended %+v %v", ended, err)
	}
	if err := c.s.RemoveConversation(c.ctx, ended[0]); err != nil {
		t.Fatal(err)
	}
	left, err := c.s.LeftoverConversationFiles(c.ctx)
	if err != nil {
		t.Fatal(err)
	}
	got := map[string]bool{}
	for _, f := range left {
		got[f.ID] = f.Key != ""
		if err := c.s.ForgetConversationFile(c.ctx, f.ID); err != nil {
			t.Fatal(err)
		}
	}
	if len(got) != 3 || !got[unsent] || !got[orphan] || !got[broken] {
		t.Errorf("leftovers %v; kept should be sent %s, fresh %s, storing %s", got, sent, fresh, storing)
	}
	if n := c.count(`SELECT count(*) FROM agent_conversation_files`); n != 3 {
		t.Errorf("%d files left, want 3", n)
	}
}

func TestConversationBudget(t *testing.T) {
	c := openConversations(t)
	conv, _, err := c.s.StartConversation(c.ctx, agents.NewConversation{AccountID: c.account, Agent: "triage", BudgetMillicents: 1000,
		Message: &agents.NewMessage{Content: "one"}, Limits: c.limits})
	if err != nil {
		t.Fatal(err)
	}
	spend := func(claim agents.Claim, millicents int) {
		c.exec(`INSERT INTO agent_run_ai_spend (run_id, account_id, calls, spent_millicents) VALUES ($1, $2, 1, $3)`, claim.RunID, c.account, millicents)
	}
	first := c.claim()
	if first.ConversationBudgetMillicents != 1000 {
		t.Errorf("the first turn may spend %d", first.ConversationBudgetMillicents)
	}
	c.send(conv.ID, "two")
	spend(first, 400)
	c.end(first, agents.StateSucceeded, "ONE", false)
	second := c.claim()
	if second.ConversationBudgetMillicents != 600 {
		t.Errorf("the second turn may spend %d", second.ConversationBudgetMillicents)
	}
	c.send(conv.ID, "three")
	spend(second, 700)
	c.end(second, agents.StateFailed, "", false)
	if got := c.transcript(conv.ID); !strings.Contains(got, "user:three:conversation_budget_reached") {
		t.Errorf("transcript %s", got)
	}
	if got := c.get(conv.ID); got.SpentMillicents != 1100 || got.BudgetMillicents != 1000 {
		t.Errorf("spent %d of %d", got.SpentMillicents, got.BudgetMillicents)
	}
	if err := c.sendFiles(conv.ID, "four"); !errors.Is(err, agents.ErrConversationBudget) {
		t.Errorf("a message past the budget: %v", err)
	}
	if got, err := c.s.UpdateConversation(c.ctx, c.account, conv.ID, budgetUpdate(1500)); err != nil || got.BudgetMillicents != 1500 {
		t.Fatalf("raise: %+v %v", got, err)
	}
	c.send(conv.ID, "four")
	third := c.claim()
	if third.ConversationBudgetMillicents != 400 {
		t.Errorf("after raising it a turn may spend %d", third.ConversationBudgetMillicents)
	}
	c.end(third, agents.StateSucceeded, "ok", false)
	if _, err := c.s.UpdateConversation(c.ctx, c.account, conv.ID, budgetUpdate(0)); err != nil {
		t.Fatal(err)
	}
	c.send(conv.ID, "five")
	if got := c.claim().ConversationBudgetMillicents; got != 0 {
		t.Errorf("without a budget a turn may spend %d", got)
	}
	if _, err := c.s.UpdateConversation(c.ctx, uuid.NewString(), conv.ID, budgetUpdate(1)); !errors.Is(err, agents.ErrConversationNotFound) {
		t.Errorf("another account's budget: %v", err)
	}
}

// What is left may be too little for a model call. Such a refused call costs
// nothing, so the conversation must not go on starting turns that fail.
func TestConversationBudgetTooSmallForACall(t *testing.T) {
	for name, tc := range map[string]struct {
		runBudget int // what the run could spend: at most the 600 left for it
		spent     bool
	}{
		"the conversation's budget":     {600, true},
		"the agent's own, lower budget": {100, false},
	} {
		t.Run(name, func(t *testing.T) {
			c := openConversations(t)
			conv, _, err := c.s.StartConversation(c.ctx, agents.NewConversation{AccountID: c.account, Agent: "triage", BudgetMillicents: 1000,
				Message: &agents.NewMessage{Content: "one"}, Limits: c.limits})
			if err != nil {
				t.Fatal(err)
			}
			first := c.claim()
			c.send(conv.ID, "two")
			c.exec(`INSERT INTO agent_run_ai_spend (run_id, account_id, calls, spent_millicents) VALUES ($1, $2, 1, 400)`, first.RunID, c.account)
			c.end(first, agents.StateSucceeded, "ONE", false)
			second := c.claim()
			c.send(conv.ID, "three")
			c.exec(`UPDATE agent_runs SET ai_budget_millicents=$2 WHERE id=$1`, second.RunID, tc.runBudget)
			c.exec(`INSERT INTO agent_run_ai_spend (run_id, account_id, calls, spent_millicents) VALUES ($1, $2, 1, 50)`, second.RunID, c.account)
			if err := c.s.FinishRun(c.ctx, c.account, second.RunID, second.LeaseToken, agents.Finish{State: agents.StateFailed, OutcomeCode: api.AgentOutcomeBudgetExhausted}); err != nil {
				t.Fatal(err)
			}
			if err := c.s.AdvanceRunConversation(c.ctx, c.account, second.RunID); err != nil {
				t.Fatal(err)
			}
			if got := strings.Contains(c.transcript(conv.ID), "user:three:conversation_budget_reached"); got != tc.spent {
				t.Fatalf("waiting message refused: %v, want %v; transcript %s", got, tc.spent, c.transcript(conv.ID))
			}
			if !tc.spent {
				return
			}
			if err := c.sendFiles(conv.ID, "four"); !errors.Is(err, agents.ErrConversationBudget) {
				t.Errorf("a new message: %v", err)
			}
			if _, err := c.s.UpdateConversation(c.ctx, c.account, conv.ID, budgetUpdate(1500)); err != nil {
				t.Fatal(err)
			}
			if err := c.sendFiles(conv.ID, "four"); err != nil {
				t.Errorf("a message after a raise: %v", err)
			}
		})
	}
}

func TestCustomerConversationTakesNoBudget(t *testing.T) {
	c := openConversations(t)
	conv := c.start("")
	c.exec(`UPDATE agent_conversations SET customer_started=true WHERE id=$1`, conv.ID)
	if _, err := c.s.UpdateConversation(c.ctx, c.account, conv.ID, budgetUpdate(5)); !errors.Is(err, agents.ErrCustomerConversation) {
		t.Errorf("a customer's conversation took a budget: %v", err)
	}
}
