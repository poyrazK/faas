package fcvm

// adr: 20261228185458 §3 — a session's traffic on ports other than 80 and
// 443, from its namespace's counters, and what its firewall blocked.

import (
	"cmp"
	"context"
	"errors"
	"net/netip"
	"slices"
	"time"

	"github.com/onebox-faas/faas/pkg/agentproxy"
	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/netns"
)

// sandboxPortLists reads a namespace's traffic counters and blocked
// destinations; tests replace it.
type sandboxPortLists struct {
	traffic func(context.Context, string) ([]netns.SandboxTrafficFlow, error)
	blocked func(context.Context, string) ([]netns.EgressFlow, error)
	now     func() time.Time
}

func (m *Manager) sandboxTrafficNow() time.Time {
	if m.sandboxPorts.now != nil {
		return m.sandboxPorts.now().UTC()
	}
	return time.Now().UTC()
}

// collectSandboxPorts returns how the counters grew since the last call, and
// the destinations blocked since. The first call only takes their state: a
// session's log starts with its VM, or continues one an earlier vmmd kept.
// Caller holds log.collecting.
func (m *Manager) collectSandboxPorts(ctx context.Context, log *sandboxTrafficLog, nsName string) ([]netns.SandboxTrafficFlow, []netns.EgressFlow, error) {
	if nsName == "" {
		return nil, nil, nil
	}
	traffic, blocks := netns.ListSandboxTrafficInNetns, netns.ListEgressDropsInNetns
	if m.sandboxPorts.traffic != nil {
		traffic = m.sandboxPorts.traffic
	}
	if m.sandboxPorts.blocked != nil {
		blocks = m.sandboxPorts.blocked
	}
	ctx, cancel := context.WithTimeout(ctx, agentEgressProxyTimeout)
	defer cancel()
	var grown []netns.SandboxTrafficFlow
	flows, flowErr := traffic(ctx, nsName)
	if flowErr == nil {
		next := make(map[netns.EgressFlow]netns.SandboxTrafficFlow, len(flows))
		for _, f := range flows {
			next[f.EgressFlow] = f
			if log.flows == nil {
				continue
			}
			was := log.flows[f.EgressFlow]
			d := netns.SandboxTrafficFlow{EgressFlow: f.EgressFlow, Connections: grownBy(was.Connections, f.Connections),
				BytesUp: grownBy(was.BytesUp, f.BytesUp), BytesDown: grownBy(was.BytesDown, f.BytesDown)}
			if d.Connections+d.BytesUp+d.BytesDown > 0 {
				grown = append(grown, d)
			}
		}
		log.flows = next
	}
	var newly []netns.EgressFlow
	drops, dropErr := blocks(ctx, nsName)
	if dropErr == nil {
		next := make(map[netns.EgressFlow]bool, len(drops))
		for _, f := range drops {
			if next[f] = true; log.blocked != nil && !log.blocked[f] {
				newly = append(newly, f)
			}
		}
		log.blocked = next
	}
	return grown, newly, errors.Join(flowErr, dropErr)
}

// grownBy is a counter's growth; one below its last value started again.
func grownBy(was, is int64) int64 {
	if is < was {
		return is
	}
	return is - was
}

// sandboxPortGroups groups flows by host, port and protocol in now's minute.
// Private addresses are the platform's own services, such as its resolver.
// Groups past api.SandboxTrafficHostsPerMinute join one without a host or port.
// Caller holds m.mu.
func sandboxPortGroups(inst *Instance, flows []netns.SandboxTrafficFlow, now time.Time) []agentproxy.TrafficGroup {
	type key struct {
		host, protocol string
		port           uint16
	}
	groups := map[key]*agentproxy.TrafficGroup{}
	for _, f := range flows {
		if !publicSandboxAddr(f.Addr) {
			continue
		}
		k := key{sandboxFlowHost(inst, f.EgressFlow), f.Protocol, f.Port}
		g := groups[k]
		if g == nil && len(groups) >= api.SandboxTrafficHostsPerMinute {
			k = key{protocol: f.Protocol}
			g = groups[k]
		}
		if g == nil {
			g = &agentproxy.TrafficGroup{Minute: now.Truncate(time.Minute), Host: k.host, Port: int(k.port), Protocol: f.Protocol, Result: api.SandboxTrafficAllowed}
			groups[k] = g
		}
		g.Connections, g.BytesUp, g.BytesDown = g.Connections+f.Connections, g.BytesUp+f.BytesUp, g.BytesDown+f.BytesDown
		if k.host != "" && k.host != f.Addr.String() {
			g.Addresses = agentproxy.AddTrafficAddress(g.Addresses, f.Addr)
		}
	}
	out := make([]agentproxy.TrafficGroup, 0, len(groups))
	for _, g := range groups {
		out = append(out, *g)
	}
	slices.SortFunc(out, func(a, b agentproxy.TrafficGroup) int {
		return cmp.Or(cmp.Compare(a.Host, b.Host), cmp.Compare(a.Port, b.Port), cmp.Compare(a.Protocol, b.Protocol))
	})
	return out
}

func publicSandboxAddr(a netip.Addr) bool {
	return a.IsGlobalUnicast() && !a.IsPrivate()
}

// sandboxFlowHost is the name the session resolved f's address to, or the
// address when it resolved none or several names to it. UDP opens by address
// only, so its flows show the address.
func sandboxFlowHost(inst *Instance, f netns.EgressFlow) string {
	names := inst.sandboxGrantNames[f.Addr.Unmap()]
	if len(names) == 1 && f.Protocol != "udp" {
		for name := range names {
			if name != sandboxGrantNamesOverflow {
				return name
			}
		}
	}
	return f.Addr.String()
}

// sandboxBlockedReason says who blocked f: the platform's own denies, or the
// session's policy, which holds every address it did not resolve or list.
func sandboxBlockedReason(f netns.EgressFlow) string {
	if !publicSandboxAddr(f.Addr) || f.Port == 25 || f.Port == 465 || f.Port == 587 {
		return SandboxWebRefusedPlatform
	}
	return SandboxWebRefusedPolicy
}
