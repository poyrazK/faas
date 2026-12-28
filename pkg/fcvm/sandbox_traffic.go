package fcvm

// adr: 20261228185458 — a session's traffic: what the agent egress gateway
// counted for it, and the lookups vmmd's DNS grant refused.

import (
	"context"
	"errors"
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
	// blocked destinations then; nil before the first.
	flows   map[netns.EgressFlow]netns.SandboxTrafficFlow
	blocked map[netns.EgressFlow]bool

	// Guarded by Manager.mu.
	refusals []agentproxy.TrafficRefusal
	dropped  int64
	last     map[string]time.Time
}

// refuse records a refused lookup of host. A nil log records nothing. Caller
// holds m.mu.
func (l *sandboxTrafficLog) refuse(host, reason string, at time.Time) {
	if l == nil {
		return
	}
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
		inst.traffic = &sandboxTrafficLog{ack: agentproxy.TrafficAckAll, last: map[string]time.Time{}}
	}
	log, addr, nsName := inst.traffic, inst.agentEgressIP, inst.Net.Netns
	m.mu.Unlock()

	log.collecting.Lock()
	defer log.collecting.Unlock()
	var out agentproxy.TrafficBatch
	var err error
	if proxy, ok := m.sandboxTrafficProxy(); ok && addr.IsValid() {
		callCtx, cancel := context.WithTimeout(ctx, agentEgressProxyTimeout)
		out, err = proxy.Traffic(callCtx, addr, log.ack)
		cancel()
		switch {
		case errors.Is(err, agentproxy.ErrNoTraffic):
			// A gateway that restarted or is from before the log.
			err = nil
		case err == nil:
			log.ack = out.Seq
		}
	}
	flows, blocked, flowErr := m.collectSandboxPorts(ctx, log, nsName)
	err = errors.Join(err, flowErr)
	m.mu.Lock()
	defer m.mu.Unlock()
	now := m.sandboxTrafficNow()
	out.Groups = append(out.Groups, sandboxPortGroups(inst, flows, now)...)
	for _, f := range blocked {
		if len(out.Refusals)+len(log.refusals) >= api.SandboxTrafficRefusalsMax {
			out.RefusalsDropped++
			continue
		}
		out.Refusals = append(out.Refusals, agentproxy.TrafficRefusal{At: now, Host: sandboxFlowHost(inst, f), Port: int(f.Port), Reason: sandboxBlockedReason(f)})
	}
	out.Refusals = append(out.Refusals, log.refusals...)
	out.RefusalsDropped += log.dropped
	log.refusals, log.dropped = nil, 0
	clear(log.last)
	return out, err
}

func (m *Manager) sandboxTrafficProxy() (agentEgressTraffic, bool) {
	if m.agentEgress.cfg == nil {
		return nil, false
	}
	p, ok := m.agentEgress.cfg.Proxy.(agentEgressTraffic)
	return p, ok
}
