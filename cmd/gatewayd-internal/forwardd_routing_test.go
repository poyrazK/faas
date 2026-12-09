package main

import (
	"context"
	"crypto/tls"
	"testing"

	"github.com/onebox-faas/faas/pkg/state"
)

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
			r := forwarddRouting{node: lookup, localNode: "bhs-2.faas", socket: localForwarddSocket, serving: func(string) bool { return tc.serving }}
			if tc.mtls {
				r.tls = &tls.Config{MinVersion: tls.VersionTLS13}
			}
			target, name, ok := r.target(context.Background(), tc.node)
			if target != tc.wantTarget || ok != (tc.wantTarget != "") {
				t.Fatalf("target = %q, %v; want %q", target, ok, tc.wantTarget)
			}
			if ok && name != nodes[tc.node].Name {
				t.Fatalf("bound name = %q, want %q", name, nodes[tc.node].Name)
			}
		})
	}
}
