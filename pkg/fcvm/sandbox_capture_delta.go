package fcvm

// Pause capture memory deltas (ADR-20261122132055, memory delta amendment).
// agentd names the session's previous capture as a pause's base; vmmd hands
// it to the memory upload only with its sandbox_capture_deltas switch on and
// only for a Diff capture over at most half the image, since a larger one
// saves little and makes a long chain costlier to rebuild. The cache
// (pkg/storage/mem_delta.go) builds and uploads the delta in the background.

import (
	"sync/atomic"

	"github.com/onebox-faas/faas/pkg/storagekey"
)

// sandboxCaptureDeltas is vmmd's sandbox_capture_deltas switch.
type sandboxCaptureDeltas struct{ on atomic.Bool }

// WithSandboxCaptureDeltas turns on memory delta uploads for sandbox pause
// captures. Off by default (built dark): turn it on only once every
// agent-pool node runs a cache that rebuilds memory deltas.
func (v *JailerVMM) WithSandboxCaptureDeltas(enabled bool) *JailerVMM {
	v.captureDeltas.on.Store(enabled)
	return v
}

// memDeltaBaseFor is the base to hand a capture's memory upload, or "".
func (v *JailerVMM) memDeltaBaseFor(spec SnapshotSpec, diffBytes, memBytes int64) string {
	if spec.memDeltaBase == "" || !v.captureDeltas.on.Load() || diffBytes < 0 || memBytes <= 0 || diffBytes*2 > memBytes {
		return ""
	}
	return spec.memDeltaBase
}

// validMemDeltaBase reports whether base may carry memKey's delta: another
// v2 capture's memory in the same account's session namespace. Anything else
// uploads the whole image (the cache refuses it too).
func validMemDeltaBase(base, memKey, accountID string) bool {
	return base != memKey &&
		storagekey.IsSandboxSessionSnapshotKey(base, accountID)
}
