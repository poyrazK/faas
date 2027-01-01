package agents_test

// adr: 20261222164500 — amendment 9: files a customer sends, conversations it
// holds, the events about both, and offers an app's release sets.

import (
	"context"
	"encoding/json"
	"errors"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/state/agents"
)

func offerWith(t *testing.T, s *agents.Store, change func(*agents.OfferSpec)) {
	t.Helper()
	o := startable(500)
	change(&o)
	if _, _, err := s.PutOffer(context.Background(), account, "triage", o, 5); err != nil {
		t.Fatal(err)
	}
}

func newFiles(digest string, size int64) agents.NewCustomerFiles {
	return agents.NewCustomerFiles{Agent: "triage", Source: agents.RunSource{SHA256: strings.Repeat(digest, 32), Bytes: size},
		Files: []agents.SentFile{{Name: "a.pdf", Size: size}}, TTL: time.Hour, TenantBytes: 100, AccountBytes: 150}
}

func sendFiles(t *testing.T, s *agents.Store, tenantID, digest string) string {
	t.Helper()
	up, err := s.ReserveCustomerFiles(context.Background(), account, tenantID, newFiles(digest, 40))
	if err != nil {
		t.Fatal(err)
	}
	if err := s.CompleteCustomerFiles(context.Background(), up.ID); err != nil {
		t.Fatal(err)
	}
	return up.ID
}

func startWithFiles(s *agents.Store, tenantID, files string) (agents.CustomerRun, error) {
	run, _, err := s.AdmitCustomerRun(context.Background(), account, tenantID, agents.NewCustomerRun{Agent: "triage", FilesID: files,
		Inputs: json.RawMessage(`{}`), CheckInputs: valid}, api.PlanPro)
	return run, err
}

func TestCustomerFiles(t *testing.T) {
	s, pool := selling(t, 500, agents.PlanAgentSpec{})
	ctx := context.Background()
	if _, err := s.ReserveCustomerFiles(ctx, account, tenant, newFiles("aa", 40)); !errors.Is(err, agents.ErrCustomerFilesOff) {
		t.Fatalf("an agent without files: %v", err)
	}
	offerWith(t, s, func(o *agents.OfferSpec) { o.Files = api.AgentOfferFilesRequired })
	if _, err := startWithFiles(s, tenant, ""); !errors.Is(err, agents.ErrCustomerFilesRequired) {
		t.Fatalf("a run without the files it needs: %v", err)
	}
	pending, err := s.ReserveCustomerFiles(ctx, account, tenant, newFiles("aa", 40))
	if err != nil {
		t.Fatal(err)
	}
	if _, err := startWithFiles(s, tenant, pending.ID); !errors.Is(err, agents.ErrCustomerFilesNotFound) {
		t.Fatalf("an upload that is not stored yet: %v", err)
	}
	// One that was never stored frees its bytes and is swept.
	if err := s.AbandonCustomerFiles(ctx, pending.ID); err != nil {
		t.Fatal(err)
	}
	if again, err := s.ReserveCustomerFiles(ctx, account, tenant, newFiles("ab", 40)); err != nil {
		t.Fatal(err)
	} else if err := s.AbandonCustomerFiles(ctx, again.ID); err != nil {
		t.Fatal(err)
	}
	if n, err := s.SweepCustomerFiles(ctx, 10, func(context.Context, string, string) error { return nil }); err != nil || n != 2 {
		t.Fatalf("swept %d uploads that were given up, %v", n, err)
	}
	if pending, err = s.ReserveCustomerFiles(ctx, account, tenant, newFiles("aa", 40)); err != nil {
		t.Fatal(err)
	}
	files := sendFiles(t, s, tenant, "bb")
	for name, id := range map[string]string{"another customer's": sendFiles(t, s, neighbor, "cc"), "no upload": uuid.NewString(), "not an ID": "x"} {
		if _, err := startWithFiles(s, tenant, id); !errors.Is(err, agents.ErrCustomerFilesNotFound) {
			t.Errorf("%s: %v", name, err)
		}
	}
	if _, err := s.ReserveCustomerFiles(ctx, account, tenant, newFiles("dd", 40)); limitName(err) != agents.CustomerLimitFileBytes {
		t.Errorf("past the customer's bytes: %v", err)
	}
	if _, err := s.ReserveCustomerFiles(ctx, account, neighbor, newFiles("dd", 40)); !errors.Is(err, agents.ErrCustomerShareFull) {
		t.Errorf("past all customers' bytes: %v", err)
	}

	run, err := startWithFiles(s, tenant, files)
	if err != nil {
		t.Fatal(err)
	}
	got, err := s.CustomerRun(ctx, account, tenant, run.ID)
	if err != nil || len(got.Files) != 1 || got.Files[0].Name != "a.pdf" {
		t.Fatalf("run = %+v, %v", got, err)
	}
	claim, found, err := s.ClaimRun(ctx, "agentd-1", uuid.NewString(), time.Minute, func(string) int { return 5 })
	if err != nil || !found || claim.Source == nil || claim.Source.SHA256 != strings.Repeat("bb", 32) || len(claim.CustomerFiles) != 1 {
		t.Fatalf("claim = %+v %v %v", claim, found, err)
	}

	// The sweep keeps what an unfinished run still reads.
	execSQL(t, pool, `UPDATE agent_customer_files SET expires_at = now() - interval '1 minute'`)
	var removed []string
	remove := func(_ context.Context, accountID, digest string) error {
		removed = append(removed, digest[:2])
		return nil
	}
	if n, err := s.SweepCustomerFiles(ctx, 10, remove); err != nil || n != 2 || slices.Contains(removed, "bb") {
		t.Fatalf("swept %v, %v", removed, err)
	}
	execSQL(t, pool, `UPDATE agent_runs SET state = 'succeeded', finished_at = now() WHERE id = $1`, run.ID)
	broken := errors.New("storage is down")
	if _, err := s.SweepCustomerFiles(ctx, 10, func(context.Context, string, string) error { return broken }); !errors.Is(err, broken) {
		t.Fatalf("a failed removal: %v", err)
	}
	if n, err := s.SweepCustomerFiles(ctx, 10, remove); err != nil || n != 1 || !slices.Contains(removed, "bb") {
		t.Fatalf("swept %v after the run ended, %v", removed, err)
	}
}

func openChat(s *agents.Store, tenantID, message, files string) (agents.Conversation, error) {
	c, _, err := s.StartCustomerConversation(context.Background(), account, tenantID, agents.NewConversation{Agent: "triage", Inputs: json.RawMessage(`{}`),
		Message: &agents.NewMessage{Content: message}, Limits: agents.ConversationPlanLimits(api.PlanPro),
		Customer: &agents.CustomerChat{FilesID: files, CheckInputs: valid}})
	return c, err
}

func TestCustomerConversations(t *testing.T) {
	two := 2
	s, pool := selling(t, 500, agents.PlanAgentSpec{MaxRunsPerDay: &two})
	c := conversationTest{T: t, ctx: context.Background(), pool: pool, s: s, account: account, limits: agents.ConversationPlanLimits(api.PlanPro)}
	if _, err := openChat(s, tenant, "hello", ""); !errors.Is(err, agents.ErrCustomerChatOff) {
		t.Fatalf("an agent without conversations: %v", err)
	}
	offerWith(t, s, func(o *agents.OfferSpec) { o.Chat, o.Files = true, api.AgentOfferFilesOptional })
	files := sendFiles(t, s, tenant, "bb")
	if _, err := openChat(s, tenant, "hello", "abc"); !errors.Is(err, agents.ErrCustomerFilesNotFound) {
		t.Fatalf("an upload ID that is none: %v", err)
	}
	chat, err := openChat(s, tenant, "hello", files)
	if err != nil || !chat.CustomerStarted || chat.TenantID != tenant || chat.Title != "Triage" || chat.RunID == "" {
		t.Fatalf("conversation = %+v, %v", chat, err)
	}
	// The turn is a run the customer started, tainted and waiting for its charge.
	if n := c.count(`SELECT count(*) FROM agent_runs r JOIN agent_run_charge_queue q ON q.run_id = r.id
		WHERE r.id = $1 AND r.customer_started AND r.input_untrusted`, chat.RunID); n != 1 {
		t.Fatal("the message is not a customer's charged run")
	}
	if n := c.count(`SELECT count(*) FROM agent_run_notices WHERE run_id = $1`, chat.RunID); n != 0 {
		t.Fatal("a message sends an email")
	}
	claim := c.claim()
	if claim.Source == nil || len(claim.CustomerFiles) != 1 {
		t.Fatalf("the first turn has no files: %+v", claim.Source)
	}

	// Only its customer sees it and sends to it.
	if _, err := s.CustomerConversation(c.ctx, account, neighbor, chat.ID); !errors.Is(err, agents.ErrConversationNotFound) {
		t.Errorf("a neighbor reads it: %v", err)
	}
	send := func(tenantID, content string) error {
		_, _, err := s.SendMessage(c.ctx, account, chat.ID, agents.NewMessage{Content: content, TenantID: tenantID}, c.limits)
		return err
	}
	if err := send(neighbor, "x"); !errors.Is(err, agents.ErrConversationNotFound) {
		t.Errorf("a neighbor sends: %v", err)
	}
	if err := send("", "x"); !errors.Is(err, agents.ErrCustomerConversation) {
		t.Errorf("the seller sends on the customer's bill: %v", err)
	}
	seller, _, err := s.StartConversation(c.ctx, agents.NewConversation{AccountID: account, Agent: "triage", TenantID: tenant, Limits: c.limits})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := s.CustomerConversation(c.ctx, account, tenant, seller.ID); !errors.Is(err, agents.ErrConversationNotFound) {
		t.Errorf("the customer reads what the seller opened: %v", err)
	}
	if list, err := s.Conversations(c.ctx, account, agents.ConversationFilter{TenantID: tenant, CustomerOnly: true, Limit: 10}); err != nil || len(list) != 1 || list[0].ID != chat.ID {
		t.Errorf("the customer's list = %+v, %v", list, err)
	}

	// The third message of the day waits, then meets the plan's limit.
	if err := send(tenant, "second"); err != nil {
		t.Fatal(err)
	}
	if err := send(tenant, "third"); err != nil {
		t.Fatal(err)
	}
	c.end(claim, agents.StateSucceeded, "hi", false)
	c.end(c.claim(), agents.StateSucceeded, "again", false)
	if got := c.transcript(chat.ID); !strings.HasSuffix(got, "user:third:customer_limit_reached") && !strings.Contains(got, "user:third:customer_limit_reached") {
		t.Fatalf("transcript = %s", got)
	}
	run, err := s.CustomerRun(c.ctx, account, tenant, chat.RunID)
	if err != nil || run.ConversationID != chat.ID {
		t.Fatalf("run = %+v, %v", run, err)
	}
	// An open conversation keeps its files.
	c.exec(`UPDATE agent_customer_files SET expires_at = now() - interval '1 minute'`)
	keep := func(context.Context, string, string) error { return nil }
	if n, err := s.SweepCustomerFiles(c.ctx, 10, keep); err != nil || n != 0 {
		t.Fatalf("swept %d files of an open conversation, %v", n, err)
	}
	if err := s.DeleteConversation(c.ctx, account, chat.ID); err != nil {
		t.Fatal(err)
	}
	if n, err := s.SweepCustomerFiles(c.ctx, 10, keep); err != nil || n != 1 {
		t.Fatalf("swept %d files of a deleted conversation, %v", n, err)
	}
}

// What the offer says about files holds when a conversation opens; a later
// message cannot bring any, so a change must not end the conversation.
func TestConversationKeepsItsFilesRule(t *testing.T) {
	for name, tc := range map[string]struct {
		before, after string
		files         bool
	}{
		"files now required": {api.AgentOfferFilesOptional, api.AgentOfferFilesRequired, false},
		"files now refused":  {api.AgentOfferFilesRequired, api.AgentOfferFilesNone, true},
	} {
		t.Run(name, func(t *testing.T) {
			s, pool := selling(t, 500, agents.PlanAgentSpec{})
			c := conversationTest{T: t, ctx: context.Background(), pool: pool, s: s, account: account, limits: agents.ConversationPlanLimits(api.PlanPro)}
			offerWith(t, s, func(o *agents.OfferSpec) { o.Chat, o.Files = true, tc.before })
			var files string
			if tc.files {
				files = sendFiles(t, s, tenant, "bb")
			}
			chat, err := openChat(s, tenant, "one", files)
			if err != nil {
				t.Fatal(err)
			}
			c.end(c.claim(), agents.StateSucceeded, "hi", false)
			offerWith(t, s, func(o *agents.OfferSpec) { o.Chat, o.Files = true, tc.after })
			if _, _, err := s.SendMessage(c.ctx, account, chat.ID, agents.NewMessage{Content: "two", TenantID: tenant}, c.limits); err != nil {
				t.Fatalf("a later message: %v", err)
			}
			if claim := c.claim(); (claim.Source != nil) != tc.files {
				t.Fatalf("the later turn's files = %+v", claim.Source)
			}
			if _, err := openChat(s, tenant, "new", files); err == nil {
				t.Fatal("a new conversation ignores the offer's rule")
			}
		})
	}
}

// One price pays for a whole conversation: the first message that succeeds
// takes it, and the terms it was opened under hold until it ends.
func TestConversationChargedOnce(t *testing.T) {
	s, pool := selling(t, 500, agents.PlanAgentSpec{})
	c := conversationTest{T: t, ctx: context.Background(), pool: pool, s: s, account: account, limits: agents.ConversationPlanLimits(api.PlanPro)}
	offerWith(t, s, func(o *agents.OfferSpec) {
		o.Chat, o.ChatPricing, o.ChatMessagesMax = true, api.AgentChatPerConversation, 3
	})
	chat, err := openChat(s, tenant, "one", "")
	if err != nil || chat.OfferRevision == 0 || chat.MessagesMax != 3 || chat.MessagesSent != 1 {
		t.Fatalf("conversation = %+v, %v", chat, err)
	}
	reserved := func(want int64) {
		t.Helper()
		now, err := s.Conversation(c.ctx, account, chat.ID)
		if err != nil {
			t.Fatal(err)
		}
		if n := c.count(`SELECT count(*) FROM agent_run_charge_queue q JOIN agent_runs r ON r.id = q.run_id
			WHERE q.run_id = $1 AND q.conversation_id = $2 AND q.max_millicents = $3 AND r.offer_revision = $4`, now.RunID, chat.ID, want, chat.OfferRevision); n != 1 {
			t.Fatalf("the message does not reserve %d under revision %d", want, chat.OfferRevision)
		}
	}
	send := func(content string) error {
		_, _, err := s.SendMessage(c.ctx, account, chat.ID, agents.NewMessage{Content: content, TenantID: tenant}, c.limits)
		return err
	}
	reserved(500)
	c.end(c.claim(), agents.StateFailed, "", false)

	// A dearer offer that charges each message is for new conversations.
	offerWith(t, s, func(o *agents.OfferSpec) { o.Chat, o.PriceMillicents = true, 900 })
	if err := send("two"); err != nil {
		t.Fatal(err)
	}
	reserved(500)
	c.end(c.claim(), agents.StateSucceeded, "hi", false)
	// meterd has not charged the second message yet; the third is free.
	if err := send("three"); err != nil {
		t.Fatal(err)
	}
	reserved(0)
	c.end(c.claim(), agents.StateSucceeded, "bye", false)
	if err := send("four"); !errors.Is(err, agents.ErrConversationFull) {
		t.Fatalf("a message the price does not cover: %v", err)
	}
	next, err := openChat(s, tenant, "again", "")
	if err != nil || next.OfferRevision != 0 {
		t.Fatalf("a conversation under the new offer = %+v, %v", next, err)
	}
}

func deliveries(t *testing.T, pool *pgxpool.Pool) map[string]json.RawMessage {
	t.Helper()
	rows, err := pool.Query(context.Background(), `SELECT event, payload FROM app_webhook_deliveries`)
	if err != nil {
		t.Fatal(err)
	}
	defer rows.Close()
	out := map[string]json.RawMessage{}
	for rows.Next() {
		var event string
		var payload json.RawMessage
		if err := rows.Scan(&event, &payload); err != nil {
			t.Fatal(err)
		}
		if out[event] != nil {
			t.Errorf("%s was sent twice", event)
		}
		out[event] = payload
	}
	return out
}

func TestCustomerWebhookEvents(t *testing.T) {
	one := 1
	s, pool := selling(t, 500, agents.PlanAgentSpec{MaxRunsPerDay: &one})
	c := conversationTest{T: t, ctx: context.Background(), pool: pool, s: s, account: account}
	c.exec(`INSERT INTO app_webhooks (id, account_id, scope, event_filter, platform_tenant_id) VALUES
		(gen_random_uuid(), $1, 'account', $2, NULL), (gen_random_uuid(), $1, 'platform_tenant', $3, $4), (gen_random_uuid(), $1, 'platform_tenant', $3, $5)`,
		account, api.AllowedAccountAgentWebhookEvents, api.CustomerAgentWebhookEvents, tenant, uuid.NewString())
	run, _, err := start(s, tenant, "")
	if err != nil {
		t.Fatal(err)
	}
	for range 2 { // announced once a day
		_, _, err = start(s, tenant, "")
		if limitName(err) != agents.CustomerLimitAgentPerDay {
			t.Fatalf("a second run: %v", err)
		}
		if err := s.RecordCustomerLimit(c.ctx, account, tenant, "triage", err); err != nil {
			t.Fatal(err)
		}
	}
	if err := s.RecordCustomerLimit(c.ctx, account, tenant, "triage", agents.ErrCustomerStartsPaused); err != nil {
		t.Fatal(err)
	}
	claim := c.claim()
	if err := s.FinishRun(c.ctx, account, run.ID, claim.LeaseToken, agents.Finish{State: agents.StateFailed, OutcomeCode: "harness_failed",
		OutcomeMessage: "secret of the seller", Result: json.RawMessage(`{"a":1}`)}); err != nil {
		t.Fatal(err)
	}
	got := deliveries(t, pool)
	for _, event := range []string{api.AgentRunFinishedWebhookEvent, api.CustomerAgentRunFinishedWebhookEvent, api.AgentCustomerLimitWebhookEvent, api.CustomerAgentLimitWebhookEvent} {
		if got[event] == nil {
			t.Errorf("%s was not sent", event)
		}
	}
	var finished api.CustomerAgentRunFinishedPayload
	if err := json.Unmarshal(got[api.CustomerAgentRunFinishedWebhookEvent], &finished); err != nil {
		t.Fatal(err)
	}
	if finished.RunID != run.ID || finished.State != api.CustomerRunFailed || !finished.StartedByCustomer || finished.Title != "Triage" ||
		strings.Contains(string(got[api.CustomerAgentRunFinishedWebhookEvent]), "secret") {
		t.Errorf("the customer hears %s", got[api.CustomerAgentRunFinishedWebhookEvent])
	}
	var limit api.AgentCustomerLimitPayload
	if err := json.Unmarshal(got[api.AgentCustomerLimitWebhookEvent], &limit); err != nil || limit.Tenant != tenant || limit.Agent != "triage" || limit.Max != 1 {
		t.Errorf("the seller hears %s, %v", got[api.AgentCustomerLimitWebhookEvent], err)
	}
	if strings.Contains(string(got[api.CustomerAgentLimitWebhookEvent]), tenant) {
		t.Errorf("the customer hears %s", got[api.CustomerAgentLimitWebhookEvent])
	}
}

// A delivery of the seller's that failed is not the customer's problem.
func TestCustomerHearsTheResultOfAnUndeliveredRun(t *testing.T) {
	s, pool := selling(t, 0, agents.PlanAgentSpec{})
	c := conversationTest{T: t, ctx: context.Background(), pool: pool, s: s, account: account}
	c.exec(`INSERT INTO app_webhooks (id, account_id, scope, event_filter, platform_tenant_id) VALUES
		(gen_random_uuid(), $1, 'account', $2, NULL), (gen_random_uuid(), $1, 'platform_tenant', $3, $4)`, account, api.AllowedAccountAgentWebhookEvents, api.CustomerAgentWebhookEvents, tenant)
	run, _, err := start(s, tenant, "")
	if err != nil {
		t.Fatal(err)
	}
	if err := s.FinishRun(c.ctx, account, run.ID, c.claim().LeaseToken, agents.Finish{State: agents.StateFailed, OutcomeCode: "delivery_failed", Result: json.RawMessage(`{"a":1}`)}); err != nil {
		t.Fatal(err)
	}
	got := deliveries(t, pool)
	var finished api.CustomerAgentRunFinishedPayload
	if err := json.Unmarshal(got[api.CustomerAgentRunFinishedWebhookEvent], &finished); err != nil || finished.State != api.CustomerRunSucceeded || len(finished.Result) == 0 {
		t.Errorf("the customer hears %s, %v", got[api.CustomerAgentRunFinishedWebhookEvent], err)
	}
	var seller api.AgentRunFinishedWebhookPayload
	if err := json.Unmarshal(got[api.AgentRunFinishedWebhookEvent], &seller); err != nil || seller.Result != nil {
		t.Errorf("the seller hears %s, %v", got[api.AgentRunFinishedWebhookEvent], err)
	}
}

func TestPausedScheduleIsAnnounced(t *testing.T) {
	s, pool := selling(t, 0, agents.PlanAgentSpec{})
	ctx := context.Background()
	execSQL(t, pool, `INSERT INTO app_webhooks (id, account_id, scope, event_filter, platform_tenant_id) VALUES
		(gen_random_uuid(), $1, 'account', $2, NULL), (gen_random_uuid(), $1, 'platform_tenant', $3, $4)`, account, api.AllowedAccountAgentWebhookEvents, api.CustomerAgentWebhookEvents, tenant)
	if _, err := s.CreateCustomerSchedule(ctx, account, tenant, newSchedule(time.Now().Add(-time.Minute))); err != nil {
		t.Fatal(err)
	}
	due, err := s.ClaimDueSchedules(ctx, 10, time.Minute)
	if err != nil || len(due) != 1 {
		t.Fatalf("due = %+v, %v", due, err)
	}
	next := time.Now().Add(time.Hour)
	if ok, err := s.FinishDueSchedule(ctx, due[0], agents.ScheduleOutcome{PausedReason: agents.SchedulePausedRefused, Refusal: api.CodeAgentNotInPlan, Refusals: 3, NextDue: next, NextTry: next}); err != nil || !ok {
		t.Fatalf("finish = %v, %v", ok, err)
	}
	got := deliveries(t, pool)
	var seller, customer api.AgentSchedulePausedPayload
	if err := errors.Join(json.Unmarshal(got[api.AgentSchedulePausedWebhookEvent], &seller), json.Unmarshal(got[api.CustomerAgentSchedulePausedWebhookEvent], &customer)); err != nil {
		t.Fatalf("%v in %v", err, got)
	}
	if seller.Tenant != tenant || customer.Tenant != "" || customer.Reason != "refused" || customer.LastRefusal != api.CodeAgentNotInPlan || customer.ScheduleID != due[0].ID {
		t.Errorf("seller %+v, customer %+v", seller, customer)
	}
	// A schedule cannot send the files an offer requires.
	offerWith(t, s, func(o *agents.OfferSpec) { o.Files = api.AgentOfferFilesRequired })
	if _, err := s.CreateCustomerSchedule(ctx, account, tenant, newSchedule(next)); !errors.Is(err, agents.ErrCustomerFilesRequired) {
		t.Errorf("a schedule of an agent that needs files: %v", err)
	}
}

func TestReleasedOffers(t *testing.T) {
	pool, s := deployFixture(t)
	ctx := context.Background()
	release := func(prompt string, o *agents.OfferSpec) string {
		t.Helper()
		d := declared(prompt)
		d[0].Spec.Offer = o
		pins, err := s.ResolveDeployment(ctx, agents.DeployTarget{AccountID: account, AppID: shopApp, Scope: "default", MaxOffers: 1}, d, 10)
		if err != nil {
			t.Fatal(err)
		}
		raw, err := json.Marshal(pins)
		if err != nil {
			t.Fatal(err)
		}
		return deployment(t, pool, string(raw), "building", "pending", 0) //nolint:contextcheck // a test helper with its own context
	}
	apply := func(want int) {
		t.Helper()
		stale, err := s.StaleOffers(ctx, 10, 0)
		if err != nil || len(stale) != want {
			t.Fatalf("stale = %+v, %v; want %d", stale, err, want)
		}
		for _, o := range stale {
			if _, changed, err := s.ApplyReleasedOffer(ctx, o, 5); err != nil || !changed {
				t.Fatalf("apply = %v, %v", changed, err)
			}
			if _, changed, err := s.ApplyReleasedOffer(ctx, o, 5); err != nil || changed {
				t.Fatalf("applied twice: %v, %v", changed, err)
			}
		}
	}
	price := func() int64 {
		t.Helper()
		o, err := s.Offer(ctx, account, "triage")
		if errors.Is(err, agents.ErrOfferNotFound) {
			return -1
		}
		if err != nil {
			t.Fatal(err)
		}
		return o.PriceMillicents
	}
	cheap, dear := startable(100), startable(900)
	first := release("one", &cheap)
	apply(0) // a deployment that is not live changes nothing
	setDeployment(t, pool, first, "live", "promoted", 100)
	apply(1)
	apply(0)
	if got := price(); got != 100 {
		t.Fatalf("price = %d", got)
	}
	var managed *agents.ManagedError
	if _, _, err := s.PutOffer(ctx, account, "triage", dear, 5); !errors.As(err, &managed) || managed.App != "shop" {
		t.Errorf("an API change of the file's offer: %v", err)
	}
	if err := s.WithdrawOffer(ctx, account, "triage"); !errors.As(err, &managed) {
		t.Errorf("an API withdrawal of the file's offer: %v", err)
	}
	second := release("one", &dear)
	setDeployment(t, pool, first, "superseded", "superseded", 0)
	setDeployment(t, pool, second, "live", "promoted", 100)
	apply(1)
	if got := price(); got != 900 {
		t.Fatalf("price = %d after the second release", got)
	}
	third := release("one", nil)
	setDeployment(t, pool, second, "superseded", "superseded", 0)
	setDeployment(t, pool, third, "live", "promoted", 100)
	apply(1)
	if got := price(); got != -1 {
		t.Fatalf("the offer stayed at %d without its block", got)
	}
	apply(0)
	// Now the API may offer it, and the release leaves that alone.
	if _, _, err := s.PutOffer(ctx, account, "triage", dear, 5); err != nil {
		t.Fatal(err)
	}
	apply(0)
	// A second offer is refused at the deploy, not after it.
	more := declared("one")
	more[0].Name, more[0].Spec.Offer = "second", &cheap
	target := agents.DeployTarget{AccountID: account, AppID: shopApp, Scope: "default", MaxOffers: 1}
	var limit *agents.LimitError
	if _, err := s.ResolveDeployment(ctx, target, more, 10); !errors.As(err, &limit) || limit.Limit != "AgentOffersPerAccount" || limit.Observed != 2 {
		t.Errorf("a deploy past the offers of the plan: %v", err)
	}
	target.MaxOffers = 2
	if _, err := s.ResolveDeployment(ctx, target, more, 10); err != nil {
		t.Errorf("a deploy within the offers of the plan: %v", err)
	}
}

// The customers' share of a day comes back at midnight, so a message does not
// wait for it.
func TestWaitingMessageMeetsTheShareOfTheDay(t *testing.T) {
	s, pool := selling(t, 0, agents.PlanAgentSpec{})
	c := conversationTest{T: t, ctx: context.Background(), pool: pool, s: s, account: account, limits: agents.ConversationPlanLimits(api.PlanPro)}
	offerWith(t, s, func(o *agents.OfferSpec) { o.Chat = true })
	chat, err := openChat(s, tenant, "hello", "")
	if err != nil {
		t.Fatal(err)
	}
	if _, _, err := s.SendMessage(c.ctx, account, chat.ID, agents.NewMessage{Content: "second", TenantID: tenant}, c.limits); err != nil {
		t.Fatal(err)
	}
	c.exec(`INSERT INTO agent_runs (account_id, agent_id, agent_version, tenant_id, trigger, state, ram_mb, timeout_sec, customer_started, offer_revision, finished_at, inputs)
		SELECT account_id, agent_id, agent_version, '`+neighbor+`', trigger, 'succeeded', ram_mb, timeout_sec, true, offer_revision, now(), inputs
		FROM agent_runs, generate_series(1, $1)`, api.AgentCustomerShare(c.limits.Runs.RunsPerDay))
	c.end(c.claim(), agents.StateSucceeded, "hi", false)
	if got := c.transcript(chat.ID); !strings.Contains(got, "user:second:limit_reached") {
		t.Fatalf("transcript = %s", got)
	}
}
