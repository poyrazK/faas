package agents_test

// ADR-20261218143724 slice 3a, against migrated Postgres: listings,
// allowances, approval holds and handoffs to an agent in another account.
import (
	"context"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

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
	if _, err := f.store.CreateAllowance(ctx, partnerAccount, org, "partner", agentstore.ApprovalFirst, ""); err == nil {
		t.Fatal("an account the listing does not name allowed it")
	}
	allowance, err := f.store.CreateAllowance(ctx, callbackAccount, org, "partner", agentstore.ApprovalFirst, "")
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
	if text := f.call(t, "worker", "handoff", "files", map[string]any{"agent": "partner", "task": "x", "skill": "review", "required_artifacts": []string{"report"}}); strings.Contains(text, `"state"`) {
		t.Fatalf("required files across accounts: %s", text)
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
	if _, err := f.store.CreateAllowance(ctx, callbackAccount, org, "partner", agentstore.ApprovalNever, ""); err != nil {
		t.Fatal(err)
	}
	if text := f.call(t, "worker", "handoff", "flag-off", review); strings.Contains(text, `"handoff_id"`) {
		t.Fatalf("handed off with the flag off: %s", text)
	}
}
