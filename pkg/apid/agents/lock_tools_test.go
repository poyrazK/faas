package agents_test

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"net/http/httptest"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/onebox-faas/faas/pkg/api"
	agentstore "github.com/onebox-faas/faas/pkg/state/agents"
)

func lockResult(t *testing.T, raw, want string) agentstore.LockStatus {
	t.Helper()
	var status agentstore.LockStatus
	if err := json.Unmarshal([]byte(raw), &status); err != nil || status.State != want {
		t.Fatalf("want %s, got %s: %v", want, raw, err)
	}
	return status
}

func (f *eventFixture) lockPass(t *testing.T, want int) {
	t.Helper()
	if n, err := f.h.DeliverLocks(t.Context()); err != nil || n != want {
		t.Fatalf("lock deliveries %d want %d: %v", n, want, err)
	}
}

func (f *eventFixture) lockEvent(t *testing.T, endpoint, thread, call, want string) agentstore.LockStatus {
	t.Helper()
	for i := len(f.inbox.messages) - 1; i >= 0; i-- {
		m := f.inbox.messages[i]
		if m.EndpointID != endpoint || m.Metadata["thread_id"] != thread || m.Metadata["kind"] != "event" {
			continue
		}
		var event struct {
			Type, Text string
			Call       string `json:"tool_call_id"`
			Group      string `json:"group_id"`
		}
		if json.Unmarshal(m.Data, &event) == nil && event.Type == "subscription_event" && event.Call == call && event.Group == thread {
			return lockResult(t, event.Text, want)
		}
	}
	t.Fatalf("no %s event for %s/%s", want, thread, call)
	return agentstore.LockStatus{}
}

func TestAgentLockLifecycle(t *testing.T) {
	f := newHandoffFixture(t)
	w := httptest.NewRecorder()
	f.h.Toolset(w, httptest.NewRequest("GET", "/", nil))
	for _, name := range []string{"acquire_lock", "get_lock", "renew_lock", "release_lock"} {
		if !strings.Contains(w.Body.String(), `"name":"gregale_`+name+`"`) {
			t.Fatal(name)
		}
	}
	args := map[string]string{"resource": "staging", "ttl": "15m"}
	token, _ := f.issue(t, callbackAccount, api.CreateAgentCallbackRequest{EndpointID: eventEndpoint, ThreadID: "deploy"})
	inv := invocation(token, "deploy", "take", args)
	inv["operation"] = "gregale_acquire_lock"
	if code := f.invoke(t, inv); code != 401 {
		t.Fatalf("callback alone: %d", code)
	}
	first := f.call(t, "deploy", "acquire_lock", "take", args)
	a := lockResult(t, first, "held")
	if a.ID == "" || a.Fence == "" || !a.Mine || a.OwnerApp != "my-api" || a.ExpiresAt.Sub(a.GrantedAt) != 15*time.Minute || !bytes.Contains(f.inbox.messages[0].Data, []byte(`"subscription":true`)) {
		t.Fatal(first)
	}
	if first != f.call(t, "deploy", "acquire_lock", "take", args) || len(f.inbox.messages) != 1 {
		t.Fatal("acquire not idempotent")
	}
	ref := map[string]string{"lock_id": a.ID}
	for _, op := range []string{"renew_lock", "release_lock", "get_lock"} {
		if v := f.call(t, "other", op, op, ref); !strings.Contains(v, "No such lock") {
			t.Fatal(v)
		}
	}
	seen := lockResult(t, f.receiveHandoff(t, "qa", "get_lock", "check", map[string]string{"resource": "staging"}), "held")
	if seen.Mine || seen.Fence != "" || seen.ID != "" || seen.OwnerApp != a.OwnerApp {
		t.Fatal(seen)
	}
	nowait := map[string]string{"resource": "staging", "wait_for": "0s"}
	lockResult(t, f.call(t, "third", "acquire_lock", "check", nowait), "busy")
	lockResult(t, f.call(t, "deploy", "acquire_lock", "again", args), "busy")
	renew := map[string]string{"lock_id": a.ID, "ttl": "10m"}
	renewed := lockResult(t, f.call(t, "deploy", "renew_lock", "extend", renew), "held")
	if renewed.ExpiresAt.Sub(a.ExpiresAt) != 10*time.Minute || renewed.Fence != a.Fence {
		t.Fatal(renewed)
	}
	if f.call(t, "deploy", "renew_lock", "extend", renew) == "" {
		t.Fatal("renew retry")
	}
	if current := lockResult(t, f.call(t, "deploy", "get_lock", "read", ref), "held"); !current.ExpiresAt.Equal(renewed.ExpiresAt) {
		t.Fatal("renewed twice")
	}
	b := lockResult(t, f.receiveHandoff(t, "qa", "acquire_lock", "take", args), "waiting")
	c := lockResult(t, f.call(t, "third", "acquire_lock", "join", args), "waiting")
	if b.WaitUntil.IsZero() || b.Fence != "" || !b.ExpiresAt.IsZero() {
		t.Fatal(b)
	}
	f.lockPass(t, 0)
	lockResult(t, f.call(t, "deploy", "release_lock", "done", ref), "released")
	f.lockPass(t, 2)
	f.lockEvent(t, eventEndpoint, "deploy", "take", "released")
	next := f.lockEvent(t, receivingEndpoint, "qa", "take", "held")
	oldFence, _ := strconv.Atoi(a.Fence)
	nextFence, _ := strconv.Atoi(next.Fence)
	if next.ID != b.ID || nextFence <= oldFence || next.ExpiresAt.Sub(next.GrantedAt) != 15*time.Minute {
		t.Fatal(next)
	}
	n := len(f.inbox.messages)
	f.sql(t, "UPDATE agent_resource_locks SET next_attempt_at=now() WHERE id=$1", b.ID)
	f.lockPass(t, 1)
	if code := f.invokeAs(t, inv, &f.caller); code != 200 || len(f.inbox.messages) != n {
		t.Fatal("duplicated subscription receipt or grant")
	}
	if v := f.call(t, "deploy", "renew_lock", "stale", renew); !strings.Contains(v, "closed") {
		t.Fatal(v)
	}
	lockResult(t, f.call(t, "third", "get_lock", "read", map[string]string{"lock_id": c.ID}), "waiting")
	lockResult(t, f.receiveHandoff(t, "qa", "release_lock", "done", map[string]string{"lock_id": b.ID}), "released")
	f.lockPass(t, 2)
	if last := f.lockEvent(t, eventEndpoint, "third", "join", "held"); last.ID != c.ID {
		t.Fatal(last)
	}
	f.lockPass(t, 0)
}

func TestAgentLockExpiryTimeoutAndRevocation(t *testing.T) {
	f := newHandoffFixture(t)
	f.h.Revocations = f.store
	args := map[string]string{"resource": "test/db"}
	a := lockResult(t, f.call(t, "a", "acquire_lock", "a", args), "held")
	b := lockResult(t, f.call(t, "b", "acquire_lock", "b", args), "waiting")
	c := lockResult(t, f.call(t, "c", "acquire_lock", "c", args), "waiting")
	d := lockResult(t, f.receiveHandoff(t, "d", "acquire_lock", "d", args), "waiting")
	lockResult(t, f.call(t, "c", "release_lock", "withdraw", map[string]string{"lock_id": c.ID}), "cancelled")
	f.sql(t, `UPDATE agent_resource_locks SET created_at=now()-interval '2 hours',wait_until=now()-interval '1 hour' WHERE id=$1`, b.ID)
	f.sql(t, `UPDATE agent_resource_locks SET granted_at=now()-interval '1 hour',expires_at=now()-interval '1 second' WHERE id=$1`, a.ID)
	f.lockPass(t, 4)
	f.lockEvent(t, eventEndpoint, "a", "a", "expired")
	f.lockEvent(t, eventEndpoint, "b", "b", "timed_out")
	f.lockEvent(t, eventEndpoint, "c", "c", "cancelled")
	if held := f.lockEvent(t, receivingEndpoint, "d", "d", "held"); held.ID != d.ID {
		t.Fatal(held)
	}
	e := lockResult(t, f.call(t, "e", "acquire_lock", "e", args), "waiting")
	if _, err := f.store.RevokeCallbacks(t.Context(), callbackAccount, receivingEndpoint, "d"); err != nil {
		t.Fatal(err)
	}
	f.lockPass(t, 1)
	if held := f.lockEvent(t, eventEndpoint, "e", "e", "held"); held.ID != e.ID {
		t.Fatal(held)
	}
	f.sql(t, "UPDATE managed_realtime_endpoints SET enabled=false WHERE id=$1", eventEndpoint)
	f.lockPass(t, 0)
	lockResult(t, f.receiveHandoff(t, "new", "get_lock", "new", args), "free")
	f.sql(t, `UPDATE agent_resource_locks SET closed_at=now()-interval '25 hours' WHERE closed_at IS NOT NULL`)
	f.sql(t, `UPDATE agent_lock_calls SET created_at=now()-interval '4 days'`)
	f.lockPass(t, 0)
	var n int
	if err := f.pool.QueryRow(t.Context(), "SELECT (SELECT count(*) FROM agent_resource_locks)+(SELECT count(*) FROM agent_lock_calls)").Scan(&n); err != nil || n != 0 {
		t.Fatalf("stale records: %d %v", n, err)
	}
}

func TestAgentLockValidationAndRace(t *testing.T) {
	f := newHandoffFixture(t)
	for i, args := range []map[string]string{
		{"resource": ""}, {"resource": "with space"}, {"resource": "x", "ttl": "1ms"}, {"resource": "x", "ttl": "0s"},
		{"resource": "x", "ttl": "2h"}, {"resource": "x", "wait_for": "25h"}, {"resource": "x", "wait_for": "-1s"},
		{"resource": "x", "unknown": "yes"}, {"resource": strings.Repeat("x", 129)},
	} {
		if v := f.call(t, "validation", "acquire_lock", fmt.Sprint(i), args); !strings.Contains(v, "invalid") {
			t.Fatal(v)
		}
	}
	const contenders = 12
	type result struct {
		in  agentstore.LockRequest
		out agentstore.LockStatus
		err error
	}
	done := make(chan result, contenders)
	for i := range contenders {
		in := agentstore.LockRequest{Owner: agentstore.EventOwner{EndpointID: eventEndpoint, AccountID: callbackAccount, ThreadID: fmt.Sprintf("job-%d", i)},
			CallID: "claim", IssuedAt: f.now, Operation: agentstore.LockAcquire, Resource: "preview:123", TTL: 600, Wait: 0}
		go func() { out, err := f.store.ResourceLock(t.Context(), in); done <- result{in, out, err} }()
	}
	wins := 0
	var winner, loser result
	for range contenders {
		got := <-done
		if got.err != nil {
			t.Fatal(got.err)
		}
		switch got.out.State {
		case "held":
			winner = got
			wins++
		case "busy":
			loser = got
		default:
			t.Fatal(got.out)
		}
	}
	if wins != 1 {
		t.Fatalf("got %d concurrent winners", wins)
	}
	changed := winner.in
	changed.Resource = "other"
	if _, err := f.store.ResourceLock(t.Context(), changed); !errors.Is(err, agentstore.ErrLockConflict) {
		t.Fatal("changed replay", err)
	}
	other := winner.in
	other.Owner.AccountID = otherAccount
	if _, err := f.store.ResourceLock(t.Context(), other); !errors.Is(err, agentstore.ErrNotFound) {
		t.Fatal("other account", err)
	}
	release := winner.in
	release.Operation, release.ID, release.CallID, release.Resource = agentstore.LockRelease, winner.out.ID, "finish", ""
	if _, err := f.store.ResourceLock(t.Context(), release); err != nil {
		t.Fatal(err)
	}
	if repeated, err := f.store.ResourceLock(t.Context(), loser.in); err != nil || repeated.State != "busy" {
		t.Fatal("replayed busy request took ownership", err, repeated)
	}
}

func TestAgentLockReceiptOrderingAndStaleAck(t *testing.T) {
	f := newHandoffFixture(t)
	args := map[string]string{"resource": "shared"}
	a := lockResult(t, f.call(t, "a", "acquire_lock", "claim", args), "held")
	// The second acquire committed before the inbox confirmed its receipt.
	request := agentstore.LockRequest{Owner: agentstore.EventOwner{EndpointID: eventEndpoint, AccountID: callbackAccount, ThreadID: "b"},
		CallID: "claim", IssuedAt: f.now, Operation: agentstore.LockAcquire, Resource: "shared", TTL: 900, Wait: 3600}
	b, err := f.store.ResourceLock(t.Context(), request)
	if err != nil || b.State != "waiting" {
		t.Fatal(b, err)
	}
	c := lockResult(t, f.call(t, "c", "acquire_lock", "claim", args), "waiting")
	lockResult(t, f.call(t, "a", "release_lock", "finish", map[string]string{"lock_id": a.ID}), "released")
	f.lockPass(t, 1)
	f.lockPass(t, 0)
	if got := lockResult(t, f.call(t, "b", "acquire_lock", "claim", args), "waiting"); got.ID != b.ID {
		t.Fatal("receipt retry did not recover the queue position")
	}
	leased, err := f.store.ClaimLockEvents(t.Context(), 8)
	if err != nil || len(leased) != 1 || leased[0].Status.ID != b.ID || leased[0].Status.State != "held" {
		t.Fatal("incorrect FIFO grant", leased, err)
	}
	lockResult(t, f.call(t, "b", "release_lock", "finish", map[string]string{"lock_id": b.ID}), "released")
	if ok, err := f.store.LockEventCurrent(t.Context(), leased[0].Status); err != nil || ok {
		t.Fatal("superseded grant still publishable", err)
	}
	if err := f.store.AckLockEvent(t.Context(), leased[0].Status); err != nil {
		t.Fatal(err)
	}
	f.lockPass(t, 2)
	f.lockEvent(t, eventEndpoint, "b", "claim", "released")
	if got := f.lockEvent(t, eventEndpoint, "c", "claim", "held"); got.ID != c.ID {
		t.Fatal("waiter not promoted", got)
	}
}
