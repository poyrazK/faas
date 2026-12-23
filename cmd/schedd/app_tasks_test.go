// adr: 230

package main

import (
	"context"
	"testing"

	"github.com/onebox-faas/faas/pkg/sched"
	"github.com/onebox-faas/faas/pkg/state"
)

func TestAppTaskDispatchGateIsExactOptIn(t *testing.T) {
	for _, value := range []string{"", "0", "true", "yes"} {
		if appTaskDispatchEnabled(value) {
			t.Fatalf("appTaskDispatchEnabled(%q) = true", value)
		}
	}
	if !appTaskDispatchEnabled(" 1 ") {
		t.Fatal("appTaskDispatchEnabled did not accept exact opt-in")
	}
}

func TestAppTaskDispatchConcurrencyBounds(t *testing.T) {
	if got, err := appTaskDispatchConcurrencyFromEnv(""); err != nil || got != sched.DefaultAppTaskDispatchConcurrency {
		t.Fatalf("default = %d, %v", got, err)
	}
	if got, err := appTaskDispatchConcurrencyFromEnv("4"); err != nil || got != 4 {
		t.Fatalf("configured = %d, %v", got, err)
	}
	for _, value := range []string{"0", "33", "many"} {
		if _, err := appTaskDispatchConcurrencyFromEnv(value); err == nil {
			t.Fatalf("value %q was accepted", value)
		}
	}
}

// The control plane's schedd resolves no owner node. An empty claim scope
// there claims every compute node's tasks.
func TestAppTaskCoordinatorConfigScopesClaimsToOwnedApps(t *testing.T) {
	const node = "11111111-1111-4111-8111-111111111111"
	ctx := context.Background()
	store := state.NewMemStore()
	defaultLocal, err := store.ComputeNodeByName(ctx, state.DefaultLocalNodeName)
	if err != nil {
		t.Fatal(err)
	}
	for _, tc := range []struct{ name, owner, wantOwner, wantNode string }{
		{"control plane", "", "schedd", defaultLocal.ID},
		{"compute node", node, node, node},
	} {
		t.Run(tc.name, func(t *testing.T) {
			engine, err := sched.NewEngine(ctx, store, sched.NewNodeLedger(), nil, nil, "", nil)
			if err != nil {
				t.Fatal(err)
			}
			got := appTaskCoordinatorConfig(engine.WithOwnerNodeID(tc.owner), tc.owner, 2, nil)
			if !got.Enabled || got.Owner != tc.wantOwner || got.NodeID != tc.wantNode || got.MaxConcurrent != 2 {
				t.Fatalf("config = %+v; want owner %q, node %q", got, tc.wantOwner, tc.wantNode)
			}
		})
	}
}
