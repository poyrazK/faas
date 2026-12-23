package agents_test

import (
	"bytes"
	"context"
	"errors"
	"log/slog"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/onebox-faas/faas/pkg/agentinbox"
	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/state"
	agentstore "github.com/onebox-faas/faas/pkg/state/agents"
)

// Stop the first caller after reservation, before the store can create a
// callback. A second caller must not dispatch or decide the outcome for it.
type heldRunAdmission struct {
	*agentstore.Store
	attempts        atomic.Int32
	entered, resume chan struct{}
}

func (s *heldRunAdmission) AdmitRun(ctx context.Context, a agentstore.Admission) (agentstore.Run, bool, error) {
	if s.attempts.Add(1) == 1 {
		close(s.entered)
		select {
		case <-s.resume:
		case <-ctx.Done():
			return agentstore.Run{}, false, ctx.Err()
		}
	}
	return s.Store.AdmitRun(ctx, a)
}

func TestAgentInboxOverlappingDispatch(t *testing.T) {
	f, pg := newAgentQueueFixture(t)
	gate := &heldRunAdmission{Store: f.store, entered: make(chan struct{}), resume: make(chan struct{})}
	f.h.Inbox, f.h.Store = pg, gate
	req := inboxRunRequest(t, f, "overlap")
	done := make(chan int, 1)
	go func() { done <- f.invokeAs(t, req, &f.caller) }()
	select {
	case <-gate.entered:
	case code := <-done:
		t.Fatalf("did not reach admission: %d", code)
	case <-time.After(10 * time.Second):
		close(gate.resume)
		t.Fatal("admission did not start")
	}
	retry := f.invokeAs(t, req, &f.caller)
	close(gate.resume)
	original := <-done
	if retry != 503 || original != 200 || gate.attempts.Load() != 1 {
		t.Fatalf("overlap: first=%d retry=%d admissions=%d", original, retry, gate.attempts.Load())
	}
	assertInboxCount(t, f, "SELECT count(*) FROM agent_inbox_calls WHERE answered_at IS NOT NULL AND dispatch_until IS NULL", 1)
	// The first call refused a missing agent. Retrying after its creation
	// should acknowledge that answer, with no work in flight.
	createInboxAgent(t, f)
	var log bytes.Buffer
	f.h.Log = slog.New(slog.NewJSONHandler(&log, nil))
	if code := f.invokeAs(t, req, &f.caller); code != 200 {
		t.Fatal(code)
	}
	if !strings.Contains(log.String(), `"outcome":"answered"`) || strings.Contains(log.String(), `"outcome":"deferred"`) {
		t.Error("terminal replay was not recorded as answered")
	}
	assertInboxCount(t, f, "SELECT count(*) FROM agent_runs", 0)
	assertInboxCount(t, f, "SELECT count(*) FROM managed_realtime_channel_messages", 1)
}

func TestAgentInboxDispatchRetryAfterFailure(t *testing.T) {
	f, pg := newAgentQueueFixture(t)
	f.h.Inbox, f.h.Store = pg, nil
	req := inboxRunRequest(t, f, "transient")
	if code := f.invokeAs(t, req, &f.caller); code != 503 {
		t.Fatalf("unavailable store: %d", code)
	}
	assertInboxCount(t, f, "SELECT count(*) FROM agent_inbox_calls WHERE dispatch_until IS NULL AND answered_at IS NULL", 1)
	f.h.Store = f.store
	createInboxAgent(t, f)
	var log bytes.Buffer
	f.h.Log = slog.New(slog.NewJSONHandler(&log, nil))
	for range 2 {
		if code := f.invokeAs(t, req, &f.caller); code != 200 {
			t.Fatalf("retry: %d", code)
		}
	}
	if strings.Count(log.String(), `"outcome":"deferred"`) != 2 {
		t.Error("pending call and its replay must remain deferred")
	}
	assertInboxCount(t, f, "SELECT count(*) FROM agent_runs", 1)
	assertInboxCount(t, f, "SELECT count(*) FROM agent_run_callbacks", 1)
}

func TestAgentInboxExpiredDispatch(t *testing.T) {
	f, pg := newAgentQueueFixture(t)
	ctx := t.Context()
	r := state.AgentDeferredReply{EndpointID: eventEndpoint, ThreadID: "lost", CallID: "job", Operation: "gregale_run", Digest: strings.Repeat("b", 64),
		Grant: state.AgentInboxGrant{AccountID: callbackAccount, IssuedAt: f.now}}
	first, err := pg.ReserveAgentDeferredReply(ctx, r)
	if err != nil {
		t.Fatal(err)
	}
	f.sql(t, "UPDATE agent_inbox_calls SET dispatch_until=now()-interval '1 second'")
	next, err := pg.ReserveAgentDeferredReply(ctx, r)
	if err != nil {
		t.Fatal(err)
	}
	if err := pg.ReleaseAgentInboxDispatch(ctx, first); err != nil {
		t.Fatal(err)
	}
	if _, err := pg.ReserveAgentDeferredReply(ctx, r); !errors.Is(err, state.ErrAgentDispatchBusy) {
		t.Fatalf("late release: %v", err)
	}
	publish := func(call state.AgentDeferredReply) error {
		_, err := pg.AppendManagedRealtimeChannelMetadata(state.WithAgentDeferredReply(ctx, call), eventEndpoint, api.AgentInboxChannel, []byte("{}"), false,
			agentinbox.ReplyKey(r.ThreadID, r.CallID), map[string]string{"thread_id": r.ThreadID, "message_id": "rap-tool-result-job", "kind": "tool_result"})
		return err
	}
	if err := publish(first); !errors.Is(err, state.ErrConflict) {
		t.Fatalf("stale reply: %v", err)
	}
	if err := publish(next); err != nil {
		t.Fatal(err)
	}
}

func TestAgentInboxCrossToolWrites(t *testing.T) {
	f, pg := newAgentQueueFixture(t)
	f.h.Inbox = pg
	token, code := f.issueAs(t, f.caller, api.CreateAgentCallbackRequest{EndpointID: eventEndpoint, ThreadID: "work"})
	if code != 201 {
		t.Fatal(code)
	}
	enqueue := map[string]any{"queue": "jobs", "payload": "hello"}
	remember := map[string]any{"key": "important", "value": "test"}
	for _, tc := range []struct {
		id, op, other  string
		args, conflict any
	}{
		{"send", "enqueue", "remember", enqueue, remember},
		{"write", "remember", "enqueue", remember, enqueue},
	} {
		inv := invocation(token, "work", tc.id, tc.args)
		inv["operation"] = "gregale_" + tc.op
		if code := f.invokeAs(t, inv, &f.caller); code != 200 {
			t.Fatalf("%s: %d", tc.op, code)
		}
		expectToolCallConflict(t, f, "work", tc.other, tc.id, tc.conflict)
	}
	assertInboxCount(t, f, "SELECT count(*) FROM agent_memory_calls WHERE tool_call_id='send'", 0)
	assertInboxCount(t, f, "SELECT count(*) FROM agent_memories", 1)
	assertInboxCount(t, f, "SELECT count(*) FROM invocations", 1)
	assertInboxCount(t, f, "SELECT count(*) FROM managed_realtime_channel_messages", 2)
	// Bypass the preflight, as when enqueue commits just after the read.
	// Remove history to ensure the store sees the queue receipt itself.
	f.sql(t, "DELETE FROM managed_realtime_channel_messages WHERE endpoint_id=$1", eventEndpoint)
	f.h.WorkQueues = nil
	expectToolCallConflict(t, f, "work", "remember", "send", remember)
	assertInboxCount(t, f, "SELECT count(*) FROM agent_memory_calls WHERE tool_call_id='send'", 0)
}

func TestAgentInboxGitHubAcrossUpgrade(t *testing.T) {
	f, pg := newAgentQueueFixture(t)
	f.h.WorkQueues = nil
	f.h.GitHubSubscriptions = f.store
	subscribe := func() {
		t.Helper()
		token, code := f.issueAs(t, f.caller, api.CreateAgentCallbackRequest{EndpointID: eventEndpoint, ThreadID: "github"})
		if code != 201 {
			t.Fatal(code)
		}
		inv := subscribeInvocation(token, "github", "watch", map[string]string{"repository": "acme/app"})
		if code := f.invokeAs(t, inv, &f.caller); code != 200 {
			t.Fatalf("subscribe: %d", code)
		}
	}
	// Existing subscription with no retained registration reply.
	subscribe()
	assertInboxCount(t, f, "SELECT count(*) FROM agent_github_subscriptions", 1)
	f.h.WorkQueues, f.h.Inbox = pg, pg
	for i, id := range []string{"first", "second", "third"} {
		if i > 0 {
			f.now = f.now.Add(time.Minute)
			subscribe()
		}
		if err := f.h.DeliverGitHubEvent(t.Context(), callbackAccount, id, pullRequestEvent("Acme/App", "opened")); err != nil {
			t.Fatal(err)
		}
		assertInboxCount(t, f, "SELECT count(*) FROM managed_realtime_channel_messages WHERE metadata->>'message_id' LIKE 'gh-%'", i+1)
	}
	assertInboxCount(t, f, "SELECT count(*) FROM agent_inbox_calls", 0)
	assertInboxCount(t, f, "SELECT count(*) FROM agent_github_subscriptions", 1)
	assertInboxCount(t, f, "SELECT count(*) FROM managed_realtime_channel_messages WHERE metadata->>'kind'='tool_result'", 1)
}
