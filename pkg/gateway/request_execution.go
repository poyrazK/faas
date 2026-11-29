package gateway

import (
	"context"
	"time"
)

// requestExecution describes the wake this request actually waited for. The
// selected instance may have been created by a different wake.
type requestExecution struct {
	path      string
	wakeID    string
	wait      time.Duration
	ambiguous bool
}

type requestExecutionKey struct{}
type wakeCallKey struct{}

func recordWakeResult(ctx context.Context, id string, method WakeMethod) {
	call, _ := ctx.Value(wakeCallKey{}).(*wakeCall)
	if call != nil {
		call.execution.addWake(id, method, 0)
	}
}

// withoutRequestExecution detaches ctx from the request's execution record.
// A wake started on another app's behalf (wake-ahead, service wakes) must not
// write that app's wake into the request, and it may outlive the handler.
func withoutRequestExecution(ctx context.Context) context.Context {
	if observation, _ := ctx.Value(requestExecutionKey{}).(*requestExecution); observation == nil {
		return ctx
	}
	return context.WithValue(ctx, requestExecutionKey{}, (*requestExecution)(nil))
}

func observeWakeWait(ctx context.Context, result requestExecution, wait time.Duration) {
	observation, _ := ctx.Value(requestExecutionKey{}).(*requestExecution)
	if observation != nil {
		observation.add(result, wait)
	}
}

func (e *requestExecution) addWake(id string, method WakeMethod, wait time.Duration) {
	var path string
	switch method {
	case WakeMethodSnapshotRestore:
		path = "snapshot_restore"
	case WakeMethodColdBoot:
		path = "fresh_boot"
	}
	e.add(requestExecution{path: path, wakeID: id}, wait)
}

func (e *requestExecution) add(result requestExecution, wait time.Duration) {
	if result.path == "" || result.wakeID == "" || result.ambiguous ||
		(e.wakeID != "" && (e.wakeID != result.wakeID || e.path != result.path)) {
		e.ambiguous = true
		return
	}
	e.path, e.wakeID = result.path, result.wakeID
	e.wait += wait
}

func (e requestExecution) finish(enteredWake bool) requestExecution {
	switch {
	case e.ambiguous || (enteredWake && e.path == ""):
		return requestExecution{}
	case e.path == "":
		return requestExecution{path: "warm"}
	default:
		return e
	}
}
