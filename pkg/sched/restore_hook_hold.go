package sched

// Recapture hold after rejected restores (ADR-20261115113000 amendment
// 2026-12-29). An app's after_restore hook (ADR-348) may reject every restore,
// for example because the database it reconnects to was deleted. Each
// rejection retires the snapshot and cold-boots, and the next park queued a
// clean recapture whose snapshot the hook rejected again: three VM starts and
// an upload per visit, for as long as the app was visited. After
// api.RestoreHookFreeRecaptures rejections in a row the next recapture waits,
// longer each time. The app keeps cold-booting meanwhile (ADR-005).
//
// The hold ends early when a restore succeeds or the deployment boots with
// other configuration (a changed variable or secret, inherited ones too), and
// a new deployment starts without one. A warm capture waits with it. It is in memory: a schedd restart forgets it.

import (
	"crypto/sha256"
	"encoding/json"
	"sync"
	"time"

	vmmdpb "github.com/onebox-faas/faas/api/proto/onebox/faas/vmmd/v1"
	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/fcvm"
	"github.com/onebox-faas/faas/pkg/state"
)

// restoreHookMaxTracked bounds the deployments tracked. Past it, those whose
// hold ended longest ago make room.
const restoreHookMaxTracked = 4096

// restoreHookHolds counts, per deployment, the restores its after_restore
// hook rejected in a row.
type restoreHookHolds struct {
	mu   sync.Mutex
	deps map[string]restoreHookHold
}

type restoreHookHold struct {
	rejections int
	// rejectedAt is when the last counted rejection was recorded.
	rejectedAt time.Time
	until      time.Time
	inputs     [sha256.Size]byte
	// awaiting is set by a rejection that holds the recapture and cleared
	// when a recapture lands. It outlives until: a held recapture may still
	// wait for headroom.
	awaiting bool
}

// restoreHookHoldFor is how long recaptures wait after n rejections in a row.
func restoreHookHoldFor(n int) time.Duration {
	if n <= api.RestoreHookFreeRecaptures {
		return 0
	}
	d := api.RestoreHookHoldMin
	for i := api.RestoreHookFreeRecaptures + 1; i < n && d < api.RestoreHookHoldMax; i++ {
		d *= 2
	}
	return min(d, api.RestoreHookHoldMax)
}

// restoreHookInputs identifies the configuration in boots with. The config
// fence covers inherited secret values, which the inputs only name; the
// inputs cover sidecar secrets and stand in where a store has no fence. The
// boundary is left out: it moves without a value changing.
func restoreHookInputs(in *bootInput) [sha256.Size]byte {
	var inputs state.RuntimeConfigInputs
	if in.runtimeInputs != nil {
		inputs = *in.runtimeInputs
		inputs.Boundary = time.Time{}
	}
	raw, err := json.Marshal(struct {
		Fence  string
		Inputs state.RuntimeConfigInputs
	}{in.configFence.Fingerprint, inputs})
	if err != nil {
		return [sha256.Size]byte{}
	}
	return sha256.Sum256(raw)
}

// reject records a restore the deployment's hook rejected and returns the
// rejections in a row and when the next recapture may run. A restore that
// started before the last rejection was recorded belongs to the same attempt
// (a burst restoring one snapshot, or another node's) and does not count.
func (h *restoreHookHolds) reject(deploymentID string, inputs [sha256.Size]byte, startedAt, now time.Time) (int, time.Time) {
	h.mu.Lock()
	defer h.mu.Unlock()
	hold, ok := h.deps[deploymentID]
	if ok && hold.inputs == inputs && startedAt.Before(hold.rejectedAt) {
		return hold.rejections, hold.until
	}
	if !ok || hold.inputs != inputs {
		hold = restoreHookHold{inputs: inputs}
	}
	hold.rejections++
	// Wall time, as startedAt is; now is the engine's clock.
	hold.rejectedAt = time.Now()
	hold.until = now.Add(restoreHookHoldFor(hold.rejections))
	hold.awaiting = hold.rejections > api.RestoreHookFreeRecaptures
	if h.deps == nil {
		h.deps = map[string]restoreHookHold{}
	}
	if !ok && len(h.deps) >= restoreHookMaxTracked {
		h.dropOldest()
	}
	h.deps[deploymentID] = hold
	return hold.rejections, hold.until
}

func (h *restoreHookHolds) dropOldest() {
	var oldest string
	var at time.Time
	for id, hold := range h.deps {
		if oldest == "" || hold.until.Before(at) {
			oldest, at = id, hold.until
		}
	}
	delete(h.deps, oldest)
}

// clear forgets the deployment's rejections: a restore succeeded.
func (h *restoreHookHolds) clear(deploymentID string) {
	h.mu.Lock()
	defer h.mu.Unlock()
	delete(h.deps, deploymentID)
}

// booted forgets the deployment's rejections when it cold-booted with other
// inputs than the rejected restores had, and reports whether it did.
func (h *restoreHookHolds) booted(deploymentID string, inputs [sha256.Size]byte) bool {
	h.mu.Lock()
	defer h.mu.Unlock()
	hold, ok := h.deps[deploymentID]
	if !ok || hold.inputs == inputs {
		return false
	}
	delete(h.deps, deploymentID)
	return true
}

// held reports whether the deployment's next capture must still wait.
func (h *restoreHookHolds) held(deploymentID string, now time.Time) bool {
	h.mu.Lock()
	defer h.mu.Unlock()
	return now.Before(h.deps[deploymentID].until)
}

// recaptured notes that a held recapture landed: the deployment has a
// snapshot to restore again.
func (h *restoreHookHolds) recaptured(deploymentID string) {
	h.mu.Lock()
	defer h.mu.Unlock()
	if hold, ok := h.deps[deploymentID]; ok {
		hold.awaiting = false
		h.deps[deploymentID] = hold
	}
}

// awaitingRecapture reports whether the deployment has no snapshot because
// its recapture was held and has not landed yet.
func (h *restoreHookHolds) awaitingRecapture(deploymentID string) bool {
	h.mu.Lock()
	defer h.mu.Unlock()
	return h.deps[deploymentID].awaiting
}

// noteRestoreHook updates the deployment's hold from one published wake and
// reports whether it still waits for a held recapture. A branch capture is not the
// deployment's own snapshot, so its restores say nothing about it.
func (e *Engine) noteRestoreHook(in *bootInput, nodeID string, out *WakeOutcome) bool {
	if in.depID == "" || in.branchCapture {
		return false
	}
	now := e.clock()
	switch {
	case out.Method == vmmdpb.WakeMethod_WAKE_RESTORE:
		e.restoreHooks.clear(in.depID)
		return false
	case in.haveSnap && out.RestoreFallbackReason == fcvm.WakeReasonAfterRestoreFailed:
		n, until := e.restoreHooks.reject(in.depID, restoreHookInputs(in), in.startedAt, now)
		if until.After(now) {
			e.log.Info("wake: the app's after_restore hook keeps rejecting restores; holding its next snapshot",
				"app", in.appID, "deployment", in.depID, "rejections", n, "until", until.UTC().Format(time.RFC3339))
		}
	case e.restoreHooks.booted(in.depID, restoreHookInputs(in)):
		// The app has other configuration now, so its snapshot is made again
		// at the next park and gets a new grace.
		e.snapshotGrace.end(in.depID, nodeID)
	}
	return e.restoreHooks.awaitingRecapture(in.depID)
}
