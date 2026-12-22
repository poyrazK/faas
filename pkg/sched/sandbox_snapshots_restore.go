package sched

// Warm sandbox snapshots across a schedd restart (ADR-20261027090013 §12).
// schedd records each captured slot. A schedd that starts asks each slot's
// node whether the snapshot still restores there (SnapshotBackingCurrent, the
// check a wake runs) and takes back only those that do. A stale one's objects
// and record go at once, so the prewarm that follows captures it again
// instead of finding a slot that looks filled.

import (
	"context"
	"fmt"
	"log/slog"
	"time"

	"github.com/onebox-faas/faas/pkg/api"
	agentstore "github.com/onebox-faas/faas/pkg/state/agents"
)

// SandboxSnapshotStore records warm session snapshots. *agentstore.Store
// implements it.
type SandboxSnapshotStore interface {
	SandboxWarmSnapshots(ctx context.Context, limit int) ([]agentstore.SandboxWarmSnapshot, error)
	SaveSandboxWarmSnapshot(ctx context.Context, snap agentstore.SandboxWarmSnapshot) error
	DeleteSandboxWarmSnapshot(ctx context.Context, nodeID, captureID string) error
}

const (
	// sandboxSnapshotRecordTimeout bounds one write of a slot's record.
	sandboxSnapshotRecordTimeout = 10 * time.Second
	// sandboxSnapshotCheckTimeout bounds one node's answer: the first check
	// after a release may hash the node's kernel and base (22 s for a 3 GB
	// base on the metal test host).
	sandboxSnapshotCheckTimeout = time.Minute
)

// recordSandboxSnapshot saves a captured slot. A failed write costs the slot
// at the next restart only.
func (r *AgentRunner) recordSandboxSnapshot(ctx context.Context, shape sandboxSnapshotShape, s sandboxSnapshot) {
	if r.cfg.SandboxSnapshotStore == nil {
		return
	}
	ctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), sandboxSnapshotRecordTimeout)
	defer cancel()
	if err := r.cfg.SandboxSnapshotStore.SaveSandboxWarmSnapshot(ctx, agentstore.SandboxWarmSnapshot{
		NodeID: shape.node, CaptureID: sandboxCaptureID(shape), AccountID: shape.account, BaseKey: shape.base,
		DriveID: shape.drive, DriveKey: s.driveKey, VCPU: shape.vcpu, RAMMB: shape.memMiB, CPUMillicores: shape.cpuMilli,
		Network: shape.network, Browser: shape.browser, StorageKey: s.snap.StorageKey, VMStateStorageKey: s.snap.VMStateStorageKey,
		FCVersion: s.snap.FCVersion, MemBytes: s.snap.MemBytes,
	}); err != nil {
		slog.Default().Warn("sched: sandbox snapshot not recorded; a restart captures it again", "node", shape.node, "drive", shape.drive, "err", err)
	}
}

// forgetSandboxSnapshot deletes a slot's record.
func (r *AgentRunner) forgetSandboxSnapshot(ctx context.Context, shape sandboxSnapshotShape) error {
	if r.cfg.SandboxSnapshotStore == nil {
		return nil
	}
	ctx, cancel := context.WithTimeout(ctx, sandboxSnapshotRecordTimeout)
	defer cancel()
	if err := r.cfg.SandboxSnapshotStore.DeleteSandboxWarmSnapshot(ctx, shape.node, sandboxCaptureID(shape)); err != nil {
		slog.Default().Warn("sched: sandbox snapshot record not deleted", "node", shape.node, "drive", shape.drive, "err", err)
		return fmt.Errorf("sched: forget sandbox snapshot: %w", err)
	}
	return nil
}

// RestoreSandboxSnapshotSlots takes back the recorded slots this process does
// not hold whose snapshot still restores on its node, and deletes the stale
// ones. It returns how many it took back, and whether some node, or the
// store, could not answer yet.
func (r *AgentRunner) RestoreSandboxSnapshotSlots(ctx context.Context) (restored int, pending bool) {
	if !r.cfg.SandboxSnapshots || r.cfg.SandboxSnapshotStore == nil {
		return 0, false
	}
	router, ok := r.router.(snapshotBackingRouter)
	if !ok {
		return 0, false
	}
	records, err := r.cfg.SandboxSnapshotStore.SandboxWarmSnapshots(ctx, api.SandboxWarmSnapshotsMax)
	if err != nil {
		slog.Default().Warn("sched: read recorded sandbox snapshots", "err", err)
		return 0, true
	}
	silent := map[string]bool{}
	for _, rec := range records {
		if ctx.Err() != nil {
			return restored, true
		}
		if silent[rec.NodeID] {
			continue
		}
		verdict, err := r.restoreSandboxSnapshotSlot(ctx, router, rec)
		switch {
		case err != nil:
			// One unreachable node costs one timeout, not one per slot.
			silent[rec.NodeID], pending = true, true
			slog.Default().Warn("sched: node did not check its sandbox snapshots", "node", rec.NodeID, "err", err)
		case verdict == SnapshotBackingCurrent:
			restored++
		case verdict == SnapshotBackingUnknown:
			pending = true
		}
	}
	return restored, pending
}

// restoreSandboxSnapshotSlot settles one record. An empty verdict means the
// slot is already in use. It holds the slot's capture claim meanwhile, so no
// capture writes the objects it checks or deletes.
func (r *AgentRunner) restoreSandboxSnapshotSlot(ctx context.Context, router snapshotBackingRouter, rec agentstore.SandboxWarmSnapshot) (SnapshotBackingVerdict, error) {
	shape := sandboxSnapshotShape{node: rec.NodeID, base: rec.BaseKey, drive: rec.DriveID, account: rec.AccountID,
		vcpu: rec.VCPU, memMiB: rec.RAMMB, cpuMilli: rec.CPUMillicores, network: rec.Network, browser: rec.Browser}
	snap := &AgentRunSnapshot{StorageKey: rec.StorageKey, VMStateStorageKey: rec.VMStateStorageKey, FCVersion: rec.FCVersion, MemBytes: rec.MemBytes}
	r.snapMu.Lock()
	_, held := r.sandboxSnaps[shape]
	if held || r.sandboxCapturing[shape] || len(r.sandboxSnaps)+len(r.sandboxCapturing) >= api.SandboxWarmSnapshotsMax {
		r.snapMu.Unlock()
		return "", nil
	}
	r.sandboxCapturing[shape] = true
	r.snapMu.Unlock()

	checkCtx, cancel := context.WithTimeout(ctx, sandboxSnapshotCheckTimeout)
	verdict, detail, err := router.SnapshotBackingCurrent(checkCtx, rec.NodeID, SnapshotRef{StorageKey: snap.StorageKey,
		VMStateStorageKey: snap.VMStateStorageKey, FCVersion: snap.FCVersion, MemBytes: snap.MemBytes}, rec.BaseKey)
	cancel()
	if err == nil && verdict == SnapshotBackingStale {
		slog.Default().Info("sched: recorded sandbox snapshot is stale", "node", rec.NodeID, "drive", rec.DriveID, "detail", detail)
		r.deleteStaleSandboxSnapshot(ctx, shape, snap)
	}

	r.snapMu.Lock()
	defer r.snapMu.Unlock()
	delete(r.sandboxCapturing, shape)
	if err == nil && verdict == SnapshotBackingCurrent {
		r.sandboxSnaps[shape] = sandboxSnapshot{snap: snap, driveKey: rec.DriveKey}
	}
	return verdict, err
}

// deleteStaleSandboxSnapshot removes a stale snapshot's objects and record.
// Objects that could not be deleted are logged and left: the slot's next
// capture writes over them.
func (r *AgentRunner) deleteStaleSandboxSnapshot(ctx context.Context, shape sandboxSnapshotShape, snap *AgentRunSnapshot) {
	if deleter, ok := r.router.(sandboxSnapshotDeleter); ok {
		if err := deleter.DeleteSandboxSnapshot(ctx, shape.node, snap); err != nil {
			slog.Default().Warn("sched: delete a stale sandbox snapshot", "node", shape.node, "key", snap.StorageKey, "err", err)
		}
	}
	_ = r.forgetSandboxSnapshot(ctx, shape)
}
