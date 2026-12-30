package main

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"net/netip"
	"strings"
	"time"

	"github.com/onebox-faas/faas/pkg/agentproxy"
	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/fcvm"
	"github.com/onebox-faas/faas/pkg/state"
)

// agentEgressRouteTable is the agent tunnel's routing table, the
// agent_egress_client role's faas_agent_egress_route_table.
const agentEgressRouteTable = 51821

// agentEgressConfigFromEnv reads the agent tunnel the vmmd egress drop-in
// declares (ADR-20261117185346): FAAS_AGENT_EGRESS_IFACE and
// FAAS_AGENT_EGRESS_SLICE, this node's slice of the agent tunnel.
func agentEgressConfigFromEnv(getenv func(string) string) (fcvm.AgentEgressConfig, error) {
	iface := strings.TrimSpace(getenv("FAAS_AGENT_EGRESS_IFACE"))
	rawSlice := strings.TrimSpace(getenv("FAAS_AGENT_EGRESS_SLICE"))
	if iface == "" || rawSlice == "" {
		return fcvm.AgentEgressConfig{}, errors.New("vmmd: FAAS_AGENT_EGRESS_GATEWAY=1 needs FAAS_AGENT_EGRESS_IFACE and FAAS_AGENT_EGRESS_SLICE; declare egress.agent_gateway and converge the node")
	}
	if err := validatePublicIface(iface); err != nil {
		return fcvm.AgentEgressConfig{}, fmt.Errorf("vmmd: FAAS_AGENT_EGRESS_IFACE %q invalid: %w", iface, err)
	}
	slice, err := netip.ParsePrefix(rawSlice)
	if err != nil {
		return fcvm.AgentEgressConfig{}, fmt.Errorf("vmmd: FAAS_AGENT_EGRESS_SLICE %q invalid: %w", rawSlice, err)
	}
	cfg := fcvm.AgentEgressConfig{Iface: iface, Slice: slice, Table: agentEgressRouteTable,
		HandshakeMaxAge: time.Duration(api.AgentEgressHandshakeMaxAgeSec) * time.Second}
	// ADR-20261117185346 §4: with the gateway's proxy on, every agent VM is
	// registered with it before boot and renewed at a third of its TTL.
	if raw := strings.TrimSpace(getenv("FAAS_AGENT_EGRESS_PROXY_URL")); raw != "" {
		client, err := agentproxy.NewClient(raw, &http.Client{Timeout: 10 * time.Second})
		if err != nil {
			return fcvm.AgentEgressConfig{}, fmt.Errorf("vmmd: FAAS_AGENT_EGRESS_PROXY_URL: %w", err)
		}
		cfg.Proxy = client
		cfg.ProxyRenewEvery = time.Duration(api.AgentEgressRegistrationTTLSec) * time.Second / 3
	}
	// ADR-20261213134629 amendment 2026-12-18: the tunnel carries IPv6 too.
	// main keeps it off when the node has no tenant IPv6.
	cfg.IPv6 = strings.TrimSpace(getenv("FAAS_AGENT_EGRESS_IPV6")) == "1"
	return cfg, nil
}

// agentDedicatedEgressFromEnv is the node-placed agent gateway dedicated
// sandbox egress addresses are routed into (ADR-20261220090000 §5): its
// namespace and uplink, which the vmmd egress drop-in declares on a node
// running the gateway. A node without them refuses dedicated sessions (nil).
func agentDedicatedEgressFromEnv(getenv func(string) string, publicIface, uplinkIface, uplinkCIDR string) (*fcvm.AgentDedicatedEgress, error) {
	ns := strings.TrimSpace(getenv("FAAS_AGENT_GATEWAY_NETNS"))
	peer := strings.TrimSpace(getenv("FAAS_AGENT_GATEWAY_UPLINK_PEER_IFACE"))
	if ns == "" || peer == "" || uplinkIface == "" || uplinkCIDR == "" || publicIface == "" {
		return nil, nil
	}
	host, err := netip.ParsePrefix(uplinkCIDR)
	if err != nil || !host.Addr().Is4() || host.Bits() != 30 {
		return nil, fmt.Errorf("vmmd: FAAS_AGENT_GATEWAY_UPLINK_CIDR %q must be the host's address in an IPv4 /30", uplinkCIDR)
	}
	// The /30's other host address is the namespace's end of the uplink.
	first := host.Masked().Addr().Next()
	peerAddr := first
	if host.Addr() == first {
		peerAddr = first.Next()
	}
	d := &fcvm.AgentDedicatedEgress{Netns: ns, HostIface: uplinkIface, PeerIface: peer, PeerAddr: peerAddr, PublicIface: publicIface}
	return d, nil
}

// dedicatedEgressCheck answers nil only when ip is accountID's dedicated
// sandbox egress address on nodeID, as the inventory holds it now.
func dedicatedEgressCheck(inventory state.SandboxStaticEgressStore, nodeID string) func(context.Context, string, netip.Addr) error {
	return func(ctx context.Context, accountID string, ip netip.Addr) error {
		addrs, err := inventory.SandboxStaticEgressAddresses(ctx, accountID)
		if err != nil {
			return fmt.Errorf("read dedicated egress inventory: %w", err)
		}
		for _, a := range addrs {
			if a.Kind == state.StaticEgressKindSandboxDedicated && a.IP == ip && a.NodeID == nodeID {
				return nil
			}
		}
		return fmt.Errorf("%s is not this account's dedicated egress address on this node", ip)
	}
}

// withAgentEdge has a node-placed gateway's proxy call the platform's own
// edge from one address per sandbox (ADR-20261230090000). It needs the
// gateway's namespace, its proxy and a public entry address.
func withAgentEdge(cfg *fcvm.AgentEgressConfig, edges []netip.Addr) {
	client, ok := cfg.Proxy.(*agentproxy.Client)
	edges = agentproxy.EdgeAddrs(edges)
	if !ok || cfg.Dedicated == nil || len(edges) == 0 {
		return
	}
	client.EdgeAddrs = edges
	cfg.Dedicated.EdgeSources = agentproxy.EdgeSources
}
