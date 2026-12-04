package sched

import (
	"context"
	"sync"
)

// WakeExclusionRecorder collects the instances whose wake schedd reported as
// not the platform's latency, so the gateway can keep that wake out of the
// platform wake SLO (gateway_platform_wake_latency_seconds) without widening
// the admission call signatures:
//   - startup OOM: the app ran out of memory while it booted (vmmd
//     WakeResponse.startup_oom, ADR-20261123170000);
//   - snapshot grace: the wake cold-booted within the first minute after its
//     deployment's snapshot on that node stopped being usable, while the
//     platform makes it again (api.PlatformWakeSnapshotGrace).
//
// The gateway puts one on a request's wake context; the schedd client marks
// every admitted instance whose response carries a flag. Safe for concurrent
// use: a burst admission reports its instances from several goroutines.
type WakeExclusionRecorder struct {
	mu            sync.Mutex
	startupOOM    map[string]struct{}
	snapshotGrace map[string]struct{}
}

type wakeExclusionRecorderKey struct{}

// WithWakeExclusionRecorder returns ctx carrying rec. Contexts derived from it
// (including context.WithoutCancel, which the gateway's detached wake leader
// uses) share rec.
func WithWakeExclusionRecorder(ctx context.Context, rec *WakeExclusionRecorder) context.Context {
	return context.WithValue(ctx, wakeExclusionRecorderKey{}, rec)
}

// NoteStartupOOM marks instanceID's wake as a startup OOM on ctx's recorder.
// A no-op without a recorder or an instance id.
func NoteStartupOOM(ctx context.Context, instanceID string) {
	note(ctx, instanceID, func(r *WakeExclusionRecorder) *map[string]struct{} { return &r.startupOOM })
}

// NoteSnapshotGrace marks instanceID's wake as a cold boot inside the
// snapshot grace on ctx's recorder. A no-op without a recorder or an
// instance id.
func NoteSnapshotGrace(ctx context.Context, instanceID string) {
	note(ctx, instanceID, func(r *WakeExclusionRecorder) *map[string]struct{} { return &r.snapshotGrace })
}

func note(ctx context.Context, instanceID string, set func(*WakeExclusionRecorder) *map[string]struct{}) {
	rec, _ := ctx.Value(wakeExclusionRecorderKey{}).(*WakeExclusionRecorder)
	if rec == nil || instanceID == "" {
		return
	}
	rec.mu.Lock()
	defer rec.mu.Unlock()
	m := set(rec)
	if *m == nil {
		*m = map[string]struct{}{}
	}
	(*m)[instanceID] = struct{}{}
}

// HasStartupOOM reports whether instanceID's wake reported a startup OOM.
// Nil-safe.
func (r *WakeExclusionRecorder) HasStartupOOM(instanceID string) bool {
	return r.has(instanceID, func(r *WakeExclusionRecorder) map[string]struct{} { return r.startupOOM })
}

// HasSnapshotGrace reports whether instanceID's wake was a cold boot inside
// the snapshot grace. Nil-safe.
func (r *WakeExclusionRecorder) HasSnapshotGrace(instanceID string) bool {
	return r.has(instanceID, func(r *WakeExclusionRecorder) map[string]struct{} { return r.snapshotGrace })
}

// AnyStartupOOM reports whether any wake this recorder saw reported a
// startup OOM. Nil-safe.
func (r *WakeExclusionRecorder) AnyStartupOOM() bool {
	return r.any(func(r *WakeExclusionRecorder) map[string]struct{} { return r.startupOOM })
}

// AnySnapshotGrace reports whether any wake this recorder saw was a cold boot
// inside the snapshot grace. Nil-safe.
func (r *WakeExclusionRecorder) AnySnapshotGrace() bool {
	return r.any(func(r *WakeExclusionRecorder) map[string]struct{} { return r.snapshotGrace })
}

func (r *WakeExclusionRecorder) has(instanceID string, set func(*WakeExclusionRecorder) map[string]struct{}) bool {
	if r == nil || instanceID == "" {
		return false
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	_, ok := set(r)[instanceID]
	return ok
}

func (r *WakeExclusionRecorder) any(set func(*WakeExclusionRecorder) map[string]struct{}) bool {
	if r == nil {
		return false
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	return len(set(r)) > 0
}
