package agents_test

import (
	"context"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"testing"

	"github.com/onebox-faas/faas/pkg/agentinbox"
	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/apid/agents"
	"github.com/onebox-faas/faas/pkg/state"
)

func TestAgentInboxDeliveryAfterLostAck(t *testing.T) {
	f, pg := newAgentQueueFixture(t)
	f.h.Inbox, f.h.RunCallbacks = pg, f.store
	createInboxAgent(t, f)
	if code := f.invokeAs(t, inboxRunRequest(t, f, "retry"), &f.caller); code != 200 {
		t.Fatal(code)
	}
	f.sql(t, "UPDATE agent_runs SET state='succeeded', finished_at=now()")
	deliver := func() {
		t.Helper()
		if n, err := f.h.DeliverRunCallbacks(t.Context()); n != 1 || err != nil {
			t.Fatalf("delivery: %d %v", n, err)
		}
		assertInboxCount(t, f, "SELECT count(*) FROM agent_run_callbacks WHERE delivered_at IS NOT NULL", 1)
		assertInboxCount(t, f, "SELECT count(*) FROM agent_inbox_calls WHERE answered_at IS NOT NULL", 1)
		assertInboxCount(t, f, "SELECT count(*) FROM agent_inbox_payloads", 1)
	}
	deliver()
	// The first append committed, but the worker crashed before marking
	// the callback delivered. The next worker runs after history eviction.
	f.sql(t, "UPDATE agent_run_callbacks SET delivered_at=NULL")
	f.sql(t, "DELETE FROM managed_realtime_channel_messages WHERE endpoint_id=$1", eventEndpoint)
	deliver()
	assertInboxCount(t, f, "SELECT count(*) FROM managed_realtime_channel_messages", 0)
}

func TestAgentInboxCanonicalRetry(t *testing.T) {
	f, pg := newAgentQueueFixture(t)
	f.h.Inbox = pg
	token, code := f.issueAs(t, f.caller, api.CreateAgentCallbackRequest{EndpointID: eventEndpoint, ThreadID: "work"})
	if code != 201 {
		t.Fatal(code)
	}
	invoke := func(args string, want int) {
		t.Helper()
		req := invocation(token, "work", "first", json.RawMessage(args))
		req["operation"] = "gregale_remember"
		if code := f.invokeAs(t, req, &f.caller); code != want {
			t.Fatalf("%s: got %d want %d", args, code, want)
		}
	}
	const first = `{"value":{"z":[1,2],"n":9007199254740993},"key":"alpha"}`
	invoke(first, 200)
	invoke(`{"key":"alpha","value":{"n":9007199254740993,"z":[1,2]}}`, 200)
	invoke(`{"key":"alpha","value":{"n":9007199254740992,"z":[1,2]}}`, 409)
	invoke(`{"key":"alpha","value":{"n":9007199254740993,"z":[2,1]}}`, 409)
	// Preserve retries created before the digest was canonicalized, without
	// accepting any changed argument in place of that original invocation.
	raw, err := json.Marshal([]any{"gregale_remember", "first", nil, json.RawMessage(first)})
	if err != nil {
		t.Fatal(err)
	}
	f.sql(t, "UPDATE agent_inbox_calls SET request_digest=$1 WHERE tool_call_id='first'", fmt.Sprintf("%x", sha256.Sum256(raw)))
	invoke(first, 200)
	invoke(`{"key":"alpha","value":"changed"}`, 409)
	assertInboxCount(t, f, "SELECT count(*) FROM agent_memories", 1)
	assertInboxCount(t, f, "SELECT count(*) FROM managed_realtime_channel_messages", 1)
}

func TestAgentInboxInvalidIDsLeaveNoReservation(t *testing.T) {
	f, pg := newAgentQueueFixture(t)
	f.h.Inbox = pg
	token, code := f.issueAs(t, f.caller, api.CreateAgentCallbackRequest{EndpointID: eventEndpoint, ThreadID: "work"})
	if code != 201 {
		t.Fatal(code)
	}
	req := invocation(token, "work", "correctable", map[string]string{"key": "beta", "value": "test"})
	req["operation"] = "gregale_remember"
	for _, id := range []string{strings.Repeat("x", 513), "invalid\x00provider"} {
		req["call_id"] = id
		if code := f.invokeAs(t, req, &f.caller); code != 400 {
			t.Fatalf("invalid provider ID: %d", code)
		}
	}
	assertInboxCount(t, f, "SELECT count(*) FROM agent_inbox_calls", 0)
	assertInboxCount(t, f, "SELECT count(*) FROM agent_memories", 0)
	req["call_id"] = "short"
	if code := f.invokeAs(t, req, &f.caller); code != 200 {
		t.Fatalf("corrected call: %d", code)
	}
	assertInboxCount(t, f, "SELECT count(*) FROM agent_memories", 1)
}

func TestAgentInboxSleepRechecksIssuer(t *testing.T) {
	f, pg := newAgentQueueFixture(t)
	f.h.Inbox, f.h.Sleeps = pg, pg
	access := &fakeCallbackAccess{member: true, revision: 4, status: state.AccountActive}
	f.h.Access = access
	f.caller.Issuer = func(state.ManagedRealtimeEndpoint) (agents.CallbackIssuer, *api.Problem) {
		return agents.CallbackIssuer{OrgID: "org", AccountID: "issuer", Revision: access.revision}, nil
	}
	token, code := f.issueAs(t, f.caller, api.CreateAgentCallbackRequest{EndpointID: eventEndpoint, ThreadID: "wake"})
	if code != 201 {
		t.Fatal(code)
	}
	id := strings.Repeat("wake:", 20)
	req := invocation(token, "wake", id, map[string]any{"seconds": 180})
	if code := f.invoke(t, req); code != 200 {
		t.Fatal(code)
	}
	row := makeScheduleDue(t, f, pg, agentinbox.SleepID("wake", id))
	ctx := t.Context()
	enabled := f.h.AgentsEnabled
	outage := errors.New("temporary lookup failure")
	f.h.AgentsEnabled = func(context.Context, string) (bool, error) { return false, outage }
	if _, err := f.h.AuthorizeAgentSleep(ctx, row); !errors.Is(err, outage) {
		t.Fatalf("lookup error: %v", err)
	}
	f.h.AgentsEnabled = enabled
	if _, err := f.h.AuthorizeAgentSleep(ctx, row); err != nil {
		t.Fatalf("live wake: %v", err)
	}
	access.revision++
	if _, err := f.h.AuthorizeAgentSleep(ctx, row); !errors.Is(err, state.ErrNotFound) {
		t.Fatalf("issuer revision: %v", err)
	}
	access.member = false
	if _, err := f.h.AuthorizeAgentSleep(ctx, row); !errors.Is(err, state.ErrNotFound) {
		t.Fatalf("removed issuer: %v", err)
	}
	if _, err := pg.PublishManagedRealtimeSchedule(ctx, row); !errors.Is(err, state.ErrConflict) {
		t.Fatalf("unchecked wake: %v", err)
	}
	assertInboxCount(t, f, "SELECT count(*) FROM managed_realtime_channel_messages", 0)
	assertInboxCount(t, f, "SELECT count(*) FROM agent_inbox_calls WHERE answered_at IS NULL", 1)
}
