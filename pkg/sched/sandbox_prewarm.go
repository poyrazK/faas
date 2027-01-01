package sched

// Pre-captured warm sandbox snapshots (ADR-20261128180407 amendment 2 §5).
// A session's warm snapshot is otherwise captured only after the shape's
// first session on a node has cold-booted (amendment 7), so every first session of
// a shape on a node, and after a release that changes the base, cold-boots. The operator lists the shapes worth
// keeping warm; schedd captures each on each active agent-pool node whose
// slot is empty, at start and every SandboxPrewarmEverySec. A capture is
// admitted like a session pinned to its node, so a node without room is
// skipped and a capture never displaces a session; it runs only while the
// node's admitted RAM stays within SandboxPrewarmMaxResidencyPct, since it
// holds its reservation until the capture ends. schedds do not elect a
// leader, so the operator sets the prewarm list on one agent-run schedd; the
// salt in each capture's instance ID keeps a second one from clashing.

import (
	"context"
	"crypto/sha256"
	"fmt"
	"log/slog"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/state"
)

// SandboxPrewarmShape is one shape to keep warm on every agent-pool node.
// Base is a SandboxBases name, empty for the agent base. Browser is the
// agent base's browser shape (ADR-20261116182615 §2), which only browser
// sessions restore, and Docker its Docker shape (ADR-20261207161113 §13).
type SandboxPrewarmShape struct {
	Base    string
	Browser bool
	Docker  bool
	RAMMB   int
	VCPU    int
	Network string
}

// sandboxPrewarmAccount is the account a pre-capture boots under: platform
// snapshots (the sandbox-preset namespace) belong to no tenant.
const sandboxPrewarmAccount = "00000000-0000-0000-0000-000000000000"

// ParseSandboxPrewarm reads FAAS_SCHEDD_SANDBOX_PREWARM: comma-separated
// base:ram_mb:vcpu:network shapes, base "agent" for the agent base and
// "browser" or "docker" for browser or Docker sessions on it.
func ParseSandboxPrewarm(s string) ([]SandboxPrewarmShape, error) {
	var out []SandboxPrewarmShape
	for _, item := range strings.Split(s, ",") {
		item = strings.TrimSpace(item)
		if item == "" {
			continue
		}
		parts := strings.Split(item, ":")
		if len(parts) != 4 {
			return nil, fmt.Errorf("sched: prewarm shape %q is not base:ram_mb:vcpu:network", item)
		}
		ram, err1 := strconv.Atoi(parts[1])
		vcpu, err2 := strconv.Atoi(parts[2])
		switch {
		case err1 != nil || ram < api.AgentRunRAMMBMin || ram%api.AgentRunRAMMBMin != 0 || ram > api.SandboxEphemeralRAMMBBound:
			return nil, fmt.Errorf("sched: prewarm shape %q: ram_mb must be a multiple of %d up to %d", item, api.AgentRunRAMMBMin, api.SandboxEphemeralRAMMBBound)
		case err2 != nil || vcpu < 1 || vcpu > api.SandboxEphemeralVCPUBound:
			return nil, fmt.Errorf("sched: prewarm shape %q: vcpu must be 1 to %d", item, api.SandboxEphemeralVCPUBound)
		}
		switch parts[3] {
		case api.SandboxNetworkNone, api.SandboxNetworkRegistries, api.SandboxNetworkWeb:
		default:
			return nil, fmt.Errorf("sched: prewarm shape %q: network must be none, registries or web", item)
		}
		shape := SandboxPrewarmShape{Base: parts[0], RAMMB: ram, VCPU: vcpu, Network: parts[3]}
		switch shape.Base {
		case "agent":
			shape.Base = ""
		case "browser":
			shape.Base, shape.Browser = "", true
			if ram < api.SandboxBrowserRAMMBMin {
				return nil, fmt.Errorf("sched: prewarm shape %q: a browser session has at least %d MB", item, api.SandboxBrowserRAMMBMin)
			}
		case "docker":
			shape.Base, shape.Docker = "", true
			if ram < api.SandboxDockerRAMMBMin {
				return nil, fmt.Errorf("sched: prewarm shape %q: a Docker session has at least %d MB", item, api.SandboxDockerRAMMBMin)
			}
		}
		out = append(out, shape)
	}
	return out, nil
}

// prewarmSpec is the capture spec of shape on a node: the drives and
// machine a preset session of that shape boots with, under the platform
// account.
func (r *AgentRunner) prewarmSpec(shape SandboxPrewarmShape) (SandboxSpec, bool) {
	baseKey, err := r.sandboxBaseKey(SandboxAdmission{Base: shape.Base, Browser: shape.Browser})
	if err != nil {
		return SandboxSpec{}, false
	}
	id := r.captureVMID(fmt.Sprintf("%s\x00%d\x00%d\x00%s\x00%t\x00%t", shape.Base, shape.RAMMB, shape.VCPU, shape.Network, shape.Browser, shape.Docker))
	return SandboxSpec{Instance: SandboxInstanceID(id), SandboxID: id, AccountID: sandboxPrewarmAccount, Plan: api.PlanScale,
		BaseKey: baseKey, LayerKey: r.cfg.SandboxLayerKey, VCPU: shape.VCPU, MemSizeMiB: shape.RAMMB,
		CPUMillicores: shape.VCPU * 1000, Network: shape.Network, Browser: shape.Browser, Docker: shape.Docker}, true
}

// PrewarmSandboxesOnce captures each listed shape on each active agent-pool
// node whose slot is empty, one at a time, and returns how many it
// captured. A node without room for the capture is skipped until the next
// pass.
func (r *AgentRunner) PrewarmSandboxesOnce(ctx context.Context) int {
	if !r.cfg.SandboxSnapshots || len(r.cfg.SandboxPrewarm) == 0 {
		return 0
	}
	nodes := agentPoolNodes(r.engine.activeNodesForCPU(ctx), r.pool)
	captured := 0
	for _, shape := range r.cfg.SandboxPrewarm {
		spec, ok := r.prewarmSpec(shape)
		if !ok {
			slog.Default().Warn("sched: prewarm shape names a base this schedd does not enable", "base", shape.Base)
			continue
		}
		large := SandboxAdmission{RAMMB: shape.RAMMB, VCPU: shape.VCPU}.large()
		for _, node := range nodes {
			if ctx.Err() != nil {
				return captured
			}
			if large && !r.largePool[node.ID] && !r.largePool[node.Name] ||
				shape.Base != "" && !r.basePool[node.ID] && !r.basePool[node.Name] {
				continue
			}
			if r.prewarmNode(ctx, node, spec) {
				captured++
			}
		}
	}
	return captured
}

// prewarmNode captures spec on node unless its slot holds the shape or a
// capture of it runs.
func (r *AgentRunner) prewarmNode(ctx context.Context, node state.ComputeNode, spec SandboxSpec) bool {
	slot := r.sandboxShape(node.ID, spec)
	if r.sandboxSnapshotFor(slot, spec) != nil || !r.captureHasHeadroom(node, spec) || !r.claimSandboxCapture(ctx, slot, spec) {
		return false
	}
	placement, release, ok := r.admitCapture(ctx, node.ID, spec, slot)
	if !ok {
		return false
	}
	r.captureSandbox(ctx, placement, spec, slot, release)
	return r.sandboxSnapshotFor(slot, spec) != nil
}

// captureHasHeadroom is prewarmHasHeadroom for spec's capture on node.
func (r *AgentRunner) captureHasHeadroom(node state.ComputeNode, spec SandboxSpec) bool {
	// Bookings understate a node whose sessions book below ram_mb + 8
	// (sandbox measured charge): the admission figure counts their charge.
	used := max(r.engine.Ledger().ResidentRAMForNode(node.ID), r.engine.Ledger().AdmissionUsedMB(node.ID))
	return prewarmHasHeadroom(used, node.AdmissionCeilingMB, spec.MemSizeMiB)
}

// admitCapture reserves the claimed capture of spec on nodeID, and gives the
// claim back when the node has no room.
func (r *AgentRunner) admitCapture(ctx context.Context, nodeID string, spec SandboxSpec, slot sandboxSnapshotShape) (AgentRunPlacement, func(), bool) {
	req := Request{Instance: spec.Instance, Plan: spec.Plan, RAMMB: spec.MemSizeMiB, VCPU: spec.VCPU,
		CPUMillicores: spec.CPUMillicores, agentPool: map[string]bool{nodeID: true}}
	if spec.BaseKey != r.cfg.BaseKey {
		req.basePool = r.basePool
	}
	placement, release, err := r.admit(ctx, req)
	if err != nil {
		r.snapMu.Lock()
		delete(r.sandboxCapturing, slot)
		r.snapMu.Unlock()
		slog.Default().Debug("sched: sandbox capture skipped a node without room", "node", nodeID, "err", err)
		return AgentRunPlacement{}, nil, false
	}
	return placement, release, true
}

// captureBootedSandbox starts capturing a cold-booted session's shape while
// the session runs, in a VM and under a reservation of its own, so sessions
// that start before it ends restore too. It reports whether a capture started:
// on a node without room to spare none does, and the session's end captures
// the shape under the session's reservation.
func (r *AgentRunner) captureBootedSandbox(ctx context.Context, nodeID string, shape sandboxSnapshotShape, spec SandboxSpec) bool {
	nodes := r.engine.activeNodesForCPU(ctx)
	i := slices.IndexFunc(nodes, func(n state.ComputeNode) bool { return n.ID == nodeID })
	if i < 0 || !r.captureHasHeadroom(nodes[i], spec) {
		return false
	}
	target, claimed := r.claimSessionCapture(ctx, shape, spec)
	if !claimed {
		return false
	}
	id := r.captureVMID("booted\x00" + spec.SandboxID)
	spec.Instance, spec.SandboxID = SandboxInstanceID(id), id
	placement, release, ok := r.admitCapture(ctx, nodeID, spec, target)
	if ok {
		go r.captureSandbox(context.WithoutCancel(ctx), placement, spec, target, release)
	}
	return ok
}

// captureVMID names a capture's VM, a UUID like a session's. The process's
// salt keeps two schedds' captures of one shape on one node from booting the
// same instance (amendment 2 §5).
func (r *AgentRunner) captureVMID(what string) string {
	h := fmt.Sprintf("%x", sha256.Sum256([]byte(r.prewarmSalt+"\x00"+what)))
	return h[:8] + "-" + h[8:12] + "-" + h[12:16] + "-" + h[16:20] + "-" + h[20:32]
}

// prewarmHasHeadroom reports whether a capture of ramMB keeps the node's
// admitted RAM within SandboxPrewarmMaxResidencyPct of its ceiling: a capture
// holds its reservation for up to sandboxCaptureTimeout, so it runs
// only where sessions arriving meanwhile still find room.
func prewarmHasHeadroom(residentMB, ceilingMB, ramMB int) bool {
	return ceilingMB > 0 && (residentMB+api.BillableRAMMB(ramMB))*100 <= ceilingMB*api.SandboxPrewarmMaxResidencyPct
}

// prewarmShapes are the listed shapes' slots, with no node.
func (r *AgentRunner) prewarmShapes() map[sandboxSnapshotShape]bool {
	out := map[sandboxSnapshotShape]bool{}
	for _, shape := range r.cfg.SandboxPrewarm {
		if spec, ok := r.prewarmSpec(shape); ok {
			out[r.sandboxShape("", spec)] = true
		}
	}
	return out
}

func anyNode(shape sandboxSnapshotShape) sandboxSnapshotShape {
	shape.node = ""
	return shape
}

// sandboxSnapshotRetryEvery is how soon recorded slots a node did not check
// are asked about again.
const sandboxSnapshotRetryEvery = time.Minute

// RunSandboxPrewarm settles the recorded slots, keeps the listed shapes warm,
// and deletes retired captures, until ctx ends.
func (r *AgentRunner) RunSandboxPrewarm(ctx context.Context) {
	if !r.cfg.SandboxSnapshots || r.cfg.SandboxSnapshotStore == nil && len(r.cfg.SandboxPrewarm) == 0 {
		return
	}
	for {
		restored, pending := r.SettleSandboxSnapshots(ctx)
		if restored > 0 {
			slog.Default().Info("sched: took back recorded sandbox snapshots", "restored", restored)
		}
		if n := r.PrewarmSandboxesOnce(ctx); n > 0 {
			slog.Default().Info("sched: prewarmed sandbox snapshots", "captured", n)
		}
		r.ReapSandboxSnapshots(ctx)
		wait := time.Duration(api.SandboxPrewarmEverySec) * time.Second
		if pending {
			wait = sandboxSnapshotRetryEvery
		}
		select {
		case <-ctx.Done():
			return
		case <-time.After(wait):
		}
	}
}
