package sched_test

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/sched"
	"github.com/onebox-faas/faas/pkg/state"
)

type fakeSandboxAbuseStore struct {
	accountID string
	stopped   bool
	err       error

	sandboxID, code, message string
	repeat                   time.Duration
}

func (f *fakeSandboxAbuseStore) StopSandboxForAbuse(_ context.Context, sandboxID, code, message string, repeat time.Duration) (string, bool, error) {
	f.sandboxID, f.code, f.message, f.repeat = sandboxID, code, message, repeat
	if !f.stopped {
		return "", false, f.err
	}
	return f.accountID, true, f.err
}

// adr: 20261112121456 amendment 2 — a sandbox stopped for an egress abuse
// signal is a strike like an app recycle: the second within the window holds
// the account. A signal the store already acted on is not a strike.
func TestSandboxEgressAbuseHoldsAccount(t *testing.T) {
	store := state.NewMemStore()
	acct, _, _ := sched.SeedApp(t, store, api.PlanPro, 512, 5)
	e := sched.XNewEngine(t, store, &sched.FakeVMM{}, &sched.FakeNotifier{}, "1.10.0")
	ctx := context.Background()
	const sandboxID = "0b0f8a4e-6f0c-4c55-9f0e-8f0a2f6a7c11"
	sandboxes := &fakeSandboxAbuseStore{accountID: acct.ID, stopped: true}
	signal := func(reason sched.EgressAbuseReason) state.Account {
		t.Helper()
		if err := e.StopSandboxForEgressAbuse(ctx, sandboxes, sched.SandboxInstanceID(sandboxID), reason, 1500, 1200); err != nil {
			t.Fatalf("StopSandboxForEgressAbuse: %v", err)
		}
		got, err := store.AccountByID(ctx, acct.ID)
		if err != nil {
			t.Fatal(err)
		}
		return got
	}

	if got := signal(sched.EgressAbuseFanout); got.AbuseHeld() {
		t.Fatal("one stop must not hold the account")
	}
	if sandboxes.sandboxID != sandboxID || sandboxes.code != "egress_fanout" || sandboxes.repeat != 90*time.Second ||
		sandboxes.message != "the sandbox connected to 1500 new addresses in a minute and the plan's limit is 1200" {
		t.Fatalf("store call = %+v", sandboxes)
	}
	sandboxes.stopped = false
	if got := signal(sched.EgressAbuseFanout); got.AbuseHeld() {
		t.Fatal("a signal already acted on counted as a second strike")
	}
	sandboxes.stopped = true
	if got := signal(sched.EgressAbuseFlood); !got.AbuseHeld() || got.AbuseHoldReason != state.AccountAbuseHoldEgressFlood {
		t.Fatalf("hold = %v %q, want egress_flood", got.AbuseHeld(), got.AbuseHoldReason)
	}
}

func TestSandboxEgressAbuseErrors(t *testing.T) {
	e := sched.XNewEngine(t, state.NewMemStore(), &sched.FakeVMM{}, &sched.FakeNotifier{}, "1.10.0")
	down := errors.New("database down")
	sandboxes := &fakeSandboxAbuseStore{err: down}
	if err := e.StopSandboxForEgressAbuse(context.Background(), sandboxes, sched.SandboxInstanceID("x"), sched.EgressAbuseFanout, 2, 1); !errors.Is(err, down) {
		t.Fatalf("err = %v, want the store error so the poller retries", err)
	}
	for _, instanceID := range []string{"", "sandbox-", "agent-1", "0b0f8a4e-6f0c-4c55-9f0e-8f0a2f6a7c11"} {
		sandboxes.sandboxID = ""
		if err := e.StopSandboxForEgressAbuse(context.Background(), sandboxes, instanceID, sched.EgressAbuseFanout, 2, 1); err == nil || sandboxes.sandboxID != "" {
			t.Fatalf("%q: err = %v, store asked for %q; want it refused", instanceID, err, sandboxes.sandboxID)
		}
	}
}
