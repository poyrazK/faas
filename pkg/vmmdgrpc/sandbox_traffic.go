package vmmdgrpc

// adr: 20261228185458 §4 — a session's traffic goes out on its stream each
// minute and once more before the stream ends.

import (
	"cmp"
	"context"
	"time"

	vmmdpb "github.com/onebox-faas/faas/api/proto/onebox/faas/vmmd/v1"
	"github.com/onebox-faas/faas/pkg/agentproxy"
	"github.com/onebox-faas/faas/pkg/api"
)

// sandboxTrafficVMM collects a session's traffic. *fcvm.Manager implements
// it; a VMM without it reports none.
type sandboxTrafficVMM interface {
	CollectSandboxTraffic(ctx context.Context, instance string) (agentproxy.TrafficBatch, error)
}

// sandboxTraffic is a session's traffic reporting. Only the stream's loop
// uses busy; ready carries the one collection in flight to it.
type sandboxTraffic struct {
	busy  bool
	ready chan agentproxy.TrafficBatch
}

func newSandboxTraffic() *sandboxTraffic {
	return &sandboxTraffic{ready: make(chan agentproxy.TrafficBatch, 1)}
}

// trafficReady is the finished collection's channel, or nil without the log.
func (a *sandboxActivity) trafficReady() <-chan agentproxy.TrafficBatch {
	if a.traffic == nil {
		return nil
	}
	return a.traffic.ready
}

// startSandboxTraffic starts the session's log and ticks for its reports.
func (s *Server) startSandboxTraffic(ctx context.Context, instance string, act *sandboxActivity) (<-chan time.Time, func()) {
	if act.traffic == nil {
		return nil, func() {}
	}
	if act.traffic.busy {
		// The last stream broke with a collection in flight.
		act.traffic = newSandboxTraffic()
	}
	s.collectSandboxTraffic(ctx, instance, act)
	t := time.NewTicker(time.Duration(api.SandboxTrafficReportSec) * time.Second)
	return t.C, t.Stop
}

// collectSandboxTraffic collects in the background, one at a time, so a slow
// gateway never holds up the session's frames.
func (s *Server) collectSandboxTraffic(ctx context.Context, instance string, act *sandboxActivity) {
	vmm, ok := s.vmm.(sandboxTrafficVMM)
	if !ok || act.traffic == nil || act.traffic.busy {
		return
	}
	act.traffic.busy = true
	ready := act.traffic.ready
	go func() { ready <- s.takeSandboxTraffic(ctx, vmm, instance) }()
}

func (s *Server) takeSandboxTraffic(ctx context.Context, vmm sandboxTrafficVMM, instance string) agentproxy.TrafficBatch {
	b, err := vmm.CollectSandboxTraffic(ctx, instance)
	if err != nil && ctx.Err() == nil {
		s.log.Warn("sandbox: traffic not collected; the next report has it", "instance", instance, "err", err)
	}
	return b
}

// flushSandboxTraffic sends what is left before the stream or the VM ends.
func (s *Server) flushSandboxTraffic(ctx context.Context, stream vmmdpb.Vmmd_RunSandboxServer, instance string, act *sandboxActivity) error {
	vmm, ok := s.vmm.(sandboxTrafficVMM)
	if !ok || act.traffic == nil {
		return nil
	}
	if act.traffic.busy {
		act.traffic.busy = false
		if ev := sandboxTrafficEvent(<-act.traffic.ready); ev != nil {
			if err := stream.Send(ev); err != nil {
				return err
			}
		}
	}
	if ev := sandboxTrafficEvent(s.takeSandboxTraffic(ctx, vmm, instance)); ev != nil {
		return stream.Send(ev)
	}
	return nil
}

// sandboxTrafficEvent is b's frame, or nil when it is empty.
func sandboxTrafficEvent(b agentproxy.TrafficBatch) *vmmdpb.RunSandboxEvent {
	if len(b.Groups) == 0 && len(b.Refusals) == 0 && b.RefusalsDropped == 0 {
		return nil
	}
	f := &vmmdpb.RunSandboxTraffic{RefusalsDropped: b.RefusalsDropped}
	for _, g := range b.Groups {
		f.Groups = append(f.Groups, &vmmdpb.RunSandboxTrafficGroup{MinuteUnix: g.Minute.Unix(), Host: g.Host,
			Port:     int32(g.Port), //nolint:gosec // G115: a TCP port.
			Protocol: cmp.Or(g.Protocol, "tcp"), Result: g.Result, Connections: g.Connections, BytesUp: g.BytesUp, BytesDown: g.BytesDown})
	}
	for _, r := range b.Refusals {
		f.Refusals = append(f.Refusals, &vmmdpb.RunSandboxTrafficRefusal{AtUnixMs: r.At.UnixMilli(), Host: r.Host,
			Port:   int32(r.Port), //nolint:gosec // G115: a TCP port.
			Reason: r.Reason})
	}
	return &vmmdpb.RunSandboxEvent{Frame: &vmmdpb.RunSandboxEvent_Traffic{Traffic: f}}
}
