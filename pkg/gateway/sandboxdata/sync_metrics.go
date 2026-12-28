package sandboxdata

// Workspace sync metrics (ADR-20261218140941 amendment 2). Each sync call
// counts once by operation and outcome, with its duration and the bytes it
// carried. No label names a session, an account or a path.

import (
	"io"
	"net/http"
	"time"

	"github.com/prometheus/client_golang/prometheus"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/wsync"
)

// Sync operations, the op label.
const (
	syncOpManifest      = "manifest"
	syncOpPush          = "push"
	syncOpFetch         = "fetch"
	syncOpChunksMissing = "chunks_missing"
	syncOpChunksPut     = "chunks_put"
	syncOpChunksGet     = "chunks_get"
	// syncOpTransfer is a whole transfer; the calls it makes count too.
	syncOpTransfer = "transfer"
)

// SyncMetrics counts workspace sync calls. A nil one counts nothing.
type SyncMetrics struct {
	calls    *prometheus.CounterVec
	duration *prometheus.HistogramVec
	bytes    *prometheus.CounterVec
	tree     prometheus.Counter
	changes  *prometheus.CounterVec
}

// NewSyncMetrics registers the sync metrics with reg.
func NewSyncMetrics(reg prometheus.Registerer) *SyncMetrics {
	m := &SyncMetrics{
		calls: prometheus.NewCounterVec(prometheus.CounterOpts{
			Name: "gateway_sandbox_sync_calls_total",
			Help: "Workspace sync calls by op (manifest, push, fetch, chunks_missing, chunks_put, chunks_get, transfer) and result (ok, conflict, missing_chunks, unsupported, not_ready, refused, failed, aborted).",
		}, []string{"op", "result"}),
		duration: prometheus.NewHistogramVec(prometheus.HistogramOpts{
			Name:    "gateway_sandbox_sync_duration_seconds",
			Help:    "Duration of workspace sync calls by op, the transfer and any session resume included.",
			Buckets: []float64{0.025, 0.05, 0.1, 0.25, 0.5, 1, 2.5, 5, 10, 30, 60, 300},
		}, []string{"op"}),
		bytes: prometheus.NewCounterVec(prometheus.CounterOpts{
			Name: "gateway_sandbox_sync_bytes_total",
			Help: "Body bytes workspace sync calls carried, compressed where the call is, by op and direction (in: to the sandbox, out: from it).",
		}, []string{"op", "direction"}),
		tree: prometheus.NewCounter(prometheus.CounterOpts{
			Name: "gateway_sandbox_sync_tree_bytes_total",
			Help: "Sizes of the sandbox trees manifests listed, summed: what syncs would have moved without comparing.",
		}),
		changes: prometheus.NewCounterVec(prometheus.CounterOpts{
			Name: "gateway_sandbox_sync_changes_total",
			Help: "Paths pushes changed in sandboxes, by change (written, deleted), and paths a push found changed on both sides (conflict).",
		}, []string{"change"}),
	}
	for _, op := range []string{syncOpManifest, syncOpPush, syncOpFetch, syncOpChunksMissing, syncOpChunksPut, syncOpChunksGet, syncOpTransfer} {
		m.calls.WithLabelValues(op, "ok")
		m.calls.WithLabelValues(op, "failed")
	}
	m.calls.WithLabelValues(syncOpPush, "conflict")
	reg.MustRegister(m.calls, m.duration, m.bytes, m.tree, m.changes)
	return m
}

// observe counts next's calls under op.
func (m *SyncMetrics) observe(op string, next http.HandlerFunc) http.HandlerFunc {
	if m == nil {
		return next
	}
	return func(w http.ResponseWriter, r *http.Request) {
		start := time.Now()
		rec := &syncRecorder{ResponseWriter: w}
		in := &countingBody{ReadCloser: r.Body}
		if r.Body != nil {
			r.Body = in
		}
		result := "aborted" // a panic aborts an answer that had begun
		defer func() {
			m.calls.WithLabelValues(op, result).Inc()
			m.duration.WithLabelValues(op).Observe(time.Since(start).Seconds())
			m.bytes.WithLabelValues(op, "in").Add(float64(in.n))
			m.bytes.WithLabelValues(op, "out").Add(float64(rec.n))
		}()
		next(rec, r)
		result = syncResult(rec.status, w.Header().Get(api.ErrorCodeHeader))
		if r.Context().Err() != nil && result != "ok" {
			result = "aborted" // the client went away; what followed is not our failure
		}
	}
}

// listed counts a manifest's tree.
func (m *SyncMetrics) listed(bytes int64) {
	if m != nil {
		m.tree.Add(float64(bytes))
	}
}

// applied counts what a push changed, or the conflicts that stopped it.
func (m *SyncMetrics) applied(res wsync.ApplyResult) {
	if m == nil {
		return
	}
	m.changes.WithLabelValues("written").Add(float64(res.Written))
	m.changes.WithLabelValues("deleted").Add(float64(res.Deleted))
	m.changes.WithLabelValues("conflict").Add(float64(len(res.Conflicts)))
}

// syncResult names a call's outcome from its status and error code.
func syncResult(status int, code string) string {
	switch {
	case status < http.StatusBadRequest:
		return "ok"
	case code == api.CodeSandboxSyncConflict:
		return "conflict"
	case code == api.CodeSandboxSyncMissingChunks:
		return "missing_chunks"
	case code == api.CodeSandboxUnsupported:
		return "unsupported"
	case code == api.CodeSandboxNotReady:
		return "not_ready"
	case status < http.StatusInternalServerError:
		return "refused"
	}
	return "failed"
}

// syncRecorder notes an answer's status and size.
type syncRecorder struct {
	http.ResponseWriter
	status int
	n      int64
}

func (s *syncRecorder) WriteHeader(status int) {
	if s.status == 0 {
		s.status = status
	}
	s.ResponseWriter.WriteHeader(status)
}

func (s *syncRecorder) Write(p []byte) (int, error) {
	n, err := s.ResponseWriter.Write(p)
	s.n += int64(n)
	return n, err
}

func (s *syncRecorder) Flush() { _ = http.NewResponseController(s.ResponseWriter).Flush() }

// Unwrap lets http.ResponseController reach the connection's deadlines.
func (s *syncRecorder) Unwrap() http.ResponseWriter { return s.ResponseWriter }

type countingBody struct {
	io.ReadCloser
	n int64
}

func (c *countingBody) Read(p []byte) (int, error) {
	n, err := c.ReadCloser.Read(p)
	c.n += int64(n)
	return n, err
}
