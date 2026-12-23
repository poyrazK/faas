package sched

// Warm sandbox snapshots in the store (ADR-20261128180407 amendment 3), so a
// schedd restart keeps them. Every capture has object keys of its own and a
// row that lives from before its first object is written until its last is
// deleted. A slot has one live row across all schedds, which is the claim to
// capture it: a slot whose recorded snapshot is not checked yet is not empty.

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"math/rand/v2"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/google/uuid"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/state"
	agentstore "github.com/onebox-faas/faas/pkg/state/agents"
)

// SandboxSnapshotStore records warm session snapshots. *agentstore.Store
// implements it and documents the methods.
type SandboxSnapshotStore interface {
	SandboxWarmSnapshots(ctx context.Context, limit int) ([]agentstore.SandboxWarmSnapshot, error)
	BeginSandboxWarmSnapshot(ctx context.Context, w agentstore.SandboxWarmSnapshot) (bool, error)
	FinishSandboxWarmSnapshot(ctx context.Context, captureID, fcVersion string, memBytes int64) (bool, error)
	RetireSandboxWarmSnapshot(ctx context.Context, captureID string) error
	TouchSandboxWarmSnapshot(ctx context.Context, captureID string) error
	RetiredSandboxWarmSnapshots(ctx context.Context, abandoned, grace time.Duration, limit int) ([]agentstore.SandboxWarmSnapshot, error)
	DeleteSandboxWarmSnapshot(ctx context.Context, captureID string) error
}

const (
	sandboxSnapshotStoreTimeout = 10 * time.Second
	// sandboxSnapshotCheckTimeout bounds one node's answer: the first check
	// after a release may hash the node's kernel and base (22 s for a 3 GB
	// base on the metal test host). sandboxSnapshotSettleTimeout bounds a
	// whole pass, so prewarm never waits longer for it.
	sandboxSnapshotCheckTimeout  = time.Minute
	sandboxSnapshotSettleTimeout = 2 * time.Minute
	// sandboxSnapshotTouchEvery is how often a snapshot in use says so.
	sandboxSnapshotTouchEvery = time.Hour
	// sandboxSnapshotGrace is how long a retired capture's objects stay for
	// restores that already chose it.
	sandboxSnapshotGrace = 10 * time.Minute
	// sandboxSnapshotAbandoned is past the longest capture
	// (sandboxDesktopCaptureTimeout) and its last store write.
	sandboxSnapshotAbandoned = 10 * time.Minute
	// sandboxSnapshotReapBatch bounds a pass, which leaves a node alone after
	// sandboxSnapshotReapFailures failed deletes.
	sandboxSnapshotReapBatch    = 100
	sandboxSnapshotReapFailures = 3
	// sandboxSnapshotDeleteTimeout bounds one capture's object deletes.
	sandboxSnapshotDeleteTimeout = 30 * time.Second
)

// beginSandboxCapture names a capture and claims its slot in the store. It
// reports false when the slot is taken there.
func (r *AgentRunner) beginSandboxCapture(ctx context.Context, shape sandboxSnapshotShape, driveKey, namespace string) (string, bool, error) {
	slot := sandboxSlotID(shape)
	if r.cfg.SandboxSnapshotStore == nil {
		return slot, true, nil
	}
	captureID := strings.ReplaceAll(uuid.NewString(), "-", "")
	key := state.SnapshotCaptureMemKey(namespace, "", captureID)
	platform := ""
	for _, node := range r.engine.activeNodesForCPU(ctx) {
		if node.ID == shape.node {
			platform = state.SnapshotCPUPlatform(node.CPUTemplate, node.CPUModel)
		}
	}
	ctx, cancel := context.WithTimeout(ctx, sandboxSnapshotStoreTimeout)
	defer cancel()
	began, err := r.cfg.SandboxSnapshotStore.BeginSandboxWarmSnapshot(ctx, agentstore.SandboxWarmSnapshot{
		CaptureID: captureID, SlotID: slot, NodeID: shape.node, AccountID: shape.account, BaseKey: shape.base, DriveID: shape.drive,
		DriveKey: driveKey, VCPU: shape.vcpu, RAMMB: shape.memMiB, CPUMillicores: shape.cpuMilli, Network: shape.network,
		Browser: shape.browser, Docker: shape.docker, CPUPlatform: platform, StorageKey: key, VMStateStorageKey: state.SnapshotVMStateKey(state.Snapshot{StorageKey: key}),
	})
	if err != nil {
		return "", false, fmt.Errorf("sched: claim sandbox snapshot slot: %w", err)
	}
	return captureID, began, nil
}

// finishSandboxCapture makes the capture restorable by any schedd. One it
// cannot record is not used here either, since its objects would be deleted
// as abandoned.
func (r *AgentRunner) finishSandboxCapture(ctx context.Context, captureID string, snap *AgentRunSnapshot) error {
	if r.cfg.SandboxSnapshotStore == nil {
		return nil
	}
	ctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), sandboxSnapshotStoreTimeout)
	defer cancel()
	ready, err := r.cfg.SandboxSnapshotStore.FinishSandboxWarmSnapshot(ctx, captureID, snap.FCVersion, snap.MemBytes)
	if err != nil {
		return fmt.Errorf("sched: record sandbox snapshot: %w", err)
	}
	if !ready {
		return errors.New("sched: the sandbox snapshot was retired while it was captured")
	}
	return nil
}

// retireSandboxSnapshot frees a capture's slot in the store and leaves its
// objects to ReapSandboxSnapshots. If the write fails the row stays: a ready
// one is checked again by the next pass, a running one becomes abandoned.
func (r *AgentRunner) retireSandboxSnapshot(ctx context.Context, captureID string) {
	if r.cfg.SandboxSnapshotStore == nil {
		return
	}
	ctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), sandboxSnapshotStoreTimeout)
	defer cancel()
	if err := r.cfg.SandboxSnapshotStore.RetireSandboxWarmSnapshot(ctx, captureID); err != nil {
		slog.Default().Warn("sched: sandbox snapshot not retired", "capture", captureID, "err", err)
	}
}

func (r *AgentRunner) touchSandboxSnapshot(ctx context.Context, captureID string) {
	if r.cfg.SandboxSnapshotStore == nil {
		return
	}
	ctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), sandboxSnapshotStoreTimeout)
	defer cancel()
	if err := r.cfg.SandboxSnapshotStore.TouchSandboxWarmSnapshot(ctx, captureID); err != nil {
		slog.Default().Debug("sched: sandbox snapshot use not recorded", "capture", captureID, "err", err)
	}
}

func recordedSandboxShape(rec agentstore.SandboxWarmSnapshot) sandboxSnapshotShape {
	return sandboxSnapshotShape{node: rec.NodeID, base: rec.BaseKey, drive: rec.DriveID, account: rec.AccountID,
		vcpu: rec.VCPU, memMiB: rec.RAMMB, cpuMilli: rec.CPUMillicores, network: rec.Network, browser: rec.Browser, docker: rec.Docker}
}

// SettleSandboxSnapshots retires the recorded snapshots no session should
// restore again, and takes back those this process does not hold once their
// node confirms they still restore there. Nodes are asked in parallel, the
// listed prewarm shapes first. It returns how many it took back, and whether
// some answer is still missing.
func (r *AgentRunner) SettleSandboxSnapshots(ctx context.Context) (restored int, pending bool) {
	if !r.cfg.SandboxSnapshots || r.cfg.SandboxSnapshotStore == nil {
		return 0, false
	}
	router, ok := r.router.(snapshotBackingRouter)
	if !ok {
		return 0, false
	}
	ctx, cancel := context.WithTimeout(ctx, sandboxSnapshotSettleTimeout)
	defer cancel()
	records, err := r.cfg.SandboxSnapshotStore.SandboxWarmSnapshots(ctx, 2*api.SandboxWarmSnapshotsMax)
	if err != nil {
		slog.Default().Warn("sched: read recorded sandbox snapshots", "err", err)
		return 0, true
	}
	nodes := map[string]state.ComputeNode{}
	for _, node := range agentPoolNodes(r.engine.activeNodesForCPU(ctx), r.pool) {
		nodes[node.ID] = node
	}
	listed := r.prewarmShapes()
	slices.SortStableFunc(records, func(a, b agentstore.SandboxWarmSnapshot) int {
		la, lb := listed[anyNode(recordedSandboxShape(a))], listed[anyNode(recordedSandboxShape(b))]
		switch {
		case la == lb:
			return 0
		case la:
			return -1
		default:
			return 1
		}
	})
	perNode := map[string][]agentstore.SandboxWarmSnapshot{}
	for _, rec := range records {
		node, active := nodes[rec.NodeID]
		reason, err := r.retiredSandboxSnapshotReason(ctx, rec, node, active, listed)
		switch {
		case err != nil:
			pending = true
			slog.Default().Warn("sched: recorded sandbox snapshot not settled", "capture", rec.CaptureID, "err", err)
		case reason != "":
			r.retireRecordedSandboxSnapshot(ctx, rec, reason)
		case active:
			perNode[rec.NodeID] = append(perNode[rec.NodeID], rec)
		}
	}
	var took atomic.Int64
	var waiting atomic.Bool
	var wg sync.WaitGroup
	for _, recs := range perNode {
		wg.Add(1)
		go func() {
			defer wg.Done()
			n, err := r.takeBackSandboxSnapshots(ctx, router, recs)
			took.Add(int64(n))
			if err != nil {
				waiting.Store(true)
				slog.Default().Warn("sched: node did not check its sandbox snapshots", "node", recs[0].NodeID, "err", err)
			}
		}()
	}
	wg.Wait()
	return int(took.Load()), pending || waiting.Load()
}

// retiredSandboxSnapshotReason says why a recorded snapshot should go, or "".
func (r *AgentRunner) retiredSandboxSnapshotReason(ctx context.Context, rec agentstore.SandboxWarmSnapshot, node state.ComputeNode, active bool, listed map[sandboxSnapshotShape]bool) (string, error) {
	shape := recordedSandboxShape(rec)
	if time.Since(rec.LastUsedAt) > api.SandboxWarmSnapshotUnusedDays*24*time.Hour && (!active || !listed[anyNode(shape)]) {
		return "unused", nil
	}
	// The memory holds the CPU features the guest booted with, so another
	// CPU under the same node ID cannot carry it (ADR-20261024225612).
	if active && state.SnapshotCPUPlatform(node.CPUTemplate, node.CPUModel) != rec.CPUPlatform {
		return "the node's CPU changed", nil
	}
	if slug := sandboxTemplateSlug(shape); slug != "" && !r.holdsSandboxCapture(shape, rec.CaptureID) {
		// The template sweep covers held slots.
		gone, err := r.sandboxTemplateGone(ctx, shape, slug)
		if err != nil {
			return "", err
		}
		if gone {
			return "its template is gone", nil
		}
	}
	return "", nil
}

func (r *AgentRunner) holdsSandboxCapture(shape sandboxSnapshotShape, captureID string) bool {
	r.snapMu.Lock()
	defer r.snapMu.Unlock()
	return r.sandboxSnaps[shape].captureID == captureID
}

func (r *AgentRunner) retireRecordedSandboxSnapshot(ctx context.Context, rec agentstore.SandboxWarmSnapshot, reason string) {
	shape := recordedSandboxShape(rec)
	r.snapMu.Lock()
	if r.sandboxSnaps[shape].captureID == rec.CaptureID {
		delete(r.sandboxSnaps, shape)
	}
	r.snapMu.Unlock()
	slog.Default().Info("sched: retired a sandbox snapshot", "node", rec.NodeID, "drive", rec.DriveID, "reason", reason)
	r.retireSandboxSnapshot(ctx, rec.CaptureID)
}

// takeBackSandboxSnapshots settles one node's records. It stops at the first
// the node could not answer for: the rest would wait as long each.
func (r *AgentRunner) takeBackSandboxSnapshots(ctx context.Context, router snapshotBackingRouter, records []agentstore.SandboxWarmSnapshot) (int, error) {
	restored := 0
	for _, rec := range records {
		if r.holdsSandboxCapture(recordedSandboxShape(rec), rec.CaptureID) {
			continue
		}
		checkCtx, cancel := context.WithTimeout(ctx, sandboxSnapshotCheckTimeout)
		verdict, detail, err := router.SnapshotBackingCurrent(checkCtx, rec.NodeID, SnapshotRef{StorageKey: rec.StorageKey,
			VMStateStorageKey: rec.VMStateStorageKey, FCVersion: rec.FCVersion, MemBytes: rec.MemBytes}, rec.BaseKey)
		cancel()
		switch {
		case err != nil:
			return restored, err
		case verdict == SnapshotBackingStale:
			r.retireRecordedSandboxSnapshot(ctx, rec, "stale: "+detail)
		case verdict != SnapshotBackingCurrent:
			return restored, fmt.Errorf("sched: snapshot backing %s: %s", verdict, detail)
		case r.holdRecordedSandboxSnapshot(rec):
			restored++
		}
	}
	return restored, nil
}

// holdRecordedSandboxSnapshot puts a checked snapshot in its slot, replacing
// a capture this process held that is no longer the recorded one.
func (r *AgentRunner) holdRecordedSandboxSnapshot(rec agentstore.SandboxWarmSnapshot) bool {
	shape := recordedSandboxShape(rec)
	r.snapMu.Lock()
	defer r.snapMu.Unlock()
	if _, held := r.sandboxSnaps[shape]; !held && len(r.sandboxSnaps)+len(r.sandboxCapturing) >= api.SandboxWarmSnapshotsMax {
		return false
	}
	r.sandboxSnaps[shape] = sandboxSnapshot{driveKey: rec.DriveKey, captureID: rec.CaptureID, lastUsed: rec.LastUsedAt, touched: rec.LastUsedAt,
		snap: &AgentRunSnapshot{StorageKey: rec.StorageKey, VMStateStorageKey: rec.VMStateStorageKey, FCVersion: rec.FCVersion, MemBytes: rec.MemBytes}}
	return true
}

// ReapSandboxSnapshots deletes the objects of retired captures and then their
// rows. A capture whose objects could not be deleted keeps its row for the
// next pass. Another agent node deletes for one that is gone or inactive: the
// objects are in the shared store. It returns how many captures it deleted.
func (r *AgentRunner) ReapSandboxSnapshots(ctx context.Context) int {
	deleter, ok := r.router.(sandboxSnapshotDeleter)
	if !r.cfg.SandboxSnapshots || r.cfg.SandboxSnapshotStore == nil || !ok {
		return 0
	}
	records, err := r.cfg.SandboxSnapshotStore.RetiredSandboxWarmSnapshots(ctx, sandboxSnapshotAbandoned, sandboxSnapshotGrace, sandboxSnapshotReapBatch)
	if err != nil {
		slog.Default().Warn("sched: read retired sandbox snapshots", "err", err)
		return 0
	}
	nodes := agentPoolNodes(r.engine.activeNodesForCPU(ctx), r.pool)
	// In random order, so captures that keep failing cannot hold up the rest.
	rand.Shuffle(len(records), func(i, j int) { records[i], records[j] = records[j], records[i] })
	failures := map[string]int{}
	reaped := 0
	for _, rec := range records {
		node := rec.NodeID
		if !slices.ContainsFunc(nodes, func(n state.ComputeNode) bool { return n.ID == node }) {
			if len(nodes) == 0 {
				return reaped
			}
			node = nodes[0].ID
		}
		if ctx.Err() != nil || failures[node] >= sandboxSnapshotReapFailures {
			continue
		}
		deleteCtx, cancel := context.WithTimeout(ctx, sandboxSnapshotDeleteTimeout)
		err := deleter.DeleteSandboxSnapshot(deleteCtx, node, &AgentRunSnapshot{StorageKey: rec.StorageKey, VMStateStorageKey: rec.VMStateStorageKey})
		if err == nil {
			err = r.cfg.SandboxSnapshotStore.DeleteSandboxWarmSnapshot(deleteCtx, rec.CaptureID)
		}
		cancel()
		if err != nil {
			failures[node]++
			slog.Default().Warn("sched: retired sandbox snapshot not deleted", "node", node, "key", rec.StorageKey, "err", err)
			continue
		}
		reaped++
	}
	return reaped
}
