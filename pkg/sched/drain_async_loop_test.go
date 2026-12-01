package sched_test

import (
	"context"
	"encoding/json"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/sched"
	"github.com/onebox-faas/faas/pkg/state"
)

type loopGuardGateway struct {
	mu    sync.Mutex
	paths []string
}

func (g *loopGuardGateway) SynthesizeRequest(context.Context, string, string, string) error {
	return nil
}

func (g *loopGuardGateway) Invoke(_ context.Context, _ string, inv state.Invocation) (state.Invocation, error) {
	g.mu.Lock()
	defer g.mu.Unlock()
	g.paths = append(g.paths, inv.Path)
	inv.State = state.InvocationCompleted
	return inv, nil
}

// TestDrainDeadLettersAsyncLoop pins ADR-20261201020000: a delivery past the
// hop limit is dead-lettered as async_loop_detected without reaching the app,
// and one at the limit is delivered.
func TestDrainDeadLettersAsyncLoop(t *testing.T) {
	ctx := context.Background()
	store := state.NewMemStore()
	app := fairDrainApp(t, store, "loop@example.test", "loop-app")
	enqueue := func(path string, hop int) state.Invocation {
		headers, err := json.Marshal(map[string]string{"x-gregale-async-hop": strconv.Itoa(hop)})
		if err != nil {
			t.Fatal(err)
		}
		inv, err := store.EnqueueInvocation(ctx, state.Invocation{AppID: app.ID, AccountID: app.AccountID,
			Source: state.InvocationAsyncInvoke, Method: "POST", Path: path, Headers: headers, DueAt: time.Now().Add(-time.Second)})
		if err != nil {
			t.Fatal(err)
		}
		return inv
	}
	atLimit := enqueue("/at-limit", api.AsyncHopLimit)
	overLimit := enqueue("/over-limit", api.AsyncHopLimit+1)

	gateway := &loopGuardGateway{}
	engine := sched.XNewEngine(t, store, &sched.FakeVMM{}, &sched.FakeNotifier{}, "1.10.0")
	drain := sched.NewDrain(store, engine, sched.WithDrainGatewaySynth(gateway))
	drain.Tick(ctx)
	drain.XWaitDispatches()

	gateway.mu.Lock()
	paths := append([]string(nil), gateway.paths...)
	gateway.mu.Unlock()
	if len(paths) != 1 || paths[0] != "/at-limit" {
		t.Fatalf("delivered paths = %v, want only /at-limit", paths)
	}
	looped, err := store.InvocationByID(ctx, overLimit.ID)
	if err != nil {
		t.Fatal(err)
	}
	if looped.State != state.InvocationDeadLetter || !strings.HasPrefix(looped.LastError, api.AsyncLoopDetectedError) {
		t.Fatalf("over-limit invocation = %s %q, want dead_letter starting %s", looped.State, looped.LastError, api.AsyncLoopDetectedError)
	}
	delivered, err := store.InvocationByID(ctx, atLimit.ID)
	if err != nil {
		t.Fatal(err)
	}
	if delivered.State == state.InvocationDeadLetter {
		t.Fatalf("at-limit invocation was dead-lettered: %q", delivered.LastError)
	}
}
