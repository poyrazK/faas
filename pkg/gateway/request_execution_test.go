package gateway

// adr: 127

import (
	"context"
	"testing"
	"time"
)

func TestWakeGateSharesExecutionEvidence(t *testing.T) {
	for _, tc := range []struct {
		path   string
		method WakeMethod
	}{
		{"snapshot_restore", WakeMethodSnapshotRestore},
		{"fresh_boot", WakeMethodColdBoot},
	} {
		t.Run(tc.path, func(t *testing.T) {
			ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
			defer cancel()
			gate := NewWakeGate(10, 5*time.Second)
			entered, release := make(chan struct{}), make(chan struct{})
			type result struct {
				observation requestExecution
				err         error
			}
			results := make(chan result, 4)
			enter := func() {
				var execution requestExecution
				req := context.WithValue(ctx, requestExecutionKey{}, &execution)
				err := gate.Wait(req, "app", "account", func() bool { return true }, func(wake context.Context) error {
					close(entered)
					select {
					case <-release:
						recordWakeResult(wake, "shared-wake", tc.method)
						return nil
					case <-ctx.Done():
						return ctx.Err()
					}
				}, nil, nil)
				results <- result{execution.finish(true), err}
			}
			go enter()
			select {
			case <-entered:
			case <-ctx.Done():
				t.Fatal("the wake never started")
			}
			for range 3 {
				go enter()
			}
			for gate.InflightWaiters("app") < cap(results) {
				select {
				case <-ctx.Done():
					t.Fatal("requests never entered the shared wake")
				case <-time.After(time.Millisecond):
				}
			}
			close(release)
			for range cap(results) {
				select {
				case got := <-results:
					e := got.observation
					if got.err != nil || e.path != tc.path || e.wakeID != "shared-wake" || e.wait <= 0 {
						t.Errorf("request: %+v, want evidence of the shared %s", got, tc.path)
					}
				case <-ctx.Done():
					t.Fatal("wake did not release all waiters")
				}
			}
		})
	}
}

func TestRequestExecutionDoesNotInferPath(t *testing.T) {
	if got := (requestExecution{}).finish(false); got.path != "warm" || got.wakeID != "" {
		t.Errorf("ordinary request: %+v", got)
	}
	if got := (requestExecution{}).finish(true); got.path != "" {
		t.Errorf("unattributed wait: %+v", got)
	}
	var execution requestExecution
	execution.addWake("first", WakeMethodSnapshotRestore, time.Millisecond)
	execution.addWake("second", WakeMethodColdBoot, time.Millisecond)
	if got := execution.finish(true); got != (requestExecution{}) {
		t.Errorf("request with more than one wake: %+v", got)
	}
}

// A wake started on another app's behalf (wake-ahead, service wakes) keeps the
// request's other values but never writes into its execution record.
func TestWakeOnAnotherAppsBehalfDoesNotTagTheRequest(t *testing.T) {
	var execution requestExecution
	ctx := context.WithValue(t.Context(), requestExecutionKey{}, &execution)
	detached := withoutRequestExecution(context.WithoutCancel(ctx))
	observeWakeWait(detached, requestExecution{path: "snapshot_restore", wakeID: "dependency"}, time.Second)
	if execution != (requestExecution{}) {
		t.Fatalf("dependency wake tagged the request: %+v", execution)
	}
	observeWakeWait(ctx, requestExecution{path: "fresh_boot", wakeID: "own"}, time.Millisecond)
	if got := execution.finish(true); got.wakeID != "own" || got.path != "fresh_boot" {
		t.Fatalf("own wake not recorded: %+v", got)
	}
	if plain := withoutRequestExecution(t.Context()); plain != t.Context() {
		t.Fatal("context without a record should pass through unchanged")
	}
}
