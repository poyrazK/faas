package gateway

// forwardd routing (connection-survival ADR §1, P2 slice 7). Forwards to a
// node that publishes compute_nodes.forward_target_url prefer that node's
// forwardd, so a vmmd restart cuts none of them; forwarddClient falls back to
// vmmd per forward when forwardd refuses it before its headers. The gateway
// daemons (gatewayd-internal, gatewayd-public's tcpd and udpd) read the mode
// from PreferForwarddEnv:
//   - local: only the daemon's own node, on forwardd's unix socket.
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
	"os"
	"strings"

	"google.golang.org/grpc"

	"github.com/onebox-faas/faas/pkg/overlay"
	"github.com/onebox-faas/faas/pkg/pki"
	"github.com/onebox-faas/faas/pkg/state"
	"github.com/onebox-faas/faas/pkg/wire"
	"github.com/prometheus/client_golang/prometheus"
)

const (
	// PreferForwarddEnv names the mode variable.
	PreferForwarddEnv   = "FAAS_GATEWAY_PREFER_FORWARDD"
	PreferForwarddLocal = "local"
	PreferForwarddAll   = "all"
	// LocalForwarddSocket is forwardd's unix listener (forwardd_service).
	LocalForwarddSocket = "/run/faas/forwardd.sock"
)

// ForwarddRouting resolves and dials nodes' forwardd.
type ForwarddRouting struct {
	Node      func(ctx context.Context, nodeID string) (state.ComputeNode, error)
	LocalNode string
	Socket    string
	// Serving reports whether a unix socket is listening at path; nil
	// checks the file.
	Serving func(path string) bool
	// TLS is the client leaf for remote forwardd; nil keeps routing local.
	TLS *tls.Config
}

// Target returns nodeID's forwardd dial target and the name its leaf must
// carry. A node without forward_target_url runs none.
func (f ForwarddRouting) Target(ctx context.Context, nodeID string) (string, string, bool) {
	n, err := f.Node(ctx, nodeID)
	if err != nil || (!n.Active && n.Lifecycle != state.NodeLifecycleDraining) || n.ForwardTargetURL == nil || strings.TrimSpace(*n.ForwardTargetURL) == "" {
		return "", "", false
	}
	if f.LocalNode != "" && n.Name == f.LocalNode && f.serving(f.Socket) {
		return "unix://" + f.Socket, n.Name, true
	}
	if f.TLS == nil {
		// Local only, or no client leaf for mTLS.
		return "", "", false
	}
	return strings.TrimSpace(*n.ForwardTargetURL), n.Name, true
}

func (f ForwarddRouting) serving(path string) bool {
	if f.Serving != nil {
		return f.Serving(path)
	}
	info, err := os.Stat(path)
	return err == nil && info.Mode()&os.ModeSocket != 0
}

// Dial opens a forwardd connection: the local socket without TLS (its mode
// and group admit the gateway), a remote one with mTLS bound to the node.
func (f ForwarddRouting) Dial(ctx context.Context, target, name string) (*grpc.ClientConn, error) {
	if target == "unix://"+f.Socket {
		return overlay.Dial(ctx, overlay.New(target), nil)
	}
	if f.TLS == nil || name == "" {
		return nil, errors.New("gateway: no client leaf or node name for a remote forwardd")
	}
	cfg := f.TLS.Clone()
	cfg.ServerName = pki.ForwarddServerName
	return overlay.DialNode(ctx, overlay.New(target), wire.ExpectPeerCN(cfg, name))
}

// PreferForwardd turns forwardd routing on for the cache in mode (local or
// all) and reports whether it did. node reads compute_nodes by id, clientTLS
// is the leaf for remote forwardd ("all" only), nodeName is the daemon's own
// compute node, and reg (nil skips) takes gateway_forward_route_total.
func (c *NodeClientCache) PreferForwardd(mode string, node func(ctx context.Context, nodeID string) (state.ComputeNode, error), clientTLS *tls.Config, nodeName string, reg prometheus.Registerer) bool {
	mode = strings.TrimSpace(mode)
	if c == nil || node == nil || (mode != PreferForwarddLocal && mode != PreferForwarddAll) {
		return false
	}
	routing := ForwarddRouting{Node: node, LocalNode: strings.TrimSpace(nodeName), Socket: LocalForwarddSocket}
	if mode == PreferForwarddAll {
		routing.TLS = clientTLS
	}
	routes := NewForwardRouteMetric()
	if reg != nil {
		reg.MustRegister(routes)
	}
	c.WithForwarders(routing.Target, routing.Dial, routes)
	return true
}
