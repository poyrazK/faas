package fcvm

// adr: 20261228185458 — a session's traffic: what the agent egress gateway
// counted for it, and the lookups vmmd's DNS grant refused.

import (
	"context"
	"errors"
	"log/slog"
	"net/netip"
	"sync"
	"time"

	"github.com/onebox-faas/faas/pkg/agentproxy"
	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/netns"
)

// agentEgressTraffic is the proxy's traffic API (agentproxy.Client). A proxy
// without it leaves the gateway's traffic out of the log.
type agentEgressTraffic interface {
	Traffic(ctx context.Context, addr netip.Addr, ack int64) (agentproxy.TrafficBatch, error)
}

// sandboxLookupRepeat is how long a refused lookup covers its repeats: a
// guest's resolver asks for A and AAAA, and retries.
const sandboxLookupRepeat = 5 * time.Second

// sandboxTrafficLog is what an instance adds to its session's traffic.
type sandboxTrafficLog struct {
	// collecting serialises collections; ack is the gateway's last batch.
	collecting sync.Mutex
	ack        int64

	// flows are the VM's counters at the last collection, and blocked its
	// blocked destinations then; nil before the first of a VM whose start
	// this log does not cover.
	flows   map[netns.EgressFlow]netns.SandboxTrafficFlow
	blocked map[netns.EgressFlow]bool

	// Guarded by Manager.mu.
	refusals []agentproxy.TrafficRefusal
	dropped  int64
	last     map[string]time.Time
}

func newSandboxTrafficLog() *sandboxTrafficLog {
	return &sandboxTrafficLog{ack: agentproxy.TrafficAckAll, last: map[string]time.Time{}}
}

// sandboxTrafficFromBoot is the log of a VM about to start, whose counters
// began at zero, or nil without one. The gateway counts since the VM's
// registration (startGatewayTraffic), so its first batch is new.
func sandboxTrafficFromBoot(req WakeRequest) *sandboxTrafficLog {
	if !req.sandboxTrafficLog || req.sandboxNetwork != api.SandboxNetworkWeb {
		return nil
	}
	l := newSandboxTrafficLog()
	l.ack, l.flows, l.blocked = 0, map[netns.EgressFlow]netns.SandboxTrafficFlow{}, map[netns.EgressFlow]bool{}
	return l
}

// startGatewayTraffic makes the gateway count a VM from before it boots. Its
// answer is nothing, or what an earlier VM of the session left: the first
// collection gets it again.
func (m *Manager) startGatewayTraffic(ctx context.Context, instance string, addr netip.Addr) {
	proxy, ok := m.sandboxTrafficProxy()
	if !ok {
		return
	}
	ctx, cancel := context.WithTimeout(ctx, agentEgressProxyTimeout)
	defer cancel()
	if _, err := proxy.Traffic(ctx, addr, agentproxy.TrafficAckAll); err != nil && !errors.Is(err, agentproxy.ErrNoTraffic) {
		slog.WarnContext(ctx, "sandbox: the traffic log starts with the first report", "instance", instance, "err", err)
	}
}

// refuse records a refused lookup of host. A nil log records nothing. Caller
// holds m.mu.
func (l *sandboxTrafficLog) refuse(host, reason string, at time.Time) {
	if l == nil {
		return
	}
	host = api.SandboxTrafficHost(host)
	key := reason + " " + host
	if t, ok := l.last[key]; ok && at.Sub(t) < sandboxLookupRepeat {
		return
	}
	if len(l.refusals) >= api.SandboxTrafficRefusalsMax {
		l.dropped++
		return
	}
	l.last[key] = at
	l.refusals = append(l.refusals, agentproxy.TrafficRefusal{At: at.UTC(), Host: host, Reason: reason})
}

// CollectSandboxTraffic returns the session's traffic since the last call;
// the first call starts the log. An error leaves the gateway's part for the
// next call and still returns the rest.
func (m *Manager) CollectSandboxTraffic(ctx context.Context, instance string) (agentproxy.TrafficBatch, error) {
	m.mu.Lock()
	inst := m.live[instance]
	if inst == nil || !inst.Net.SandboxWeb {
		m.mu.Unlock()
		return agentproxy.TrafficBatch{}, nil
	}
	if inst.traffic == nil {
		inst.traffic = newSandboxTrafficLog()
	}
	log, addr, nsName := inst.traffic, inst.agentEgressIP, inst.Net.Netns
	m.mu.Unlock()

	log.collecting.Lock()
	defer log.collecting.Unlock()
	var out agentproxy.TrafficBatch
	var err error
	if proxy, ok := m.sandboxTrafficProxy(); ok && addr.IsValid() {
		out, err = log.fromGateway(ctx, proxy, addr)
	}
	flows, blocked, flowErr := m.collectSandboxPorts(ctx, log, nsName)
	err = errors.Join(err, flowErr)
	m.mu.Lock()
	defer m.mu.Unlock()
	now := m.sandboxTrafficNow()
	out.Groups = append(out.Groups, sandboxPortGroups(inst, flows, now)...)
	for _, f := range blocked {
		if f.Protocol == "udp" && (f.Port == 80 || f.Port == 443) && publicSandboxAddr(f.Addr) {
			// HTTP/3, which no name rule opens: the client goes on over TCP,
			// and a refusal here would read as the policy's.
			continue
		}
		if len(out.Refusals)+len(log.refusals) >= api.SandboxTrafficRefusalsMax {
			out.RefusalsDropped++
			continue
		}
		out.Refusals = append(out.Refusals, agentproxy.TrafficRefusal{At: now, Host: sandboxFlowHost(inst, f), Port: int(f.Port), Protocol: f.Protocol, Reason: sandboxBlockedReason(f)})
	}
	out.Refusals = append(out.Refusals, log.refusals...)
	out.RefusalsDropped += log.dropped
	log.refusals, log.dropped = nil, 0
	clear(log.last)
	return out, err
}

// fromGateway asks the gateway for its traffic since the last batch. A batch
// it had to send again holds back what came since, which the second request
// gets: the VM may be about to end. Caller holds l.collecting.
func (l *sandboxTrafficLog) fromGateway(ctx context.Context, proxy agentEgressTraffic, addr netip.Addr) (agentproxy.TrafficBatch, error) {
	var out agentproxy.TrafficBatch
	for again := true; again; {
		callCtx, cancel := context.WithTimeout(ctx, agentEgressProxyTimeout)
		b, err := proxy.Traffic(callCtx, addr, l.ack)
		cancel()
		if errors.Is(err, agentproxy.ErrNoTraffic) {
			// A gateway that restarted or is from before the log.
			return out, nil
		}
		if err != nil {
			return out, err
		}
		again = b.Resent && b.Seq != l.ack
		l.ack = b.Seq
		out.Groups, out.Refusals = append(out.Groups, b.Groups...), append(out.Refusals, b.Refusals...)
		out.RefusalsDropped += b.RefusalsDropped
	}
	return out, nil
}

func (m *Manager) sandboxTrafficProxy() (agentEgressTraffic, bool) {
	if m.agentEgress.cfg == nil {
		return nil, false
	}
	p, ok := m.agentEgress.cfg.Proxy.(agentEgressTraffic)
	return p, ok
}
