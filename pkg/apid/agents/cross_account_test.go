package agents_test

// ADR-20261218143724 slice 3a, against migrated Postgres: listings,
// allowances, approval holds and handoffs to an agent in another account.
import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/onebox-faas/faas/pkg/agentcard"
	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/state"
	agentstore "github.com/onebox-faas/faas/pkg/state/agents"
)

const (
	partnerAccount  = "99999999-9999-4999-8999-999999999999"
	partnerApp      = "88888888-8888-4888-8888-888888888888"
	partnerEndpoint = "77777777-0000-4777-8777-777777777777"
	partnerDeploy   = "aaaaaaaa-0000-4000-8000-0000000000aa"
)

// newCrossAccountFixture adds a second account whose "partner" agent takes
// handoffs, and puts the calling app in an organization.
func newCrossAccountFixture(t *testing.T) (*eventFixture, string) {
	t.Helper()
	f := newHandoffFixture(t)
	f.enabled[partnerAccount] = true
	f.h.CrossAccountReleased = func(context.Context, state.Account, string) bool { return true }
	f.h.DirectoryReleased = func(context.Context, state.Account, string) bool { return true }
	f.inbox.endpoints[partnerEndpoint] = state.ManagedRealtimeEndpoint{ID: partnerEndpoint, AccountID: partnerAccount, AppID: partnerApp}
	f.sql(t, `INSERT INTO accounts(id, email, plan) VALUES ($1,'partner@example.test','pro')`, partnerAccount)
	f.sql(t, `INSERT INTO apps(id, account_id, slug, ram_mb, max_concurrency, idle_timeout_s) VALUES ($1,$2,'partner',512,1,60)`, partnerApp, partnerAccount)
	f.sql(t, `INSERT INTO managed_realtime_endpoints(id,account_id,app_id,slug,callback_url,callback_auth_token_sealed)
	 VALUES ($1,$2,$3,'handoffs','https://example.test/partner','test')`, partnerEndpoint, partnerAccount, partnerApp)
	f.sql(t, `INSERT INTO managed_realtime_consumer_groups(endpoint_id,channel,name,assigned_sequence,lease_seconds,max_attempts,ordering_metadata_key)
	 VALUES ($1,'agent-inbox','slices',0,120,5,'thread_id')`, partnerEndpoint)
	f.sql(t, `INSERT INTO orgs(slug,name) VALUES ('caller-org','Caller')`)
	var org string
	if err := f.pool.QueryRow(t.Context(), `UPDATE apps SET org_id = (SELECT id FROM orgs WHERE slug = 'caller-org') WHERE id = $1 RETURNING org_id::text`, eventApp).Scan(&org); err != nil {
		t.Fatal(err)
	}
	card, err := agentcard.Validate(api.AgentCard{Name: "Partner reviewer", Description: "Reviews contracts for another company.", Skills: []api.AgentCardSkill{
		{ID: "review", Description: "Review a contract."}, {ID: "deploy", Description: "Deploy the partner's service."}}})
	if err != nil {
		t.Fatal(err)
	}
	f.sql(t, `INSERT INTO deployments (id, app_id, status, rootfs_key, image_digest) VALUES ($1, $2, 'live', 'k', 'sha256:test')`, partnerDeploy, partnerApp)
	if err := f.store.SaveAgentCard(t.Context(), partnerAccount, partnerApp, partnerDeploy, card); err != nil {
		t.Fatal(err)
	}
	return f, org
}

func (f *eventFixture) partnerCall(t *testing.T, thread, op, call string, args any) string {
	t.Helper()
	caller := keyCaller(partnerAccount)
	caller.AppID = partnerApp
	token, code := f.issueAs(t, caller, api.CreateAgentCallbackRequest{EndpointID: partnerEndpoint, ThreadID: thread})
	if code != 201 {
		t.Fatalf("partner grant: %d", code)
	}
	inv := invocation(token, thread, call, args)
	inv["operation"] = "gregale_" + op
	if code = f.invokeAs(t, inv, &caller); code != 200 {
		t.Fatalf("%s: %d", op, code)
	}
	return resultText(t, f.inbox.messages[len(f.inbox.messages)-1])
}

func decide(t *testing.T, serve func(http.ResponseWriter, *http.Request), id string) int {
	t.Helper()
	req := httptest.NewRequest("POST", "/", nil)
	req.SetPathValue("id", id)
	w := httptest.NewRecorder()
	serve(w, req)
	return w.Code
}

func TestCrossAccountHandoffs(t *testing.T) {
	f, org := newCrossAccountFixture(t)
	ctx := t.Context()
	review := map[string]any{"agent": "partner", "task": "Review the NDA", "skill": "review"}
	if text := f.call(t, "worker", "handoff", "unlisted", review); strings.Contains(text, `"handoff_id"`) {
		t.Fatalf("handed off to an unlisted agent: %s", text)
	}
	listing, err := f.store.CreateListing(ctx, agentstore.ListingIn{AccountID: partnerAccount, App: "partner", Skills: []string{"review"},
		Accounts: []string{callbackAccount}, MaxConcurrent: 2, ManualAccept: true})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := f.store.CreateListing(ctx, agentstore.ListingIn{AccountID: callbackAccount, App: "partner", Public: true, MaxConcurrent: 1}); err == nil {
		t.Fatal("listed another account's app")
	}
	if text := f.call(t, "worker", "handoff", "no-allowance", review); strings.Contains(text, `"handoff_id"`) {
		t.Fatalf("handed off without an allowance: %s", text)
	}
	if _, err := f.store.CreateAllowance(ctx, partnerAccount, org, "partner", agentstore.ApprovalFirst, "", 0); err == nil {
		t.Fatal("an account the listing does not name allowed it")
	}
	allowance, err := f.store.CreateAllowance(ctx, callbackAccount, org, "partner", agentstore.ApprovalFirst, "", 0)
	if err != nil {
		t.Fatal(err)
	}

	// The directory shows only the listed skills and marks the other account.
	found := f.call(t, "worker", "find_agent", "find", map[string]any{"query": "contract"})
	if !strings.Contains(found, `"agent":"partner"`) || !strings.Contains(found, `"other_account":true`) || strings.Contains(found, `"deploy"`) {
		t.Fatalf("directory: %s", found)
	}
	if text := f.call(t, "worker", "handoff", "unlisted-skill", map[string]any{"agent": "partner", "task": "x", "skill": "deploy"}); !strings.Contains(text, "skill") || strings.Contains(text, `"state"`) {
		t.Fatalf("an unlisted skill: %s", text)
	}

	// First offer: the organization approves, then the receiving account accepts.
	hid := handoffID(t, f.call(t, "worker", "handoff", "first", review), "pending")
	if text := f.call(t, "worker", "get_handoff", "held", map[string]string{"handoff_id": hid}); !strings.Contains(text, `"other_account":true`) || !strings.Contains(text, `"awaiting_approval":["caller","receiver"]`) {
		t.Fatalf("held: %s", text)
	}
	f.deliverHandoff(t, 0)
	callerScope := agentstore.HoldScope{Hold: agentstore.HoldCaller, OrgID: org}
	receiverScope := agentstore.HoldScope{Hold: agentstore.HoldReceiver, RecipientAccount: partnerAccount}
	if held, err := f.store.HeldHandoffs(ctx, callerScope, f.now); err != nil || len(held) != 1 || held[0].ID != hid {
		t.Fatalf("approvals: %v %v", held, err)
	}
	if held, err := f.store.HeldHandoffs(ctx, receiverScope, f.now); err != nil || len(held) != 0 {
		t.Fatalf("the receiver saw an offer before the caller approved it: %v %v", held, err)
	}
	if _, err := f.store.ReleaseHold(ctx, receiverScope, hid, f.now); err == nil {
		t.Fatal("the receiver accepted before the caller approved")
	}
	if _, err := f.store.RefuseHold(ctx, receiverScope, hid, f.now); err == nil {
		t.Fatal("the receiver declined before the caller approved")
	}
	if code := decide(t, func(w http.ResponseWriter, r *http.Request) {
		f.h.ApproveHandoff(w, r, state.Account{ID: callbackAccount}, org)
	}, hid); code != http.StatusOK {
		t.Fatalf("approve: %d", code)
	}
	held, err := f.store.HeldHandoffs(ctx, receiverScope, f.now)
	if err != nil || len(held) != 1 || held[0].ID != hid {
		t.Fatalf("offers: %v %v", held, err)
	}
	f.deliverHandoff(t, 0)
	if code := decide(t, func(w http.ResponseWriter, r *http.Request) {
		f.h.AcceptListingOffer(w, r, state.Account{ID: partnerAccount})
	}, hid); code != http.StatusOK {
		t.Fatalf("accept: %d", code)
	}
	f.deliverHandoff(t, 1)
	thread := "handoff-" + hid
	link := map[string]string{"handoff_id": hid}
	accepted := f.partnerCall(t, thread, "accept_handoff", "accept", link)
	handoffID(t, accepted, "accepted")
	if !strings.Contains(accepted, `"other_account":true`) {
		t.Fatalf("receiver view: %s", accepted)
	}
	f.deliverHandoff(t, 1)
	completed := f.partnerCall(t, thread, "complete_handoff", "done", map[string]any{"handoff_id": hid, "result": "Two clauses need changes."})
	handoffID(t, completed, "completed")
	if text := f.call(t, "worker", "get_handoff", "result", link); !strings.Contains(text, "Two clauses") {
		t.Fatalf("the sender cannot read the result: %s", text)
	}
	f.deliverHandoff(t, 1)

	// The allowance was approved once: later offers wait only for the receiver.
	hid = handoffID(t, f.call(t, "worker", "handoff", "second", review), "pending")
	if text := f.call(t, "worker", "get_handoff", "held-2", map[string]string{"handoff_id": hid}); !strings.Contains(text, `"awaiting_approval":["receiver"]`) {
		t.Fatalf("second offer: %s", text)
	}
	if code := decide(t, func(w http.ResponseWriter, r *http.Request) {
		f.h.DeclineListingOffer(w, r, state.Account{ID: partnerAccount})
	}, hid); code != http.StatusOK {
		t.Fatalf("decline: %d", code)
	}
	if text := f.call(t, "worker", "get_handoff", "declined", map[string]string{"handoff_id": hid}); !strings.Contains(text, `"state":"declined"`) || !strings.Contains(text, "receiving account declined") {
		t.Fatalf("declined: %s", text)
	}
	f.deliverHandoff(t, 1)

	// max_concurrent counts open offers from the calling account.
	h1 := handoffID(t, f.call(t, "worker", "handoff", "c1", review), "pending")
	handoffID(t, f.call(t, "worker", "handoff", "c2", review), "pending")
	if text := f.call(t, "worker", "handoff", "c3", review); !strings.Contains(text, "max_concurrent") {
		t.Fatalf("over the listing's limit: %s", text)
	}

	// Revoking the listing cancels open offers; the receiver loses access.
	if _, err := f.store.RevokeListing(ctx, partnerAccount, listing.ID, f.now); err != nil {
		t.Fatal(err)
	}
	if text := f.call(t, "worker", "get_handoff", "revoked", map[string]string{"handoff_id": h1}); !strings.Contains(text, `"state":"cancelled"`) {
		t.Fatalf("after revoke: %s", text)
	}
	if text := f.partnerCall(t, "handoff-"+h1, "get_handoff", "gone", map[string]string{"handoff_id": h1}); !strings.HasPrefix(text, "No such handoff") {
		t.Fatalf("receiver after revoke: %s", text)
	}
	if text := f.call(t, "worker", "handoff", "after-revoke", review); strings.Contains(text, `"handoff_id"`) {
		t.Fatalf("handed off after revoke: %s", text)
	}
	if _, err := f.store.RevokeAllowance(ctx, org, allowance.ID, f.now); err != nil {
		t.Fatal(err)
	}

	// With the flag off the calling account cannot reach other accounts.
	f.h.CrossAccountReleased = nil
	if _, err := f.store.CreateListing(ctx, agentstore.ListingIn{AccountID: partnerAccount, App: "partner", Public: true, MaxConcurrent: 1}); err != nil {
		t.Fatal(err)
	}
	if _, err := f.store.CreateAllowance(ctx, callbackAccount, org, "partner", agentstore.ApprovalNever, "", 0); err != nil {
		t.Fatal(err)
	}
	if text := f.call(t, "worker", "handoff", "flag-off", review); strings.Contains(text, `"handoff_id"`) {
		t.Fatalf("handed off with the flag off: %s", text)
	}
}

const (
	partnerTwoApp      = "88888888-8888-4888-8888-888888888889"
	partnerTwoEndpoint = "77777777-0000-4777-8777-777777777778"
)

// ADR-20261218143724 slice 3b: the receiving thread joins the mission as an
// outside member with an opaque reference and access to shared topics only.
func TestCrossAccountMissionMember(t *testing.T) {
	f, org := newCrossAccountFixture(t)
	ctx := t.Context()
	f.h.MissionsReleased = func(context.Context, state.Account, string) bool { return true }
	f.h.MissionChannelReleased = func(context.Context, state.Account, string) bool { return true }
	f.sql(t, `UPDATE apps SET org_id = $1 WHERE id = $2`, org, otherEventApp)
	f.inbox.endpoints[partnerTwoEndpoint] = state.ManagedRealtimeEndpoint{ID: partnerTwoEndpoint, AccountID: partnerAccount, AppID: partnerTwoApp}
	f.sql(t, `INSERT INTO apps(id, account_id, slug, ram_mb, max_concurrency, idle_timeout_s) VALUES ($1,$2,'partner-two',512,1,60)`, partnerTwoApp, partnerAccount)
	f.sql(t, `INSERT INTO managed_realtime_endpoints(id,account_id,app_id,slug,callback_url,callback_auth_token_sealed)
	 VALUES ($1,$2,$3,'handoffs','https://example.test/partner-two','test')`, partnerTwoEndpoint, partnerAccount, partnerTwoApp)
	f.sql(t, `INSERT INTO managed_realtime_consumer_groups(endpoint_id,channel,name,assigned_sequence,lease_seconds,max_attempts,ordering_metadata_key)
	 VALUES ($1,'agent-inbox','slices',0,120,5,'thread_id')`, partnerTwoEndpoint)
	if _, err := f.store.CreateListing(ctx, agentstore.ListingIn{AccountID: partnerAccount, App: "partner", Accounts: []string{callbackAccount}, MaxConcurrent: 4}); err != nil {
		t.Fatal(err)
	}
	allowance, err := f.store.CreateAllowance(ctx, callbackAccount, org, "partner", agentstore.ApprovalNever, "", 0)
	if err != nil {
		t.Fatal(err)
	}
	shared := map[string]any{"agent": "partner", "task": "Review the NDA", "share_topics": []string{"shared"}}
	if text := f.call(t, "worker", "handoff", "no-mission", shared); !strings.Contains(text, "share_topics only works") {
		t.Fatalf("share_topics outside a mission: %s", text)
	}
	mission(t, f.call(t, "root", "start_mission", "start", map[string]any{"title": "Contract audit", "budget_cents": 500}), "open")
	if text := f.call(t, "root", "handoff", "same-account", map[string]any{"agent": "other-app", "task": "x", "share_topics": []string{"shared"}}); !strings.Contains(text, "share_topics only works") {
		t.Fatalf("share_topics inside the account: %s", text)
	}
	f.call(t, "root", "mission_post", "org", map[string]any{"topic": "private", "body": "internal note"})
	if text := f.call(t, "root", "handoff", "org-topic", map[string]any{"agent": "partner", "task": "x", "share_topics": []string{"private"}}); !strings.Contains(text, "different audience") {
		t.Fatalf("shared an organization topic: %s", text)
	}
	hid := handoffID(t, f.call(t, "root", "handoff", "send", shared), "pending")
	member := "handoff-" + hid
	f.call(t, "root", "mission_post", "p1", map[string]any{"topic": "shared", "body": "clause 4 is the question"})
	f.deliverHandoff(t, 1)
	if accepted := f.partnerCall(t, member, "accept_handoff", "accept", map[string]string{"handoff_id": hid}); !strings.Contains(accepted, `"share_topics":["shared"]`) {
		t.Fatalf("receiver does not see its topics: %s", accepted)
	}
	f.deliverHandoff(t, 1)

	view := f.partnerCall(t, member, "get_mission", "view", map[string]any{})
	if !strings.Contains(view, `"mission_ref":"`) || !strings.Contains(view, `"outside":true`) || !strings.Contains(view, `"depth":1`) ||
		strings.Contains(view, "mission_id") || strings.Contains(view, "Contract audit") || strings.Contains(view, "budget") {
		t.Fatalf("outside view: %s", view)
	}
	if text := f.partnerCall(t, member, "get_mission_timeline", "timeline", map[string]any{}); !strings.Contains(text, "only the thread that started") {
		t.Fatalf("outside timeline: %s", text)
	}
	all := f.partnerCall(t, member, "mission_read", "all", map[string]any{})
	if !strings.Contains(all, "clause 4") || strings.Contains(all, "internal note") || strings.Contains(all, "my-api") || strings.Contains(all, `"thread_id"`) {
		t.Fatalf("outside read: %s", all)
	}
	for op, args := range map[string]map[string]any{
		"mission_read":      {"topic": "private"},
		"mission_post":      {"topic": "private", "body": "x"},
		"mission_subscribe": {"topic": "private"},
	} {
		if text := f.partnerCall(t, member, op, "private-"+op, args); !strings.Contains(text, "only the mission topics") {
			t.Fatalf("%s on an unshared topic: %s", op, text)
		}
	}
	if text := f.partnerCall(t, member, "mission_post", "reply", map[string]any{"topic": "shared", "body": "clause 4 is fine"}); !strings.Contains(text, `"seq":`) || strings.Contains(text, "partner") {
		t.Fatalf("outside post: %s", text)
	}
	if text := f.call(t, "root", "mission_read", "owner-read", map[string]any{"topic": "shared"}); !strings.Contains(text, `"app":"partner"`) {
		t.Fatalf("the owner's members see who posted: %s", text)
	}
	if text := f.partnerCall(t, member, "mission_subscribe", "sub", map[string]any{"topic": "shared"}); !strings.Contains(text, `"subscribed":true`) {
		t.Fatalf("subscribe: %s", text)
	}
	f.call(t, "root", "mission_post", "p2", map[string]any{"topic": "shared", "body": "thanks"})
	if _, err := f.h.DeliverHandoffs(ctx); err != nil {
		t.Fatal(err)
	}
	if got := f.wakeups(t, member, "sub"); len(got) != 1 {
		t.Fatalf("outside wake-ups: %v", got)
	}

	// The receiver's own handoff joins as an outside member: it counts
	// toward the mission's limits but stays off the owner's timeline.
	if text := f.partnerCall(t, member, "handoff", "sub-topics", map[string]any{"agent": "partner-two", "task": "x", "share_topics": []string{"shared"}}); !strings.Contains(text, "share_topics only works") {
		t.Fatalf("an outside member shared topics: %s", text)
	}
	sub := handoffID(t, f.partnerCall(t, member, "handoff", "sub-handoff", map[string]any{"agent": "partner-two", "task": "Check clause 4"}), "pending")
	f.deliverHandoff(t, 1)
	partnerTwo := keyCaller(partnerAccount)
	partnerTwo.AppID = partnerTwoApp
	token, code := f.issueAs(t, partnerTwo, api.CreateAgentCallbackRequest{EndpointID: partnerTwoEndpoint, ThreadID: "handoff-" + sub})
	if code != 201 {
		t.Fatalf("partner-two grant: %d", code)
	}
	inv := invocation(token, "handoff-"+sub, "deep-view", map[string]any{})
	inv["operation"] = "gregale_get_mission"
	if code := f.invokeAs(t, inv, &partnerTwo); code != 200 {
		t.Fatalf("partner-two get_mission: %d", code)
	}
	if deep := resultText(t, f.inbox.messages[len(f.inbox.messages)-1]); !strings.Contains(deep, `"outside":true`) || !strings.Contains(deep, `"depth":2`) {
		t.Fatalf("partner-two view: %s", deep)
	}
	kinds := f.timeline(t, "root")
	if strings.Join(kinds, ",") != "started,handoff_offered:other_account,handoff_accepted" {
		t.Fatalf("owner timeline: %v", kinds)
	}
	var count struct {
		Handoffs    int `json:"handoffs"`
		LiveThreads int `json:"live_threads"`
	}
	if text := f.call(t, "root", "get_mission", "counts", map[string]any{}); json.Unmarshal([]byte(text), &count) != nil || count.Handoffs != 2 || count.LiveThreads != 3 {
		t.Fatalf("hidden work not counted: %s", text)
	}

	// Revoking the allowance cancels the handoff and ends topic access.
	if _, err := f.store.RevokeAllowance(ctx, org, allowance.ID, f.now); err != nil {
		t.Fatal(err)
	}
	if text := f.call(t, "root", "get_handoff", "revoked", map[string]string{"handoff_id": hid}); !strings.Contains(text, `"state":"cancelled"`) {
		t.Fatalf("after revoke: %s", text)
	}
	if text := f.partnerCall(t, member, "mission_read", "after-revoke", map[string]any{"topic": "shared"}); !strings.Contains(text, "only the mission topics") {
		t.Fatalf("read after revoke: %s", text)
	}
	f.call(t, "root", "mission_post", "p3", map[string]any{"topic": "shared", "body": "anyone?"})
	if _, err := f.h.DeliverHandoffs(ctx); err != nil {
		t.Fatal(err)
	}
	if got := f.wakeups(t, member, "sub"); len(got) != 1 {
		t.Fatalf("woken after revoke: %v", got)
	}
}

// ADR-20261218143724 slice 3c: a paid card skill is priced at offer,
// reserved against the allowance's monthly limit and the mission budget
// while open, and charged to the calling organization once completed.
func TestCrossAccountPaidSkills(t *testing.T) {
	f, org := newCrossAccountFixture(t)
	ctx := t.Context()
	f.h.MissionsReleased = func(context.Context, state.Account, string) bool { return true }
	deliver := func() {
		t.Helper()
		if _, err := f.h.DeliverHandoffs(ctx); err != nil {
			t.Fatal(err)
		}
	}
	card, err := agentcard.Validate(api.AgentCard{Name: "Partner reviewer", Description: "Reviews contracts for another company.", Skills: []api.AgentCardSkill{
		{ID: "review", Description: "Review a contract.", PriceCents: 500}, {ID: "summary", Description: "Summarize a contract."}}})
	if err != nil {
		t.Fatal(err)
	}
	if err := f.store.SaveAgentCard(ctx, partnerAccount, partnerApp, partnerDeploy, card); err != nil {
		t.Fatal(err)
	}
	if _, err := f.store.CreateListing(ctx, agentstore.ListingIn{AccountID: partnerAccount, App: "partner", Accounts: []string{callbackAccount}, MaxConcurrent: 8}); err != nil {
		t.Fatal(err)
	}
	allowance, err := f.store.CreateAllowance(ctx, callbackAccount, org, "partner", agentstore.ApprovalNever, "", 0)
	if err != nil {
		t.Fatal(err)
	}
	var consumers int
	if err := f.pool.QueryRow(ctx, `SELECT count(*) FROM api_consumers WHERE app_id = $1 AND external_ref = 'gregale-org:' || $2`, partnerApp, org).Scan(&consumers); err != nil || consumers != 1 {
		t.Fatalf("the allowance did not make the organization a consumer: %d %v", consumers, err)
	}
	review := map[string]any{"agent": "partner", "task": "Review the NDA", "skill": "review"}
	if text := f.call(t, "worker", "handoff", "no-skill", map[string]any{"agent": "partner", "task": "x"}); !strings.Contains(text, "name the skill") {
		t.Fatalf("a paid agent without a skill: %s", text)
	}
	if text := f.call(t, "worker", "handoff", "free-only", review); !strings.Contains(text, "only covers free skills") {
		t.Fatalf("a paid skill under a free-only allowance: %s", text)
	}
	if text := f.call(t, "worker", "handoff", "free", map[string]any{"agent": "partner", "task": "x", "skill": "summary"}); strings.Contains(text, "price_cents") {
		t.Fatalf("a free skill: %s", text)
	} else {
		handoffID(t, text, "pending")
	}
	limit := int64(700)
	if _, err := f.store.UpdateAllowance(ctx, org, allowance.ID, agentstore.AllowanceUpdate{MonthlyLimitCents: &limit}, f.now); err != nil {
		t.Fatal(err)
	}
	paid := f.call(t, "worker", "handoff", "paid", review)
	hid := handoffID(t, paid, "pending")
	if !strings.Contains(paid, `"price_cents":500`) {
		t.Fatalf("paid offer: %s", paid)
	}
	if text := f.call(t, "worker", "handoff", "over-limit", review); !strings.Contains(text, "500 of the allowance's 700") {
		t.Fatalf("over the monthly limit: %s", text)
	}

	// A declined offer releases its reservation; nothing is charged.
	deliver()
	thread := "handoff-" + hid
	f.partnerCall(t, thread, "decline_handoff", "decline", map[string]any{"handoff_id": hid, "reason": "busy"})
	deliver()
	hid = handoffID(t, f.call(t, "worker", "handoff", "again", review), "pending")
	deliver()
	thread = "handoff-" + hid
	handoffID(t, f.partnerCall(t, thread, "accept_handoff", "accept", map[string]string{"handoff_id": hid}), "accepted")
	deliver()
	handoffID(t, f.partnerCall(t, thread, "complete_handoff", "done", map[string]any{"handoff_id": hid, "result": "Fine."}), "completed")
	deliver()

	var charged int64
	var consumer string
	if err := f.pool.QueryRow(ctx, `SELECT price_cents, consumer_id::text FROM agent_task_charges WHERE handoff_id = $1`, hid).Scan(&charged, &consumer); err != nil || charged != 500 {
		t.Fatalf("charge: %d %v", charged, err)
	}
	var count int
	if err := f.pool.QueryRow(ctx, `SELECT count(*) FROM agent_task_charges`).Scan(&count); err != nil || count != 1 {
		t.Fatalf("charges: %d %v", count, err)
	}
	rows, err := f.store.Allowances(ctx, org, f.now)
	if err != nil || len(rows) != 1 || rows[0].SpentCents != 500 || rows[0].MonthlyLimitCents != 700 {
		t.Fatalf("allowance spend: %+v %v", rows, err)
	}

	// The charge is a fixed-price line on the consumer's statement.
	pg := state.NewPgStore(f.pool)
	start := time.Date(f.now.Year(), f.now.Month(), 1, 0, 0, 0, 0, time.UTC)
	end := start.AddDate(0, 1, 0)
	tasks, err := pg.ListAPIConsumerAgentTaskCharges(ctx, partnerAccount, partnerApp, consumer, start, end, nil)
	if err != nil || len(tasks) != 1 || tasks[0].HandoffID != hid || tasks[0].Skill != "review" || tasks[0].AmountMillicents != 500*api.MillicentsPerCent {
		t.Fatalf("statement tasks: %+v %v", tasks, err)
	}
	if left, err := pg.ListAPIConsumerAgentTaskCharges(ctx, partnerAccount, partnerApp, consumer, start, end, []string{hid}); err != nil || len(left) != 0 {
		t.Fatalf("a billed charge is listed again: %+v %v", left, err)
	}
	statement, created, err := pg.CreateAPIConsumerUsageStatement(ctx, state.APIConsumerUsageStatementInput{AccountID: partnerAccount, AppID: partnerApp,
		ConsumerID: consumer, PeriodStart: start, PeriodEnd: end, Revision: 1, Currency: "USD", AmountMillicents: 500 * api.MillicentsPerCent,
		Priced: true, AgentTasks: tasks, AsOf: f.now.UTC()})
	if err != nil || !created || len(statement.AgentTasks) != 1 || statement.AgentTasks[0].HandoffID != hid {
		t.Fatalf("statement: %+v %v", statement, err)
	}
	if _, _, err := pg.CreateAPIConsumerUsageStatement(ctx, state.APIConsumerUsageStatementInput{AccountID: partnerAccount, AppID: partnerApp,
		ConsumerID: consumer, PeriodStart: start, PeriodEnd: end, Revision: 2, PriorStatus: state.APIConsumerUsageStatementDraft, Currency: "EUR",
		AmountMillicents: 500 * api.MillicentsPerCent, Priced: true, AgentTasks: tasks, AsOf: f.now.UTC()}); err == nil || !strings.Contains(err.Error(), "USD") {
		t.Fatalf("agent tasks in a EUR statement: %v", err)
	}

	// In a mission, open and charged prices count against the budget.
	limit = 5000
	if _, err := f.store.UpdateAllowance(ctx, org, allowance.ID, agentstore.AllowanceUpdate{MonthlyLimitCents: &limit}, f.now); err != nil {
		t.Fatal(err)
	}
	mission(t, f.call(t, "root", "start_mission", "start", map[string]any{"title": "Audit", "budget_cents": 800}), "open")
	handoffID(t, f.call(t, "root", "handoff", "m1", review), "pending")
	// Over the budget the call waits for a person (slice 1d).
	f.call(t, "root", "handoff", "m2", review)
	if text := f.resultFor(t, "m2"); text != "" {
		t.Fatalf("a paid handoff over the mission budget was answered, want it parked: %s", text)
	}
	if text := f.call(t, "root", "get_mission", "view", map[string]any{}); !strings.Contains(text, `"spent_cents":500`) {
		t.Fatalf("mission spend omits the reserved price: %s", text)
	}
}
