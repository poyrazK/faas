// adr: 20261122132055 — a pause, close or fork request reaches the replica
// holding the session at once: apid's notification renews the lease without
// waiting a third of the lease TTL.
package agentd_test

import (
	"context"
	"testing"
	"time"

	"github.com/onebox-faas/faas/pkg/agentd"
	agentstore "github.com/onebox-faas/faas/pkg/state/agents"
)

// waitWithin is waitFor with its own deadline.
func waitWithin(t *testing.T, d time.Duration, what string, cond func() bool) {
	t.Helper()
	deadline := time.Now().Add(d)
	for !cond() {
		if time.Now().After(deadline) {
			t.Fatalf("no %s within %s", what, d)
		}
		time.Sleep(10 * time.Millisecond)
	}
}

// listen returns once sbx hears requests: one sent before then is missed.
func listen(ctx context.Context, t *testing.T, sbx *agentd.Sandboxes) {
	t.Helper()
	serve := sbx.SubscribeRequests(ctx)
	if serve == nil {
		t.Fatal("sandbox requests cannot be heard")
	}
	go serve()
}

func TestSandboxRequestsWakeTheHoldingReplica(t *testing.T) {
	_, store := openStore(t)
	ctx, cancel := context.WithCancel(context.Background())
	t.Cleanup(cancel)
	src := queuePersistent(t, store, time.Hour)
	fake := &fakeSandboxSchedd{scripts: map[string]string{}}
	// A one-minute lease renews every 20 s: anything sooner is the nudge.
	sbx := newSandboxesLease(t, store, fake, agentd.SandboxConfig{Workspaces: &memStore{blob: map[string][]byte{}}}, time.Minute)
	listen(ctx, t, sbx)
	done := holdSandbox(t, sbx)
	waitFor(t, "ready", func() bool { return sandboxState(t, store, src).State == agentstore.SandboxReady })

	forkSandbox(t, store, src, agentstore.SandboxEphemeral, 1)
	waitWithin(t, 5*time.Second, "fork capture", func() bool {
		fake.mu.Lock()
		defer fake.mu.Unlock()
		return len(fake.forks) == 1
	})

	if _, err := store.CloseSandbox(ctx, account, src); err != nil {
		t.Fatal(err)
	}
	select {
	case <-done:
	case <-time.After(5 * time.Second):
		t.Fatal("the close waited for a lease renewal")
	}
}

func TestSandboxPauseWakesTheHoldingReplica(t *testing.T) {
	_, store := openStore(t)
	ctx, cancel := context.WithCancel(context.Background())
	t.Cleanup(cancel)
	src := queuePersistent(t, store, time.Hour)
	fake := &fakeSandboxSchedd{scripts: map[string]string{}}
	sbx := newSandboxesLease(t, store, fake, agentd.SandboxConfig{Workspaces: &memStore{blob: map[string][]byte{}}}, time.Minute)
	listen(ctx, t, sbx)
	done := holdSandbox(t, sbx)
	waitFor(t, "ready", func() bool { return sandboxState(t, store, src).State == agentstore.SandboxReady })

	if _, err := store.PauseSandbox(ctx, account, src); err != nil {
		t.Fatal(err)
	}
	waitWithin(t, 5*time.Second, "pause", func() bool { return sandboxState(t, store, src).State == agentstore.SandboxPaused })
	select {
	case <-done:
	case <-time.After(10 * time.Second):
		t.Fatal("the paused session's drive did not end")
	}
}

// adr: 20261124075005 amendment 21 — a session queued while agentd waits out
// its claim poll is claimed as its notification arrives.
func TestSandboxQueuedSessionIsClaimedOnItsNotification(t *testing.T) {
	_, store := openStore(t)
	ctx, cancel := context.WithCancel(context.Background())
	t.Cleanup(cancel)
	fake := &fakeSandboxSchedd{scripts: map[string]string{}}
	// An hour's poll: only the notification can claim the session in time.
	sbx := newSandboxesPoll(t, store, fake, agentd.SandboxConfig{}, time.Minute, time.Hour)
	ran := make(chan error, 1)
	go func() { ran <- sbx.Run(ctx) }()
	t.Cleanup(func() {
		cancel()
		<-ran
	})
	// The listener subscribes in the background, so a session queued before
	// its LISTEN lands is missed. Queue one a second until a claim comes:
	// with an hour's poll only a notification can bring it.
	var ids []string
	defer func() {
		for _, id := range ids {
			if _, err := store.CloseSandbox(ctx, account, id); err != nil {
				t.Error(err)
			}
		}
	}()
	claimed := func() bool {
		for _, id := range ids {
			if sandboxState(t, store, id).State != agentstore.SandboxQueued {
				return true
			}
		}
		return false
	}
	for range 10 {
		ids = append(ids, queueSandbox(t, store, 600))
		if heldWithin(time.Second, claimed) {
			return
		}
	}
	t.Fatal("no queued session was claimed on its notification")
}

// adr: 20261124075005 amendment 21 — a session schedd refuses for room goes
// back to the queue without a notification, so the poll paces its retries
// instead of the replicas claiming it again as fast as they can.
func TestSandboxRequeuedSessionWaitsForThePoll(t *testing.T) {
	_, store := openStore(t)
	ctx, cancel := context.WithCancel(context.Background())
	t.Cleanup(cancel)
	fake := &fakeSandboxSchedd{scripts: map[string]string{"*": "full"}}
	sbx := newSandboxesPoll(t, store, fake, agentd.SandboxConfig{}, time.Minute, time.Hour)
	ran := make(chan error, 1)
	go func() { ran <- sbx.Run(ctx) }()
	t.Cleanup(func() {
		cancel()
		<-ran
	})
	started := func() int { n, _, _ := fake.counts(); return n }
	var ids []string
	defer func() {
		for _, id := range ids {
			if _, err := store.CloseSandbox(ctx, account, id); err != nil {
				t.Error(err)
			}
		}
	}()
	// As above: queue until the listener is up and a claim comes.
	for range 10 {
		ids = append(ids, queueSandbox(t, store, 600))
		if heldWithin(time.Second, func() bool { return started() > 0 }) {
			break
		}
	}
	if started() == 0 {
		t.Fatal("no queued session was claimed on its notification")
	}
	// The claims the wake started end, each refused and requeued.
	time.Sleep(300 * time.Millisecond)
	before := started()
	time.Sleep(time.Second)
	if after := started(); after != before {
		t.Fatalf("schedd was asked %d more times within a second of the refusals: requeues woke the claim loop", after-before)
	}
	for _, id := range ids {
		if sb := sandboxState(t, store, id); sb.State != agentstore.SandboxQueued {
			t.Fatalf("session %s = %s, want queued", id, sb.State)
		}
	}
}

// heldWithin polls cond every 20 ms for up to d and reports whether it held.
func heldWithin(d time.Duration, cond func() bool) bool {
	deadline := time.Now().Add(d)
	for time.Now().Before(deadline) {
		if cond() {
			return true
		}
		time.Sleep(20 * time.Millisecond)
	}
	return cond()
}
