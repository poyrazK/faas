package sched_test

import (
	"context"
	"errors"
	"slices"
	"testing"
	"time"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/sched"
	"github.com/onebox-faas/faas/pkg/state"
	agentstore "github.com/onebox-faas/faas/pkg/state/agents"
	"github.com/onebox-faas/faas/pkg/state/statetest"
)

type fakeSandboxAbuseStore struct {
	stop agentstore.SandboxAbuseStop
	err  error

	sandboxID string
	abuse     agentstore.SandboxAbuse
}

func (f *fakeSandboxAbuseStore) StopSandboxForAbuse(_ context.Context, sandboxID string, abuse agentstore.SandboxAbuse) (agentstore.SandboxAbuseStop, error) {
	f.sandboxID, f.abuse = sandboxID, abuse
	return f.stop, f.err
}

// adr: 20261112121456 amendment 2 — a sandbox stopped for an egress abuse
// signal is a strike like an app recycle: the store gets the same threshold
// and window, and schedd reports the hold the stop placed. A signal the store
// already acted on does nothing.
func TestSandboxEgressAbuseHoldsAccount(t *testing.T) {
	mem := state.NewMemStore()
	store := &eventStore{Store: mem}
	acct, _, _ := sched.SeedApp(t, mem, api.PlanPro, 512, 5)
	e := sched.XNewEngine(t, statetest.NewStore(store), &sched.FakeVMM{}, &sched.FakeNotifier{}, "1.10.0")
	const sandboxID = "0b0f8a4e-6f0c-4c55-9f0e-8f0a2f6a7c11"
	sandboxes := &fakeSandboxAbuseStore{}
	signal := func(reason sched.EgressAbuseReason, stop agentstore.SandboxAbuseStop, fail error, want ...string) {
		t.Helper()
		store.kinds, sandboxes.stop, sandboxes.err = nil, stop, fail
		if err := e.StopSandboxForEgressAbuse(context.Background(), sandboxes, sched.SandboxInstanceID(sandboxID), reason, 1500, 1200); !errors.Is(err, fail) {
			t.Fatalf("StopSandboxForEgressAbuse: %v, want %v", err, fail)
		}
		if !slices.Equal(store.kinds, want) {
			t.Fatalf("events = %v, want %v", store.kinds, want)
		}
	}
	stopped := agentstore.SandboxAbuseStop{AccountID: acct.ID, Stopped: true}
	held := agentstore.SandboxAbuseStop{AccountID: acct.ID, Stopped: true, Held: true}

	signal(sched.EgressAbuseFanout, stopped, nil, "sandbox.egress_abuse")
	if want := (agentstore.SandboxAbuse{Code: "egress_fanout", Message: "the sandbox connected to 1500 new addresses in a minute and the plan's limit is 1200",
		Repeat: 90 * time.Second, HoldReason: state.AccountAbuseHoldEgressFanout, HoldStrikes: api.EgressFanoutHoldRecycles,
		Window: api.EgressFanoutHoldWindowSeconds * time.Second}); sandboxes.sandboxID != sandboxID || sandboxes.abuse != want {
		t.Fatalf("store call = %q %+v, want %+v", sandboxes.sandboxID, sandboxes.abuse, want)
	}
	signal(sched.EgressAbuseFanout, agentstore.SandboxAbuseStop{}, nil)
	signal(sched.EgressAbuseFlood, held, nil, "sandbox.egress_abuse", "accounts.abuse_hold")
	if sandboxes.abuse.HoldReason != state.AccountAbuseHoldEgressFlood {
		t.Fatalf("hold reason = %q", sandboxes.abuse.HoldReason)
	}
	// An error after the stop committed hides neither the stop nor the hold.
	signal(sched.EgressAbuseFlood, held, errors.New("prune failed"), "sandbox.egress_abuse", "accounts.abuse_hold")
}

// eventStore records the kinds of the events schedd appends.
type eventStore struct {
	Store state.Store
	kinds []string
}

func (s *eventStore) AppendEvent(_ context.Context, _, kind string, _ *string, _ []byte) error {
	s.kinds = append(s.kinds, kind)
	return nil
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
