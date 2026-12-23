package main

import (
	"context"
	"errors"
	"strings"
	"testing"
	"time"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/sandboxproto"
)

func eventPage(t *testing.T, f *sandboxFixture, q api.SandboxEventQuery) api.SandboxEventPage {
	t.Helper()
	res := f.call(t, sandboxproto.Request{Op: sandboxproto.OpEvents, Events: &q}, nil, nil)
	got, err := api.DecodeSandboxEvents(res.raw, q)
	if err != nil || res.err != nil || strings.Contains(string(res.raw), "private") {
		t.Fatalf("events %s %v %v", res.raw, err, res.err)
	}
	return got
}

func expectEventTypes(t *testing.T, page api.SandboxEventPage, want ...string) {
	t.Helper()
	if len(page.Items) != len(want) {
		t.Fatalf("got %+v, want %v", page, want)
	}
	for i, kind := range want {
		if page.Items[i].Type != kind {
			t.Fatalf("got %+v, want %v", page, want)
		}
	}
}

func TestSandboxEventsCommandReplay(t *testing.T) {
	f := newSandboxFixture(t)
	req := execReq("sh", "-c", "echo private-log; exit 7")
	req.Env = map[string]string{"SECRET": "private-secret"}
	req.Background, req.CommandKey = true, strings.Repeat("d", 64)
	start := keyedStart(t, f, req)
	pollUntilExit(t, f, start.Handle)
	if !keyedStart(t, f, req).Replayed {
		t.Fatal("expected an idempotent replay")
	}
	q := api.SandboxEventQuery{Limit: 1}
	first := eventPage(t, f, q)
	expectEventTypes(t, first, api.EventCommandStarted)
	if first.Items[0].Handle != start.Handle || first.NextAfter != 1 || !first.HasMore {
		t.Fatal(first)
	}
	q.After = first.NextAfter
	last := eventPage(t, f, q)
	expectEventTypes(t, last, api.EventCommandExited)
	if last.HasMore || last.NextAfter != 2 || last.Items[0].Reason != "exited" || *last.Items[0].ExitCode != 7 {
		t.Fatal(last)
	}
	q.After, q.WaitMillis = last.NextAfter, 60
	now := time.Now()
	if empty := eventPage(t, f, q); empty.NextAfter != 2 || len(empty.Items) != 0 || time.Since(now) < 60*time.Millisecond {
		t.Fatal(empty)
	}
	q.After = 3
	if r := f.call(t, sandboxproto.Request{Op: sandboxproto.OpEvents, Events: &q}, nil, nil); r.code() != sandboxproto.CodeInvalidRequest {
		t.Fatalf("future cursor accepted: %v", r.err)
	}
}

func TestSandboxEventsOverwriteFiltersAndFork(t *testing.T) {
	f := newSandboxFixture(t)
	c := f.srv.commands
	h := newCommandHandle()
	for i := 1; i <= api.SandboxEventCapacity+7; i++ {
		e := api.SandboxEvent{Type: api.EventCommandStarted, Handle: h}
		if i == 11 || i == 14 {
			e.Service = "api"
		}
		c.emitLocked(e)
	}
	q := api.SandboxEventQuery{After: 2, Service: "api", Handle: h, Type: api.EventCommandStarted, Limit: 1}
	first := eventPage(t, f, q)
	if first.Dropped != 5 || first.NextAfter != 13 || len(first.Items) != 1 || first.Items[0].Sequence != 11 || !first.HasMore {
		t.Fatal(first)
	}
	q.After = first.NextAfter
	second := eventPage(t, f, q)
	if second.Dropped != 0 || second.NextAfter != 263 || len(second.Items) != 1 || second.Items[0].Sequence != 14 || second.HasMore {
		t.Fatal(second)
	}
	q.After, q.Handle = 7, newCommandHandle()
	if filtered := eventPage(t, f, q); filtered.NextAfter != 263 || len(filtered.Items) != 0 {
		t.Fatal(filtered)
	}
	replay := eventPage(t, f, api.SandboxEventQuery{})
	if replay.Dropped != 7 || len(replay.Items) != api.SandboxEventPageSize || replay.Items[0].Sequence != 8 {
		t.Fatal(replay)
	}
	c.signalFork()
	if child := eventPage(t, f, api.SandboxEventQuery{}); child.NextAfter != 0 || len(child.Items) != 0 {
		t.Fatal("child inherited parent events", child)
	}
}

func waitEventReaders(t *testing.T, c *sandboxCommands, want int) {
	t.Helper()
	deadline := time.Now().Add(3 * time.Second)
	for {
		c.mu.Lock()
		n := c.events.waiters
		c.mu.Unlock()
		if n == want {
			return
		}
		if time.Now().After(deadline) {
			t.Fatalf("got %d event waits, want %d", n, want)
		}
		time.Sleep(time.Millisecond)
	}
}

func TestSandboxEventsWaitBroadcastAndDisconnect(t *testing.T) {
	f := newSandboxFixture(t)
	c := f.srv.commands
	q := api.SandboxEventQuery{Service: "worker", Type: api.EventCommandExited, WaitMillis: 15000}
	req := sandboxproto.Request{Op: sandboxproto.OpEvents, Events: &q}
	var readers [maxSandboxEventWaiters]*sandboxproto.Client
	for i := range readers {
		readers[i] = startOutputWait(t, f, req)
	}
	waitEventReaders(t, c, len(readers))
	if r := f.call(t, req, nil, nil); r.code() != sandboxproto.CodeLimit {
		t.Fatal("missing waiter cap", r.err)
	}
	_ = readers[0].Close()
	waitEventReaders(t, c, len(readers)-1)
	other := startBackground(t, f, execReq("true"))
	pollUntilExit(t, f, other)
	first := serviceCall(t, f, serviceRequest(sandboxproto.OpServiceStart, "worker"))
	waitEventReaders(t, c, len(readers)-1)
	serviceCall(t, f, serviceRequest(sandboxproto.OpServiceStop, "worker"))
	ctx, cancel := context.WithTimeout(t.Context(), 3*time.Second)
	defer cancel()
	for _, r := range readers[1:] {
		raw, err := r.Wait(ctx, nil)
		got, decodeErr := api.DecodeSandboxEvents(raw, q)
		if err != nil || decodeErr != nil || len(got.Items) != 1 || got.Items[0].Handle != first.Handle || got.NextAfter != 4 {
			t.Fatal(got, err, decodeErr)
		}
	}
	waitEventReaders(t, c, 0)
	cancel()
	q.After = 4
	if _, err := c.readEvents(ctx, q, nil); !errors.Is(err, context.Canceled) {
		t.Fatal(err)
	}
	waitEventReaders(t, c, 0)
}

func TestSandboxEventsRestartWithoutStatusReads(t *testing.T) {
	f := newSandboxFixture(t)
	defer f.srv.commands.closeServiceRestarts()
	req := supervisedRequest("on_failure", "sh", "-c", "exit 9")
	req.RestartPolicy.MaxRestarts = 1
	serviceCall(t, f, req)
	blocked := eventPage(t, f, api.SandboxEventQuery{Type: api.EventServiceRestartBlocked, WaitMillis: 5000})
	if len(blocked.Items) != 1 || blocked.Items[0].Reason != "budget_exhausted" {
		t.Fatal(blocked)
	}
	page := eventPage(t, f, api.SandboxEventQuery{Service: "worker"})
	expectEventTypes(t, page, api.EventCommandStarted, api.EventCommandExited, api.EventServiceRestarting, api.EventCommandStarted, api.EventCommandExited, api.EventServiceRestartBlocked)
	if page.Items[2].Attempt != 1 || page.Items[2].Handle != page.Items[0].Handle || page.Items[3].Handle == page.Items[0].Handle {
		t.Fatal(page)
	}
}

func TestSandboxEventsOOMAndReplacementRecovery(t *testing.T) {
	f := newSandboxFixture(t)
	c := f.srv.commands
	old := newCommandHandle()
	cmd := &backgroundCommand{handle: old, exit: sandboxExit{code: 137, signal: 9, termination: api.SandboxCommandTermination{TerminationReason: "oom_killed"}}}
	c.commandExitLocked(cmd, "api")
	v := &namedService{view: api.SandboxService{Handle: newCommandHandle(), Name: "api", Health: &api.SandboxServiceHealth{State: "healthy"}}}
	prior := &api.SandboxServiceHealth{State: "unknown"}
	c.healthEventsLocked(v, prior)
	prior.History = []api.SandboxServiceHealthChange{{Handle: old, State: "unhealthy", AtUnix: 1}}
	c.healthEventsLocked(v, prior)
	page := eventPage(t, f, api.SandboxEventQuery{})
	expectEventTypes(t, page, api.EventCommandOOMKilled, api.EventCommandExited, api.EventServiceRecovered)
	if page.Items[1].Reason != "oom_killed" || page.Items[2].Handle != v.view.Handle {
		t.Fatal(page)
	}
}
