package sandboxdata

// Live stats (ADR-20261214155209 §2): GET /v1/sandboxes/{id}/stats asks the
// session's node for the VM's samples. It never resumes a paused session
// and never counts as the session's activity.

import (
	"context"
	"net/http"

	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"

	vmmdpb "github.com/onebox-faas/faas/api/proto/onebox/faas/vmmd/v1"
	"github.com/onebox-faas/faas/pkg/api"
)

func (h *Handler) stats(w http.ResponseWriter, r *http.Request) {
	c, ok := h.claims(w, r)
	if !ok {
		return
	}
	dialCtx, cancel := context.WithTimeout(r.Context(), nodeDialTimeout)
	client, closer, ok := h.Nodes.ClientFor(dialCtx, c.NodeID)
	cancel()
	if !ok {
		api.WriteProblem(w, api.NewProblem(http.StatusServiceUnavailable, api.CodeInternal, "Node unreachable",
			"the node running this session is not reachable"))
		return
	}
	defer func() { _ = closer.Close() }()
	resp, err := client.SandboxStats(r.Context(), &vmmdpb.SandboxStatsRequest{Instance: c.InstanceID, SandboxId: c.SandboxID})
	if err != nil {
		api.WriteProblem(w, statsProblem(err))
		return
	}
	writeJSON(w, http.StatusOK, statsView(c.SandboxID, resp))
}

// statsProblem maps a node's refusal: no such VM is a session that is not
// running there now (paused, ended or moved), and an older vmmd samples none.
func statsProblem(err error) *api.Problem {
	switch status.Code(err) {
	case codes.NotFound:
		return api.NewProblem(http.StatusConflict, api.CodeSandboxNotReady, "Sandbox not running",
			"live stats are for a running session; read the session again, or its usage for a paused one")
	case codes.Unimplemented:
		return api.ErrSandboxUnsupported("stats", "the node running this session has no live stats yet")
	}
	return api.NewProblem(http.StatusServiceUnavailable, api.CodeInternal, "Stats unavailable",
		"the session's node did not answer; retry")
}

func statsView(id string, resp *vmmdpb.SandboxStatsResponse) api.SandboxStats {
	out := api.SandboxStats{SandboxID: id, State: api.SandboxStatsRunning, VCPUs: int(resp.GetVcpus()),
		MemoryLimitMB: resp.GetMemoryLimitMb(), IntervalSeconds: int(resp.GetIntervalSeconds()),
		History: make([]api.SandboxStatsSample, 0, len(resp.GetSamples()))}
	if resp.GetFrozen() {
		out.State = api.SandboxStatsFrozen
	}
	for _, s := range resp.GetSamples() {
		out.History = append(out.History, api.SandboxStatsSample{At: s.GetAt().AsTime().UTC(), CPUPercent: s.GetCpuPercent(),
			MemoryBytes: s.GetMemoryBytes(), RxBytes: s.GetRxBytes(), TxBytes: s.GetTxBytes()})
	}
	if n := len(out.History); n > 0 {
		cur := out.History[n-1]
		out.Current = &cur
	}
	if resp.GetDiskAt() != nil {
		out.Disk = &api.SandboxDiskUsage{UsedBytes: resp.GetDiskUsedBytes(), TotalBytes: resp.GetDiskTotalBytes(),
			At: resp.GetDiskAt().AsTime().UTC()}
	}
	return out
}
