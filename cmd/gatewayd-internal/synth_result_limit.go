package main

import (
	"encoding/json"
	"fmt"
	"net/http/httptest"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/gateway"
	"github.com/onebox-faas/faas/pkg/state"
)

// cappedRecorder buffers at most limit+1 bytes of a synthetic invocation's
// response and counts the rest. An async handler can return any amount of
// data; buffering it all would let one invocation hold unbounded gateway
// memory, and a result larger than schedd's reply bound used to fail the
// decode and re-run a call that had already succeeded.
type cappedRecorder struct {
	*httptest.ResponseRecorder
	limit int
	total int64
}

func newCappedRecorder(limit int) *cappedRecorder {
	return &cappedRecorder{ResponseRecorder: httptest.NewRecorder(), limit: limit}
}

func (r *cappedRecorder) Write(p []byte) (int, error) {
	r.total += int64(len(p))
	keep := min(len(p), max(0, r.limit+1-r.ResponseRecorder.Body.Len()))
	// A zero-length write still commits the implicit 200 status.
	if _, err := r.ResponseRecorder.Write(p[:keep]); err != nil {
		return 0, err
	}
	return len(p), nil
}

func (r *cappedRecorder) WriteString(s string) (int, error) {
	return r.Write([]byte(s))
}

// truncated reports whether the handler wrote more than the recorder kept.
func (r *cappedRecorder) truncated() bool {
	return r.total > int64(r.ResponseRecorder.Body.Len())
}

// invocationResultLimit is the largest stored result for inv. Workflow steps
// and operations carry their result into durable state, bounded by
// MaxExclusiveResultBytes; every other async source stays inside schedd's
// 1 MiB dispatch envelope.
func invocationResultLimit(inv state.Invocation) int {
	if strictInvocationResult(inv) {
		return api.MaxExclusiveResultBytes
	}
	return api.MaxAsyncInvocationResultBytes
}

// strictInvocationResult reports whether inv's result feeds later work (a
// workflow step's output or an operation's result), so it cannot be replaced
// by a truncation marker.
func strictInvocationResult(inv state.Invocation) bool {
	return inv.Source == state.InvocationSource("workflow") ||
		inv.Source == state.InvocationExclusiveOperation ||
		inv.ExclusiveClaim != nil || inv.ManagedOperationID != "" ||
		state.InvocationHasOperation(inv)
}

// truncatedInvocationResult is the stored result of an async invocation whose
// response was larger than its limit. The invocation still completes with
// its HTTP status; only the body is not kept.
func truncatedInvocationResult(observed int64, limit int) json.RawMessage {
	b, _ := json.Marshal(struct {
		Truncated   bool  `json:"result_truncated"`
		ResultBytes int64 `json:"result_bytes"`
		LimitBytes  int   `json:"limit_bytes"`
	}{true, observed, limit})
	return b
}

// errInvocationResultTooLarge fails a workflow step or operation whose result
// is over its limit. The synth handler answers it with a 4xx so schedd ends
// the invocation instead of re-running a handler that already finished.
func errInvocationResultTooLarge(observed int64, limit int) error {
	return fmt.Errorf("gateway synth: %w: handler returned %d bytes; the limit is %d", gateway.ErrInvocationResultTooLarge, observed, limit)
}
