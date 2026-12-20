// adr: 20261220090000 §3 — a static-egress session runs only on the nodes
// holding its address, and is refused for capacity when no node does.
package sched_test

import (
	"context"
	"errors"
	"net/netip"
	"testing"
	"time"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/sched"
	"github.com/onebox-faas/faas/pkg/state"
)

func runStaticEgressSession(t *testing.T, runner *sched.AgentRunner, a sched.SandboxAdmission) (sched.AgentRunPlacement, error) {
	t.Helper()
	control := make(chan sched.SandboxControl, 1)
	var placement sched.AgentRunPlacement
	done := make(chan error, 1)
	go func() {
		done <- runner.RunSandbox(context.Background(), a, func(p sched.AgentRunPlacement) error {
			placement = p
			control <- sched.SandboxClose
			return nil
		}, sched.SandboxHooks{}, control)
	}()
	select {
	case err := <-done:
		return placement, err
	case <-time.After(5 * time.Second):
		t.Fatal("the session never ended")
		return placement, nil
	}
}

func TestSandboxStaticEgressPlacement(t *testing.T) {
	runner, _, _, _, store := sandboxRunnerPoolStoreFixture(t, "base/sandbox-layer-v1-amd64.ext4", "agents-1", "agents-2")
	ctx := context.Background()
	a := sandboxAdmission()
	a.StaticEgress = api.SandboxStaticEgressSharedMode
	_, err := runStaticEgressSession(t, runner, a)
	var p *api.Problem
	if !errors.As(err, &p) || p.Code != api.CodeCapacity {
		t.Fatalf("empty pool err = %v, want a capacity problem", err)
	}
	pool, err := store.ComputeNodeByName(ctx, "agents-1")
	if err != nil {
		t.Fatal(err)
	}
	if err := store.AddStaticEgressAddress(ctx, state.StaticEgressAddress{IP: netip.MustParseAddr("15.235.50.108"), NodeID: pool.ID,
		Kind: state.StaticEgressKindSandboxPool}); err != nil {
		t.Fatal(err)
	}
	for range 4 {
		placement, err := runStaticEgressSession(t, runner, a)
		if err != nil || placement.NodeID != pool.ID {
			t.Fatalf("placement = %+v, %v; want the pool node %s", placement, err, pool.ID)
		}
	}
	a.StaticEgress = api.SandboxStaticEgressDedicatedMode
	if _, err := runStaticEgressSession(t, runner, a); err == nil {
		t.Fatal("a dedicated session was placed without the account's address")
	}
}
