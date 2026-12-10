package fcvm

// Pause capture memory deltas (ADR-20261122132055, memory delta amendment).
// agentd names the session's previous capture as a pause's base; vmmd hands
// it to the memory upload only with its sandbox_capture_deltas switch on and
// only for a Diff capture over at most half the image, since a larger one
// saves little and makes a long chain costlier to rebuild. The cache
// (pkg/storage/mem_delta.go) builds and uploads the delta in the background.

import (
	"sync/atomic"
	"time"

	"github.com/prometheus/client_golang/prometheus"

	"github.com/onebox-faas/faas/pkg/storage"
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

// NewCaptureDeltaMetrics registers vmmd_sandbox_capture_upload_bytes_total
// {kind="delta"|"whole"} and vmmd_storage_delta_rebuild_seconds{kind,result}
// on reg and returns the observer that feeds them; vmmd hands it to its node
// cache (memory delta amendment, metrics).
func NewCaptureDeltaMetrics(reg prometheus.Registerer) storage.DeltaObserver {
	upload := prometheus.NewCounterVec(prometheus.CounterOpts{
		Name: "vmmd_sandbox_capture_upload_bytes_total",
		Help: "Bytes of sandbox pause capture memory uploaded to the shared store, as a delta against the previous capture or as the whole image (ADR-20261122132055 memory delta amendment).",
	}, []string{"kind"})
	rebuild := prometheus.NewHistogramVec(prometheus.HistogramOpts{
		Name:    "vmmd_storage_delta_rebuild_seconds",
		Help:    "Time a cache fetch took to rebuild a delta, its bases fetched included: kind mem (pause capture memory) or drive (snapshot drive) (ADR-20261122132055 memory delta amendment, ADR-20261115213230).",
		Buckets: []float64{0.05, 0.1, 0.25, 0.5, 1, 2.5, 5, 10, 30, 60, 120},
	}, []string{"kind", "result"})
	for _, kind := range []string{"delta", "whole"} {
		upload.WithLabelValues(kind)
	}
	reg.MustRegister(upload, rebuild)
	return storage.DeltaObserver{
		CaptureUpload: func(sent int64, delta bool) {
			kind := "whole"
			if delta {
				kind = "delta"
			}
			upload.WithLabelValues(kind).Add(float64(sent))
		},
		Rebuild: func(kind string, took time.Duration, failed bool) {
			result := "ok"
			if failed {
				result = "error"
			}
			rebuild.WithLabelValues(kind, result).Observe(took.Seconds())
		},
	}
}
