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
// other runtime inputs (a changed variable or secret), and a new deployment
// starts without one. It is in memory: a schedd restart forgets it.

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
	until      time.Time
	inputs     [sha256.Size]byte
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

// runtimeInputsDigest identifies the configuration a boot ran with. The
// boundary is left out: it moves without a value changing.
func runtimeInputsDigest(inputs *state.RuntimeConfigInputs) [sha256.Size]byte {
	if inputs == nil {
		return [sha256.Size]byte{}
	}
	in := *inputs
	in.Boundary = time.Time{}
	raw, err := json.Marshal(in)
	if err != nil {
		return [sha256.Size]byte{}
	}
	return sha256.Sum256(raw)
}

// reject records a restore the deployment's hook rejected and returns the
// rejections in a row and when the next recapture may run.
func (h *restoreHookHolds) reject(deploymentID string, inputs *state.RuntimeConfigInputs, now time.Time) (int, time.Time) {
	digest := runtimeInputsDigest(inputs)
	h.mu.Lock()
	defer h.mu.Unlock()
	hold, ok := h.deps[deploymentID]
	if !ok || hold.inputs != digest {
		hold = restoreHookHold{inputs: digest}
	}
	hold.rejections++
	hold.until = now.Add(restoreHookHoldFor(hold.rejections))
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
func (h *restoreHookHolds) booted(deploymentID string, inputs *state.RuntimeConfigInputs) bool {
	h.mu.Lock()
	defer h.mu.Unlock()
	hold, ok := h.deps[deploymentID]
	if !ok || hold.inputs == runtimeInputsDigest(inputs) {
		return false
	}
	delete(h.deps, deploymentID)
	return true
}

// heldUntil is when the deployment's next recapture may run; zero when it is
// not held.
func (h *restoreHookHolds) heldUntil(deploymentID string, now time.Time) time.Time {
	h.mu.Lock()
	defer h.mu.Unlock()
	if hold, ok := h.deps[deploymentID]; ok && now.Before(hold.until) {
		return hold.until
	}
	return time.Time{}
}

// noteRestoreHook updates the deployment's hold from one published wake and
// reports whether its recapture is held. A branch capture is not the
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
		n, until := e.restoreHooks.reject(in.depID, in.runtimeInputs, now)
		if until.After(now) {
			e.log.Info("wake: the app's after_restore hook keeps rejecting restores; holding its next snapshot",
				"app", in.appID, "deployment", in.depID, "rejections", n, "until", until.UTC().Format(time.RFC3339))
		}
	case e.restoreHooks.booted(in.depID, in.runtimeInputs):
		// The app has other configuration now, so its snapshot is made again
		// at the next park and gets a new grace.
		e.snapshotGrace.end(in.depID, nodeID)
	}
	return !e.restoreHooks.heldUntil(in.depID, now).IsZero()
}
