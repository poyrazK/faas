package main

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"strings"
	"testing"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/gateway"
	"github.com/onebox-faas/faas/pkg/state"
	marketstore "github.com/onebox-faas/faas/pkg/state/market"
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

type fakeMarketJobs struct {
	calls  map[string]string // invocation to call
	tool   string
	err    error
	meters map[string]int64
	// result is whether a tool's result was reported, refusal what was kept.
	result  bool
	refusal string
}

func (f *fakeMarketJobs) JobCall(_ context.Context, invocationID string) (marketstore.ServedCall, error) {
	if f.err != nil {
		return marketstore.ServedCall{}, f.err
	}
	if call, ok := f.calls[invocationID]; ok {
		return marketstore.ServedCall{ID: call, Tool: f.tool}, nil
	}
	return marketstore.ServedCall{}, marketstore.ErrNotFound
}

func (f *fakeMarketJobs) ReportJob(_ context.Context, _ string, meters map[string]int64, toolResult bool) error {
	f.meters, f.result = meters, toolResult
	return nil
}

func (f *fakeMarketJobs) RefuseJob(_ context.Context, _ string, refusal []byte) error {
	f.refusal = string(refusal)
	return nil
}

// Only the platform's own record makes a job a marketplace call: anyone who
// can invoke an app can store its headers. A buyer does not pay for an answer
// that was cut off, so such a job fails.
func TestMarketJobIsFoundByItsRecord(t *testing.T) {
	headers, err := json.Marshal(map[string]string{api.MarketCallHeader: "call-forged", api.MarketSubscriptionHeader: "sub-1"})
	if err != nil {
		t.Fatal(err)
	}
	long := strings.Repeat("a", api.MaxAsyncInvocationResultBytes+1)
	for name, tc := range map[string]struct {
		jobs     *fakeMarketJobs
		body     string
		tooLarge bool
		wantErr  bool
	}{
		"ordinary job, long answer": {jobs: &fakeMarketJobs{}, body: long},
		"paid job":                  {jobs: &fakeMarketJobs{calls: map[string]string{"inv-1": "call-1"}}, body: "{}"},
		"paid job, long answer":     {jobs: &fakeMarketJobs{calls: map[string]string{"inv-1": "call-1"}}, body: long, tooLarge: true, wantErr: true},
		"store is down":             {jobs: &fakeMarketJobs{err: errors.New("database down")}, body: "{}", wantErr: true},
	} {
		t.Run(name, func(t *testing.T) {
			var got string
			a := &synthAdapter{marketJobs: tc.jobs, forward: func(gateway.Target) http.Handler {
				return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
					got = ""
					if _, paid := gateway.MarketJobMeters(r); paid {
						got = r.Header.Get(api.MarketCallHeader)
					}
					_, _ = w.Write([]byte(tc.body))
				})
			}}
			inv := state.Invocation{ID: "inv-1", AppID: "app-1", Source: state.InvocationAsyncInvoke, Headers: headers}
			_, _, _, err := a.forwardInvocationWithStatusAndBody(t.Context(), gateway.Target{InstanceID: "i", NodeID: "n"}, inv, state.InvocationVersion{}, true)
			if (err != nil) != tc.wantErr || errors.Is(err, gateway.ErrInvocationResultTooLarge) != tc.tooLarge {
				t.Fatalf("err = %v", err)
			}
			if want := tc.jobs.calls["inv-1"]; got != want {
				t.Fatalf("delivered for call %q, want %q", got, want)
			}
		})
	}
}

// An MCP server answers 200 to a tool call that failed. Such a job fails, so
// it is free, and the buyer still reads why.
func TestMarketJobReadsTheToolsAnswer(t *testing.T) {
	headers, err := json.Marshal(map[string]string{api.MarketCallHeader: "call-1", api.MarketSubscriptionHeader: "sub-1"})
	if err != nil {
		t.Fatal(err)
	}
	const done, bad = `{"content":[{"type":"text","text":"ok"}]}`, `{"content":[],"isError":true}`
	for name, tc := range map[string]struct {
		tool, body, want string
		app, code        int
	}{
		"result":         {"read", `{"jsonrpc":"2.0","id":"call-1","result":` + done + `}`, done, 200, 200},
		"stream":         {"read", "event: message\ndata: {\"jsonrpc\":\"2.0\",\"id\":\"call-1\",\"result\":" + done + "}\n\n", done, 200, 200},
		"tool error":     {"read", `{"jsonrpc":"2.0","id":"call-1","result":` + bad + `}`, bad, 200, 422},
		"protocol error": {"read", `{"jsonrpc":"2.0","id":"call-1","error":{"code":-32602}}`, `{"code":-32602}`, 200, 422},
		"no result":      {"read", "hello", `{"message":"the MCP server's response has no result for this call"}`, 200, 422},
		"a route's job":  {"", bad, bad, 200, 200},
		"tool redirect":  {"read", "", `{"message":"the service answered with a redirect (HTTP 307)"}`, 307, 422},
		"route redirect": {"", "", `{"message":"the service answered with a redirect (HTTP 303)"}`, 303, 422},
		"route refusal":  {"", bad, bad, 400, 400},
	} {
		t.Run(name, func(t *testing.T) {
			jobs := &fakeMarketJobs{calls: map[string]string{"inv-1": "call-1"}, tool: tc.tool}
			a := &synthAdapter{marketJobs: jobs, forward: func(gateway.Target) http.Handler {
				return http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
					w.WriteHeader(tc.app)
					_, _ = w.Write([]byte(tc.body))
				})
			}}
			inv := state.Invocation{ID: "inv-1", AppID: "app-1", Source: state.InvocationAsyncInvoke, Headers: headers, Payload: []byte(`{"id":"call-1"}`)}
			out, code, _, err := a.forwardInvocationWithStatusAndBody(t.Context(), gateway.Target{InstanceID: "i", NodeID: "n"}, inv, state.InvocationVersion{}, true)
			if err != nil || code != tc.code || string(out.Result) != tc.want || (out.State == state.InvocationFailed) != (tc.code != 200) {
				t.Fatalf("%d %s %s, %v", code, out.State, out.Result, err)
			}
			if kept := map[bool]string{true: tc.want}[tc.code != 200]; jobs.refusal != kept || jobs.result != (tc.tool != "" && tc.code == 200) {
				t.Fatalf("kept %q, reported a result: %v", jobs.refusal, jobs.result)
			}
		})
	}
}
