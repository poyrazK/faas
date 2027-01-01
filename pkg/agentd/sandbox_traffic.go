package agentd

// adr: 20261228185458 §4 — a web-mode session's traffic log.

import (
	"context"
	"time"

	scheddpb "github.com/onebox-faas/faas/api/proto/onebox/faas/schedd/v1"
	"github.com/onebox-faas/faas/pkg/api"
	agentstore "github.com/onebox-faas/faas/pkg/state/agents"
)

const (
	sandboxTrafficPruneBatch   = 5000
	sandboxTrafficPruneBatches = 10
)

// recordTraffic keeps what vmmd collected of the session's traffic. The log
// is best-effort: a failed write is logged, never fatal to the session.
func (s *Sandboxes) recordTraffic(ctx context.Context, ss *session, f *scheddpb.SandboxRunTraffic) {
	r := agentstore.SandboxTrafficReport{RefusalsDropped: f.GetRefusalsDropped()}
	for _, g := range f.GetGroups() {
		r.Groups = append(r.Groups, agentstore.SandboxTrafficGroup{Minute: time.Unix(g.GetMinuteUnix(), 0), Host: g.GetHost(), Port: int(g.GetPort()),
			Protocol: g.GetProtocol(), Result: g.GetResult(), Connections: g.GetConnections(), BytesUp: g.GetBytesUp(), BytesDown: g.GetBytesDown(), Addresses: g.GetAddresses()})
	}
	for _, e := range f.GetRefusals() {
		r.Refusals = append(r.Refusals, agentstore.SandboxTrafficRefusal{At: time.UnixMilli(e.GetAtUnixMs()), Host: e.GetHost(), Port: int(e.GetPort()),
			Protocol: e.GetProtocol(), Reason: e.GetReason()})
	}
	if err := s.store.RecordSandboxTraffic(ctx, ss.claim.ID, ss.claim.LeaseToken, api.Plan(ss.claim.Plan), r, s.now()); err != nil {
		s.log.Warn("agentd: record sandbox traffic", "sandbox_id", ss.claim.ID, "err", err)
	}
}

// sweepTraffic deletes traffic past its plan's retention, with the log off
// too.
func (s *Sandboxes) sweepTraffic(ctx context.Context) error {
	for range sandboxTrafficPruneBatches {
		n, err := s.store.PruneSandboxTraffic(ctx, sandboxTrafficPruneBatch)
		if err != nil || n < sandboxTrafficPruneBatch {
			return err
		}
	}
	return nil
}
