package main

// forwardd routing (connection-survival ADR §1, P2 slice 7). Forwards to a
// node that publishes compute_nodes.forward_target_url prefer that node's
// forwardd, so a vmmd restart cuts none of them; pkg/gateway falls back to
// vmmd per forward when forwardd refuses it before its headers.
// FAAS_GATEWAY_PREFER_FORWARDD picks the nodes:
//   - local: only the gateway's own node, on forwardd's unix socket.
//   - all: other nodes too, on their overlay target with mTLS. The stdlib
//     check names forwardd.faas (the leaf's SAN; feature leaves carry no
//     host addresses) and the CN must be the node's compute_nodes.name.
//     Peers must admit forwardd's port first (faas_compute_peer_ports):
//     a dropped connect would hold forwards for gRPC's connect timeout.
//   - anything else: off.

import (
	"context"
	"crypto/tls"
	"errors"
	"strings"

	"google.golang.org/grpc"

	"github.com/onebox-faas/faas/pkg/gateway"
	"github.com/onebox-faas/faas/pkg/overlay"
	"github.com/onebox-faas/faas/pkg/pki"
	"github.com/onebox-faas/faas/pkg/state"
	"github.com/onebox-faas/faas/pkg/wire"
	"github.com/prometheus/client_golang/prometheus"
)

const (
	preferForwarddEnv   = "FAAS_GATEWAY_PREFER_FORWARDD"
	preferForwarddLocal = "local"
	preferForwarddAll   = "all"
	// localForwarddSocket is forwardd's unix listener (forwardd_service).
	localForwarddSocket = "/run/faas/forwardd.sock"
)

// forwarddRouting resolves and dials nodes' forwardd.
type forwarddRouting struct {
	node      func(ctx context.Context, nodeID string) (state.ComputeNode, error)
	localNode string
	socket    string
	serving   func(path string) bool
	tls       *tls.Config
}

// target returns nodeID's forwardd dial target and the name its leaf must
// carry. A node without forward_target_url runs none.
func (f forwarddRouting) target(ctx context.Context, nodeID string) (string, string, bool) {
	n, err := f.node(ctx, nodeID)
	if err != nil || !nodeAllowsForwarding(n) || n.ForwardTargetURL == nil || strings.TrimSpace(*n.ForwardTargetURL) == "" {
		return "", "", false
	}
	if f.localNode != "" && n.Name == f.localNode && f.serving(f.socket) {
		return "unix://" + f.socket, n.Name, true
	}
	if f.tls == nil {
		// Local only, or no client leaf for mTLS.
		return "", "", false
	}
	return strings.TrimSpace(*n.ForwardTargetURL), n.Name, true
}

// dial opens a forwardd connection: the local socket without TLS (its mode
// and group admit the gateway), a remote one with mTLS bound to the node.
func (f forwarddRouting) dial(ctx context.Context, target, name string) (*grpc.ClientConn, error) {
	if target == "unix://"+f.socket {
		return overlay.Dial(ctx, overlay.New(target), nil)
	}
	if f.tls == nil || name == "" {
		return nil, errors.New("gatewayd-internal: no client leaf or node name for a remote forwardd")
	}
	cfg := f.tls.Clone()
	cfg.ServerName = pki.ForwarddServerName
	return overlay.Dial(ctx, overlay.New(target), wire.ExpectPeerCN(cfg, name))
}

// WithForwardd turns forwardd routing on for the cache in mode (local or
// all); nodeName is the gateway's own compute node.
func (n *nodeCache) WithForwardd(mode string, store *state.PgStore, clientTLS *tls.Config, nodeName string, reg prometheus.Registerer) *nodeCache {
	mode = strings.TrimSpace(mode)
	if n == nil || store == nil || (mode != preferForwarddLocal && mode != preferForwarddAll) {
		return n
	}
	routing := forwarddRouting{node: store.ComputeNodeByID, localNode: strings.TrimSpace(nodeName), socket: localForwarddSocket, serving: isUnixSocket}
	if mode == preferForwarddAll {
		routing.tls = clientTLS
	}
	routes := gateway.NewForwardRouteMetric()
	if reg != nil {
		reg.MustRegister(routes)
	}
	n.cache.WithForwarders(routing.target, routing.dial, routes)
	n.log.Info("gateway: forwards prefer forwardd where nodes publish it", "mode", mode, "local_node", routing.localNode)
	return n
}
