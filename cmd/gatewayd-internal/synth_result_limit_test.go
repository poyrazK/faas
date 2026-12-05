package main

import (
	"encoding/json"
	"errors"
	"net/http"
	"strings"
	"testing"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/gateway"
	"github.com/onebox-faas/faas/pkg/state"
)

// An async handler's response is kept up to its result limit. Above it a
// plain async invocation completes with a truncation marker, and a workflow
// step or operation fails with ErrInvocationResultTooLarge, so schedd never
// re-runs a handler that already finished (2026-11-29 async review).
func TestSynthAdapterCapsInvocationResult(t *testing.T) {
	for _, tc := range []struct {
		name        string
		inv         state.Invocation
		status      int
		body        string
		wantErr     bool
		wantMarker  bool
		wantState   state.InvocationState
		wantRawBody bool
	}{
		{name: "async under limit", inv: state.Invocation{Source: state.InvocationAsyncInvoke},
			body: `"` + strings.Repeat("a", api.MaxAsyncInvocationResultBytes-2) + `"`, wantState: state.InvocationDispatching, wantRawBody: true},
		{name: "async over limit", inv: state.Invocation{Source: state.InvocationAsyncInvoke},
			body: strings.Repeat("a", api.MaxAsyncInvocationResultBytes+1), wantMarker: true, wantState: state.InvocationDispatching},
		{name: "queue far over limit", inv: state.Invocation{Source: state.InvocationQueue},
			body: `{"x":"` + strings.Repeat("a", 4<<20) + `"}`, wantMarker: true, wantState: state.InvocationDispatching},
		{name: "text expands past limit", inv: state.Invocation{Source: state.InvocationCron},
			body: strings.Repeat("\x01", api.MaxAsyncInvocationResultBytes/2), wantMarker: true, wantState: state.InvocationDispatching},
		{name: "async 4xx over limit keeps failed state", inv: state.Invocation{Source: state.InvocationDelayedTask}, status: http.StatusBadRequest,
			body: strings.Repeat("a", api.MaxAsyncInvocationResultBytes+1), wantMarker: true, wantState: state.InvocationFailed},
		{name: "workflow step at exclusive limit", inv: state.Invocation{Source: state.InvocationSource("workflow")},
			body: `"` + strings.Repeat("a", api.MaxExclusiveResultBytes-2) + `"`, wantState: state.InvocationDispatching, wantRawBody: true},
		{name: "workflow step over limit", inv: state.Invocation{Source: state.InvocationSource("workflow")},
			body: strings.Repeat("a", api.MaxExclusiveResultBytes+1), wantErr: true},
		{name: "operation over limit", inv: state.Invocation{Source: state.InvocationAsyncInvoke, OperationID: "op-1", Headers: json.RawMessage(`{}`)},
			body: strings.Repeat("a", api.MaxExclusiveResultBytes+1), wantErr: true},
		{name: "managed operation over limit", inv: state.Invocation{Source: state.InvocationExclusiveOperation, ManagedOperationID: "mo-1"},
			body: strings.Repeat("a", api.MaxExclusiveResultBytes+1), wantErr: true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			a := &synthAdapter{forward: func(gateway.Target) http.Handler {
				return http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
					if tc.status != 0 {
						w.WriteHeader(tc.status)
					}
					// Several writes exercise the recorder's running count.
					for chunk := range chunks(tc.body, 64<<10) {
						_, _ = w.Write([]byte(chunk))
					}
				})
			}}
			inv := tc.inv
			inv.ID, inv.AppID = "inv-1", "app-1"
			out, _, _, err := a.forwardInvocationWithStatusAndBody(t.Context(), gateway.Target{InstanceID: "i", NodeID: "n"}, inv, state.InvocationVersion{}, true)
			if tc.wantErr {
				if !errors.Is(err, gateway.ErrInvocationResultTooLarge) {
					t.Fatalf("err = %v, want ErrInvocationResultTooLarge", err)
				}
				return
			}
			if err != nil {
				t.Fatalf("forward: %v", err)
			}
			if out.State != tc.wantState {
				t.Errorf("state = %q, want %q", out.State, tc.wantState)
			}
			if tc.wantRawBody && string(out.Result) != tc.body {
				t.Errorf("result has %d bytes, want the %d-byte body", len(out.Result), len(tc.body))
			}
			if tc.wantMarker {
				var marker struct {
					Truncated   bool  `json:"result_truncated"`
					ResultBytes int64 `json:"result_bytes"`
					LimitBytes  int   `json:"limit_bytes"`
				}
				if err := json.Unmarshal(out.Result, &marker); err != nil || !marker.Truncated ||
					marker.ResultBytes < int64(len(tc.body)) || marker.LimitBytes != api.MaxAsyncInvocationResultBytes {
					t.Errorf("result = %.200s, want a truncation marker for %d bytes", out.Result, len(tc.body))
				}
			}
		})
	}
}

// chunks yields s in chunks of at most n bytes.
func chunks(s string, n int) func(func(string) bool) {
	return func(yield func(string) bool) {
		for len(s) > 0 {
			k := min(n, len(s))
			if !yield(s[:k]) {
				return
			}
			s = s[k:]
		}
	}
}
