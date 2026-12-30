package sched

// Warm sandbox session snapshots (ADR-20261027090013 §12). Once a shape's
// first cold-booted session on a node has booted, or on a fuller node has
// ended cleanly, schedd asks that node's vmmd to capture the shape: the same drives, machine and network mode,
// booted with no session data and no template command. Later sessions of
// the shape restore it; one that cold-boots instead drops it, and the next
// clean cold boot captures again. With a SandboxSnapshotStore a restarted
// schedd takes its slots back (sandbox_snapshots_restore.go). A snapshot is
// cache (ADR-005).

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"log/slog"
	"slices"
	"strings"
	"time"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/state"
	"github.com/onebox-faas/faas/pkg/storagekey"
)

// sandboxSnapshotShape is a warm snapshot's slot: one node, the session's
// drives (a template's build app, not its build, so a rebuild replaces its
// slot), machine and network mode.
type sandboxSnapshotShape struct {
	node, base, drive, account string
	vcpu, memMiB, cpuMilli     int
	network                    string
	// browser is the browser shape (ADR-20261116182615 §2): captured after
	// a Chromium prewarm, restored only by browser sessions.
	browser bool
	// docker is the Docker shape (ADR-20261207161113 §13): captured with the
	// Docker Engine's binaries in its page cache.
	docker bool
}

// sandboxSnapshot is a captured snapshot and the exact drive1 it holds.
type sandboxSnapshot struct {
	snap      *AgentRunSnapshot
	driveKey  string
	captureID string
	// lastUsed is when a session last took it, touched when the store last
	// heard so.
	lastUsed, touched time.Time
}

// sandboxSnapshotCaptureTimeout bounds one capture. A desktop's takes
// sandboxDesktopCaptureTimeout: its prewarm alone may take 120 s
// (fcvm's sandboxDesktopPrewarmTimeout), the guest's cache drop 30 s more,
// and the boot and a 2 GB memory write come on top (ADR-20261124075005
// amendment 5).
const (
	sandboxSnapshotCaptureTimeout = 3 * time.Minute
	sandboxDesktopCaptureTimeout  = 6 * time.Minute
	// sandboxDockerCaptureExtra covers reading the Docker Engine (fcvm's
	// sandboxDockerPrewarmTimeout and its slack) on top of the rest.
	sandboxDockerCaptureExtra = 2 * time.Minute
)

// sandboxCaptureTimeout is the budget for capturing spec's warm snapshot.
func sandboxCaptureTimeout(spec SandboxSpec) time.Duration {
	timeout := sandboxSnapshotCaptureTimeout
	if storagekey.IsSandboxDesktopBase(spec.BaseKey) {
		timeout = sandboxDesktopCaptureTimeout
	}
	if spec.Docker {
		timeout += sandboxDockerCaptureExtra
	}
	return timeout
}

// sandboxDriveKey is the drive1 a session boots.
func sandboxDriveKey(spec SandboxSpec) string {
	if spec.ImageKey != "" {
		return spec.ImageKey
	}
	return spec.LayerKey
}

func (r *AgentRunner) sandboxShape(node string, spec SandboxSpec) sandboxSnapshotShape {
	shape := sandboxSnapshotShape{node: node, base: spec.BaseKey, drive: spec.LayerKey, vcpu: spec.VCPU, memMiB: spec.MemSizeMiB,
		cpuMilli: spec.CPUMillicores, network: spec.Network, browser: spec.Browser, docker: spec.Docker}
	if spec.ImageKey != "" {
		// A template's snapshot holds the account's image: its slot is the
		// account's own.
		shape.drive, shape.account = storagekey.SandboxImageIdentity(spec.ImageKey), spec.AccountID
		// Its engine, if any, is the image's own: no Docker shape.
		shape.docker = false
	}
	return shape
}

// sandboxSnapshotFor is the shape's snapshot when it holds this session's
// exact drive1; a template rebuilt since its capture cold-boots.
func (r *AgentRunner) sandboxSnapshotFor(shape sandboxSnapshotShape, spec SandboxSpec) *AgentRunSnapshot {
	if !r.cfg.SandboxSnapshots {
		return nil
	}
	r.snapMu.Lock()
	defer r.snapMu.Unlock()
	if s, ok := r.sandboxSnaps[shape]; ok && s.driveKey == sandboxDriveKey(spec) {
		return s.snap
	}
	return nil
}

// useSandboxSnapshot is sandboxSnapshotFor for a session about to restore: it
// also marks the snapshot used.
func (r *AgentRunner) useSandboxSnapshot(ctx context.Context, shape sandboxSnapshotShape, spec SandboxSpec) *AgentRunSnapshot {
	snap := r.sandboxSnapshotFor(shape, spec)
	if snap == nil {
		return nil
	}
	now := time.Now()
	r.snapMu.Lock()
	defer r.snapMu.Unlock()
	if s, ok := r.sandboxSnaps[shape]; ok && s.snap == snap {
		s.lastUsed = now
		if now.Sub(s.touched) >= sandboxSnapshotTouchEvery {
			s.touched = now
			go r.touchSandboxSnapshot(ctx, s.captureID)
		}
		r.sandboxSnaps[shape] = s
	}
	return snap
}

// sessionSandboxSnapshot is the snapshot a session restores and the slot
// holding it: its shape's, or for a Docker session whose shape has none, the
// same machine's without Docker, which only starts the engine slower.
func (r *AgentRunner) sessionSandboxSnapshot(ctx context.Context, shape sandboxSnapshotShape, spec SandboxSpec) (*AgentRunSnapshot, sandboxSnapshotShape) {
	snap := r.useSandboxSnapshot(ctx, shape, spec)
	if snap == nil && shape.docker {
		shape.docker = false
		snap = r.useSandboxSnapshot(ctx, shape, spec)
	}
	return snap, shape
}

// takesWarmSnapshot reports whether a new session may restore its shape's warm
// snapshot, which has no volume drives and is never a pinned build's proof. A
// resumed session restores its own capture instead.
func (a SandboxAdmission) takesWarmSnapshot() bool {
	return a.Resume == nil && !a.PinnedTemplateBuild && a.Volume.GB == 0 && len(a.NamedVolumes) == 0
}

// placeWarmSnapshot has placement prefer the nodes that hold a warm snapshot
// the session can restore. It is a bias: a node without room is never chosen
// for it, and one whose CPU is much busier than a peer's yields to the peer,
// where the session cold-boots and earns that node its own capture.
func (r *AgentRunner) placeWarmSnapshot(a SandboxAdmission, baseKey string, req *Request) {
	if !a.takesWarmSnapshot() || len(req.PreferredNodeIDs) > 0 {
		return
	}
	spec := SandboxSpec{AccountID: a.AccountID, BaseKey: baseKey, LayerKey: r.cfg.SandboxLayerKey, ImageKey: a.ImageKey,
		VCPU: a.VCPU, MemSizeMiB: a.RAMMB, CPUMillicores: a.CPUMillicores, Network: a.network(), Browser: a.Browser, Docker: a.Docker}
	req.PreferredNodeIDs = r.sandboxSnapshotNodes(spec)
}

// sandboxSnapshotNodes are the nodes holding a warm snapshot of spec's shape
// and exact drive1, in order. A Docker session whose shape no node holds takes
// the same machine's without Docker, as sessionSandboxSnapshot does.
func (r *AgentRunner) sandboxSnapshotNodes(spec SandboxSpec) []string {
	if !r.cfg.SandboxSnapshots {
		return nil
	}
	want, key := r.sandboxShape("", spec), sandboxDriveKey(spec)
	plain := want
	plain.docker = false
	var exact, fallback []string
	r.snapMu.Lock()
	for shape, s := range r.sandboxSnaps {
		if s.driveKey != key {
			continue
		}
		switch anyNode(shape) {
		case want:
			exact = append(exact, shape.node)
		case plain:
			fallback = append(fallback, shape.node)
		}
	}
	r.snapMu.Unlock()
	if len(exact) == 0 {
		exact = fallback
	}
	slices.Sort(exact)
	return exact
}

// dropSandboxSnapshot empties the slot if it still holds snap, and retires
// the capture.
func (r *AgentRunner) dropSandboxSnapshot(ctx context.Context, shape sandboxSnapshotShape, snap *AgentRunSnapshot) {
	r.snapMu.Lock()
	s, ok := r.sandboxSnaps[shape]
	held := ok && s.snap == snap
	if held {
		delete(r.sandboxSnaps, shape)
	}
	r.snapMu.Unlock()
	if held {
		r.retireSandboxSnapshot(ctx, s.captureID)
	}
}

// claimSessionCapture claims the capture a cleanly ended session has earned
// its machine, and returns the shape to capture. A Docker session captures
// the shape without Docker first when that has no snapshot: every session of
// the machine can restore it, and the next Docker session adds the Docker one.
// A shape whose capture failed is left alone for SandboxWarmSnapshotRetryMin,
// or every session of it would boot one more VM for nothing.
//
// A desktop is captured only when the operator's prewarm list names its shape:
// restored, it still starts its programs, and slower than a cold boot does on
// a node whose page cache holds them (ADR-20261128180407 amendment 5).
func (r *AgentRunner) claimSessionCapture(ctx context.Context, shape sandboxSnapshotShape, spec SandboxSpec) (sandboxSnapshotShape, bool) {
	if storagekey.IsSandboxDesktopBase(spec.BaseKey) && !r.prewarmShapes()[anyNode(shape)] {
		return shape, false
	}
	if shape.docker {
		plain := shape
		plain.docker = false
		if r.sandboxSnapshotFor(plain, spec) == nil {
			shape = plain
		}
	}
	r.snapMu.Lock()
	failed, ok := r.sandboxCaptureFailed[shape]
	r.snapMu.Unlock()
	if ok && time.Since(failed) < api.SandboxWarmSnapshotRetryMin*time.Minute {
		return shape, false
	}
	return shape, r.claimSandboxCapture(ctx, shape, spec)
}

// noteSandboxCaptureLocked records how a shape's capture ended, and forgets
// failures too old to matter. The caller holds snapMu.
func (r *AgentRunner) noteSandboxCaptureLocked(shape sandboxSnapshotShape, failed bool, now time.Time) {
	delete(r.sandboxCaptureFailed, shape)
	for s, at := range r.sandboxCaptureFailed {
		if now.Sub(at) >= api.SandboxWarmSnapshotRetryMin*time.Minute {
			delete(r.sandboxCaptureFailed, s)
		}
	}
	if failed {
		r.sandboxCaptureFailed[shape] = now
	}
}

// claimSandboxCapture reports whether this caller should capture the
// shape: snapshots are on, no capture runs, and the shape's slot is empty or
// holds another build. A session that cold-booted while another session's
// capture of the same build ran finds that capture in the slot and leaves
// it. The slots are bounded: at the bound a new shape takes the place of the
// least recently used one, once that is idle.
func (r *AgentRunner) claimSandboxCapture(ctx context.Context, shape sandboxSnapshotShape, spec SandboxSpec) bool {
	if !r.cfg.SandboxSnapshots {
		return false
	}
	r.snapMu.Lock()
	if r.sandboxCapturing[shape] {
		r.snapMu.Unlock()
		return false
	}
	s, ok := r.sandboxSnaps[shape]
	if ok && s.driveKey == sandboxDriveKey(spec) {
		r.snapMu.Unlock()
		return false
	}
	var evicted string
	if !ok && len(r.sandboxSnaps)+len(r.sandboxCapturing) >= api.SandboxWarmSnapshotsMax {
		victim, found := r.idleSandboxSlotLocked(time.Now())
		if !found {
			r.snapMu.Unlock()
			return false
		}
		evicted = r.sandboxSnaps[victim].captureID
		delete(r.sandboxSnaps, victim)
	}
	r.sandboxCapturing[shape] = true
	r.snapMu.Unlock()
	if evicted != "" {
		r.retireSandboxSnapshot(ctx, evicted)
	}
	return true
}

// idleSandboxSlotLocked is the least recently used slot, if it is idle and
// not on the operator's prewarm list. The caller holds snapMu.
func (r *AgentRunner) idleSandboxSlotLocked(now time.Time) (sandboxSnapshotShape, bool) {
	var victim sandboxSnapshotShape
	oldest, found := now.Add(-api.SandboxWarmSnapshotEvictIdleMin*time.Minute), false
	listed := r.prewarmShapes()
	for shape, s := range r.sandboxSnaps {
		if s.lastUsed.Before(oldest) && !listed[anyNode(shape)] {
			victim, oldest, found = shape, s.lastUsed, true
		}
	}
	return victim, found
}

// captureSandbox asks the node's vmmd for the shape's warm snapshot. With a
// store every capture has object keys of its own, recorded before vmmd writes
// them, and the slot must be free there too: another schedd may hold it, or
// this one may not have checked the slot's recorded snapshot yet.
func (r *AgentRunner) captureSandbox(ctx context.Context, p AgentRunPlacement, spec SandboxSpec, shape sandboxSnapshotShape, release func()) {
	defer release()
	capture := SandboxSpec{Instance: p.Instance, SandboxID: spec.SandboxID, AccountID: spec.AccountID, Plan: spec.Plan,
		BaseKey: spec.BaseKey, LayerKey: spec.LayerKey, ImageKey: spec.ImageKey, VCPU: spec.VCPU, MemSizeMiB: spec.MemSizeMiB,
		CPUMillicores: spec.CPUMillicores, Network: spec.Network, Browser: spec.Browser, Docker: shape.docker}
	ctx, cancel := context.WithTimeout(ctx, sandboxCaptureTimeout(capture))
	defer cancel()
	namespace := storagekey.SandboxSnapshotNamespace(spec.AccountID, spec.ImageKey != "")
	captureID, began, err := r.beginSandboxCapture(ctx, shape, sandboxDriveKey(spec), namespace)
	var snap *AgentRunSnapshot
	if began {
		snap, err = r.runSandboxCapture(ctx, p.NodeID, capture, namespace, captureID)
		if err == nil {
			err = r.finishSandboxCapture(ctx, captureID, snap)
		}
		if err != nil {
			r.retireSandboxSnapshot(ctx, captureID)
		}
	}
	now := time.Now()
	r.snapMu.Lock()
	delete(r.sandboxCapturing, shape)
	r.noteSandboxCaptureLocked(shape, err != nil, now)
	if began && err == nil {
		r.sandboxSnaps[shape] = sandboxSnapshot{snap: snap, driveKey: sandboxDriveKey(spec), captureID: captureID, lastUsed: now, touched: now}
	}
	r.snapMu.Unlock()
	if err != nil {
		slog.Default().Warn("sched: sandbox snapshot capture failed", "node", p.NodeID, "drive", shape.drive, "network", shape.network, "err", err)
	}
}

func (r *AgentRunner) runSandboxCapture(ctx context.Context, nodeID string, spec SandboxSpec, namespace, captureID string) (*AgentRunSnapshot, error) {
	router, ok := r.router.(sandboxCaptureRouter)
	if !ok {
		return nil, errors.New("sched: the vmmd router cannot capture sandbox sessions")
	}
	return router.CaptureSandboxSnapshot(ctx, nodeID, spec, namespace, captureID)
}

// sandboxSlotID names a slot: its record's claim, and without a store its
// capture's keys. The node is part of it, since nodes share the object store
// behind their caches: two nodes' captures under one key would replace each
// other's objects, and a node that refetched one evicted object could pair
// another VM's memory with its own device state.
func sandboxSlotID(shape sandboxSnapshotShape) string {
	id := fmt.Sprintf("%s\x00%s\x00%s\x00%s\x00%d\x00%d\x00%d\x00%s\x00%t", shape.node, shape.base, shape.drive, shape.account,
		shape.vcpu, shape.memMiB, shape.cpuMilli, shape.network, shape.browser)
	if shape.docker {
		id += "\x00docker"
	}
	sum := sha256.Sum256([]byte(id))
	return hex.EncodeToString(sum[:16])
}

// sandboxCaptureRouter is the VMMRouter surface captures use.
type sandboxCaptureRouter interface {
	CaptureSandboxSnapshot(ctx context.Context, nodeID string, spec SandboxSpec, namespace, captureID string) (*AgentRunSnapshot, error)
}

// CaptureSandboxSnapshot captures a session's warm snapshot on nodeID's vmmd.
func (r *VMMRouter) CaptureSandboxSnapshot(ctx context.Context, nodeID string, spec SandboxSpec, namespace, captureID string) (*AgentRunSnapshot, error) {
	cli, err := r.resolveFor(ctx, nodeID)
	if err != nil {
		return nil, err
	}
	c, ok := cli.(interface {
		CaptureSandboxSnapshot(context.Context, SandboxSpec, string, string) (*AgentRunSnapshot, error)
	})
	if !ok {
		return nil, api.NewProblem(501, api.CodeNotImplemented, "Sandbox sessions unavailable", "vmmd client does not support sandbox snapshots")
	}
	return c.CaptureSandboxSnapshot(ctx, spec, namespace, captureID)
}

// sandboxSnapshotDeleter is the VMMRouter surface the template sweep uses.
type sandboxSnapshotDeleter interface {
	DeleteSandboxSnapshot(ctx context.Context, nodeID string, snap *AgentRunSnapshot) error
}

// DeleteSandboxSnapshot removes a warm session snapshot's objects on
// nodeID's vmmd.
func (r *VMMRouter) DeleteSandboxSnapshot(ctx context.Context, nodeID string, snap *AgentRunSnapshot) error {
	cli, err := r.resolveFor(ctx, nodeID)
	if err != nil {
		return err
	}
	c, ok := cli.(interface {
		DeleteSandboxSnapshot(context.Context, *AgentRunSnapshot) error
	})
	if !ok {
		return api.NewProblem(501, api.CodeNotImplemented, "Sandbox sessions unavailable", "vmmd client does not support sandbox snapshots")
	}
	return c.DeleteSandboxSnapshot(ctx, snap)
}

// sandboxTemplateSlug is the build app slug of a template slot, or "" for a
// preset or seller-image slot.
func sandboxTemplateSlug(shape sandboxSnapshotShape) string {
	slug, ok := strings.CutPrefix(shape.drive, "apps/")
	if !ok || shape.account == "" || !api.IsSandboxTemplateAppSlug(slug) {
		return ""
	}
	return slug
}

// sandboxTemplateGone reports whether a template slot's build app is
// deleted, or no longer the slot account's template: no session will
// restore the slot again.
func (r *AgentRunner) sandboxTemplateGone(ctx context.Context, shape sandboxSnapshotShape, slug string) (bool, error) {
	app, err := r.engine.store.AppBySlug(ctx, slug)
	if errors.Is(err, state.ErrNotFound) {
		return true, nil
	}
	if err != nil {
		return false, fmt.Errorf("sched: read template build app %s: %w", slug, err)
	}
	return app.Status == state.AppDeleted || !app.SandboxTemplate || app.AccountID != shape.account, nil
}

// SweepSandboxTemplateSnapshots drops the warm snapshots of templates whose
// build app is gone and deletes their objects on the node
// (ADR-20261027090013 §12). A slot whose objects could not be deleted is
// dropped anyway and its failure logged: its keys are fixed per slot, and
// nothing restores it again. It returns how many slots it dropped.
func (r *AgentRunner) SweepSandboxTemplateSnapshots(ctx context.Context) int {
	type slot struct {
		shape sandboxSnapshotShape
		snap  *AgentRunSnapshot
		slug  string
	}
	r.snapMu.Lock()
	var slots []slot
	for shape, s := range r.sandboxSnaps {
		if slug := sandboxTemplateSlug(shape); slug != "" {
			slots = append(slots, slot{shape: shape, snap: s.snap, slug: slug})
		}
	}
	r.snapMu.Unlock()
	deleter, canDelete := r.router.(sandboxSnapshotDeleter)
	dropped := 0
	for _, s := range slots {
		gone, err := r.sandboxTemplateGone(ctx, s.shape, s.slug)
		if err != nil {
			slog.Default().Warn("sched: sandbox template snapshot sweep", "app", s.slug, "err", err)
			continue
		}
		if !gone {
			continue
		}
		r.dropSandboxSnapshot(ctx, s.shape, s.snap)
		dropped++
		if !canDelete || r.cfg.SandboxSnapshotStore != nil {
			// With a store the retired capture's objects go with its row.
			continue
		}
		if err := deleter.DeleteSandboxSnapshot(ctx, s.shape.node, s.snap); err != nil {
			slog.Default().Warn("sched: delete a deleted template's sandbox snapshot", "node", s.shape.node, "app", s.slug,
				"key", s.snap.StorageKey, "err", err)
		}
	}
	return dropped
}

// RunSandboxTemplateSnapshotSweep sweeps every
// api.SandboxTemplateSnapshotSweepSec until ctx ends. It does nothing while
// warm session snapshots are off.
func (r *AgentRunner) RunSandboxTemplateSnapshotSweep(ctx context.Context) {
	if !r.cfg.SandboxSnapshots {
		return
	}
	t := time.NewTicker(time.Duration(api.SandboxTemplateSnapshotSweepSec) * time.Second)
	defer t.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-t.C:
			r.SweepSandboxTemplateSnapshots(ctx)
		}
	}
}
