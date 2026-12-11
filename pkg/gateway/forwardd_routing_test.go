// adr: 20261017 connection survival §1, P2 slice 7 (forwardd routing modes and targets)
package gateway_test

import (
	"context"
	"crypto/tls"
	"log/slog"
	"testing"

	"github.com/onebox-faas/faas/pkg/gateway"
	"github.com/onebox-faas/faas/pkg/state"
)

func TestPreferForwarddModes(t *testing.T) {
	lookup := func(context.Context, string) (state.ComputeNode, error) {
		return state.ComputeNode{}, state.ErrNotFound
	}
	for mode, want := range map[string]bool{"": false, "off": false, "LOCAL": false, "local": true, " all ": true} {
		cache := gateway.NewNodeClientCache(nil, slog.New(slog.DiscardHandler))
		if got := cache.PreferForwardd(mode, lookup, nil, "bhs-2.faas", nil); got != want {
			t.Errorf("PreferForwardd(%q) = %v, want %v", mode, got, want)
		}
	}
	if (*gateway.NodeClientCache)(nil).PreferForwardd("local", lookup, nil, "", nil) {
		t.Error("a nil cache took forwardd routing")
	}
}

func TestForwarddRoutingTarget(t *testing.T) {
	remote := "tcp://10.0.0.7:50054"
	nodes := map[string]state.ComputeNode{
		"own":      {Name: "bhs-2.faas", Active: true, ForwardTargetURL: &remote},
		"peer":     {Name: "bhs-3.faas", Active: true, ForwardTargetURL: &remote},
		"none":     {Name: "bhs-4.faas", Active: true},
		"inactive": {Name: "bhs-5.faas", Lifecycle: state.NodeLifecycleMaintenance, ForwardTargetURL: &remote},
	}
	lookup := func(_ context.Context, id string) (state.ComputeNode, error) {
		n, ok := nodes[id]
		if !ok {
			return state.ComputeNode{}, state.ErrNotFound
		}
		return n, nil
	}
	cases := []struct {
		name       string
		mtls       bool
		serving    bool
		node       string
		wantTarget string
	}{
		{name: "own node on its socket", serving: true, node: "own", wantTarget: "unix:///run/faas/forwardd.sock"},
		{name: "own node without a socket, local only", node: "own"},
		{name: "own node without a socket, all", mtls: true, node: "own", wantTarget: remote},
		{name: "peer, local only", serving: true, node: "peer"},
		{name: "peer, all", mtls: true, serving: true, node: "peer", wantTarget: remote},
		{name: "no forward target", mtls: true, serving: true, node: "none"},
		{name: "node not forwardable", mtls: true, serving: true, node: "inactive"},
		{name: "unknown node", mtls: true, serving: true, node: "gone"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			r := gateway.ForwarddRouting{Node: lookup, LocalNode: "bhs-2.faas", Socket: gateway.LocalForwarddSocket, Serving: func(string) bool { return tc.serving }}
			if tc.mtls {
				r.TLS = &tls.Config{MinVersion: tls.VersionTLS13}
			}
			target, name, ok := r.Target(context.Background(), tc.node)
			if target != tc.wantTarget || ok != (tc.wantTarget != "") {
				t.Fatalf("target = %q, %v; want %q", target, ok, tc.wantTarget)
			}
			if ok && name != nodes[tc.node].Name {
				t.Fatalf("bound name = %q, want %q", name, nodes[tc.node].Name)
			}
		})
	}
}
