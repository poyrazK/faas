package main

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/gateway"
	"github.com/onebox-faas/faas/pkg/reqbudget"
	schedpkg "github.com/onebox-faas/faas/pkg/sched"
	"github.com/onebox-faas/faas/pkg/state"
)

type replayTestBackend struct {
	rule          gateway.MirrorRuleRow
	target        gateway.Target
	scheduleCalls atomic.Int32
}

func (b *replayTestBackend) Lookup(context.Context, string) (gateway.App, bool) {
	return gateway.App{ID: b.rule.AppID, AccountID: b.rule.AccountID}, true
}

func (b *replayTestBackend) Pick(string) gateway.PickResult {
	return gateway.PickResult{Target: b.target, OK: true, Picked: b.target.DeploymentID}
}

func (*replayTestBackend) HealthyCount(string) int { return 1 }

func (*replayTestBackend) Admit(context.Context, string, string, string, string, int) (string, gateway.WakeMethod, bool, error) {
	return "wake-source", gateway.WakeMethodColdBoot, false, nil
}

func (b *replayTestBackend) LookupMirrorRules(context.Context, string) ([]gateway.MirrorRuleRow, bool) {
	return []gateway.MirrorRuleRow{b.rule}, true
}

func (b *replayTestBackend) ScheduleMirror(context.Context, string, string, string) (string, string, error) {
	return "legacy-instance", "legacy-wake", nil
}

func (b *replayTestBackend) LookupMirrorRuleForReplay(context.Context, string, string) (gateway.MirrorRuleRow, bool, error) {
	return b.rule, true, nil
}

func (b *replayTestBackend) ScheduleMirrorTarget(context.Context, string, string, string) (gateway.Target, error) {
	b.scheduleCalls.Add(1)
	return b.target, nil
}

func TestSynthAdapterForwardInvocationStampsPlatformHeaders(t *testing.T) {
	a := &synthAdapter{
		forward: func(target gateway.Target) http.Handler {
			if target.InstanceID != "instance-1" || target.NodeID != "node-1" {
				t.Fatalf("target = %#v, want instance/node target", target)
			}
			return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				body, _ := io.ReadAll(r.Body)
				for key, want := range map[string]string{
					"x-faas-invocation-id":     "inv-1",
					"x-faas-app-id":            "app-1",
					"x-faas-invocation-source": "async_invoke",
					"x-faas-instance":          "instance-1",
					"x-faas-node":              "node-1",
				} {
					if got := r.Header.Get(key); got != want {
						t.Errorf("%s = %q, want %q", key, got, want)
					}
				}
				if string(body) != `{"hello":"world"}` {
					t.Errorf("body = %q, want request payload", body)
				}
				w.Header().Set("content-type", "application/json")
				_, _ = w.Write([]byte(`{"ok":true}`))
			})
		},
	}
	out, err := a.forwardInvocation(context.Background(), gateway.Target{
		InstanceID: "instance-1",
		NodeID:     "node-1",
	}, state.Invocation{
		ID:      "inv-1",
		AppID:   "app-1",
		Source:  state.InvocationAsyncInvoke,
		Method:  http.MethodPost,
		Path:    "/e2e",
		Payload: []byte(`{"hello":"world"}`),
	})
	if err != nil {
		t.Fatalf("forwardInvocation: %v", err)
	}
	if string(out.Result) != `{"ok":true}` {
		t.Fatalf("result = %s, want response body", out.Result)
	}
	if out.State != state.InvocationDispatching {
		t.Fatalf("state = %q, want dispatching", out.State)
	}
}

// ADR-1180: a synthetic invocation reaches the guest with the app's async
// timeout as its deadline, so the runner lets it run past 30 s.
func TestSynthAdapterSendsTheAppsAsyncDeadline(t *testing.T) {
	ctx := context.Background()
	store := state.NewMemStore()
	account, err := store.CreateAccount(ctx, "async-deadline@example.test", api.PlanPro)
	if err != nil {
		t.Fatal(err)
	}
	for _, tc := range []struct {
		slug            string
		requestTimeoutS int
		wantMs          int64
	}{
		{slug: "default-timeout", wantMs: 30_000},
		{slug: "short-timeout", requestTimeoutS: 3, wantMs: 30_000},
		{slug: "long-timeout", requestTimeoutS: 120, wantMs: 120_000},
		{slug: "over-ceiling", requestTimeoutS: 900, wantMs: 300_000},
	} {
		app, err := store.CreateApp(ctx, state.App{AccountID: account.ID, Slug: tc.slug, Type: state.AppTypeFunction,
			Manifest: state.AppManifest{RequestTimeoutS: tc.requestTimeoutS}})
		if err != nil {
			t.Fatal(err)
		}
		var got int64
		a := &synthAdapter{store: store, forward: func(gateway.Target) http.Handler {
			return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				if b, ok := reqbudget.FromContext(r.Context()); ok {
					got = b.Remaining(time.Time{}).Milliseconds()
				}
				w.WriteHeader(http.StatusOK)
			})
		}}
		// The deadline is stamped after dispatch verification (ADR-570),
		// which invocation_scope_test.go covers; call the forwarding layer.
		if _, _, _, err := a.forwardInvocationWithStatusAndBody(ctx, gateway.Target{InstanceID: "i", NodeID: "n"},
			state.Invocation{ID: "inv-" + tc.slug, AppID: app.ID, Source: state.InvocationAsyncInvoke}, state.InvocationVersion{}, false); err != nil {
			t.Fatalf("%s: forwardInvocation: %v", tc.slug, err)
		}
		// The budget starts at the timeout and only counts down.
		if got > tc.wantMs || got < tc.wantMs-5_000 {
			t.Errorf("%s: deadline %d ms, want about %d ms", tc.slug, got, tc.wantMs)
		}
	}
}

func TestSynthAdapterDefaultsJSONContentTypeOnlyForGeneratedPayloads(t *testing.T) {
	for _, tc := range []struct {
		name    string
		source  state.InvocationSource
		payload string
		headers string
		want    string
	}{
		{name: "sync and async invoke", source: state.InvocationAsyncInvoke, payload: `{"value":1}`, want: "application/json"},
		{name: "application message and queue", source: state.InvocationQueue, payload: `{"value":1}`, want: "application/json"},
		{name: "delayed task", source: state.InvocationDelayedTask, payload: `{"value":1}`, want: "application/json"},
		{name: "cron", source: state.InvocationCron, payload: `{"value":1}`, want: "application/json"},
		{name: "explicit text media type", source: state.InvocationAsyncInvoke, payload: `{"value":1}`, headers: `{"content-type":"text/plain"}`, want: "text/plain"},
		{name: "explicit empty media type", source: state.InvocationAsyncInvoke, payload: `{"value":1}`, headers: `{"Content-Type":""}`},
		{name: "no payload", source: state.InvocationAsyncInvoke},
		{name: "non JSON payload", source: state.InvocationAsyncInvoke, payload: `raw`},
		{name: "inbound webhook", source: state.InvocationInboundWebhook, payload: `{"value":1}`},
		{name: "replayed request", source: state.InvocationReplay, payload: `{"value":1}`},
	} {
		t.Run(tc.name, func(t *testing.T) {
			a := &synthAdapter{forward: func(gateway.Target) http.Handler {
				return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
					if got := r.Header.Get("Content-Type"); got != tc.want {
						t.Errorf("Content-Type = %q, want %q", got, tc.want)
					}
					body, err := io.ReadAll(r.Body)
					if err != nil || string(body) != tc.payload {
						t.Errorf("body = %q, err = %v, want %q", body, err, tc.payload)
					}
					_, _ = w.Write([]byte(`{"ok":true}`))
				})
			}}
			_, err := a.forwardInvocation(context.Background(), gateway.Target{InstanceID: "instance-1", NodeID: "node-1"}, state.Invocation{
				ID: "inv-1", AppID: "app-1", Source: tc.source, Payload: []byte(tc.payload), Headers: []byte(tc.headers),
			})
			if err != nil {
				t.Fatal(err)
			}
		})
	}
}

func TestSynthAdapterForwardInvocationMarksHandlerErrorFailed(t *testing.T) {
	a := &synthAdapter{forward: func(gateway.Target) http.Handler {
		return http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
			w.WriteHeader(http.StatusInternalServerError)
			_, _ = w.Write([]byte(`{"error":"handler_error","message":"boom"}`))
		})
	}}
	out, statusCode, err := a.forwardInvocationWithStatus(context.Background(), gateway.Target{
		InstanceID: "instance-1", NodeID: "node-1",
	}, state.Invocation{ID: "inv-1", AppID: "app-1", Source: state.InvocationAsyncInvoke})
	if err != nil {
		t.Fatalf("forwardInvocationWithStatus: %v", err)
	}
	if statusCode != http.StatusInternalServerError || out.State != state.InvocationFailed {
		t.Fatalf("status/state = %d/%q, want 500/failed", statusCode, out.State)
	}
	if !strings.Contains(string(out.Result), "handler_error") {
		t.Fatalf("result = %s", out.Result)
	}
}

func TestSynthAdapterReturnsBoundedScheduledOutcomeCode(t *testing.T) {
	a := &synthAdapter{forward: func(gateway.Target) http.Handler {
		return http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
			w.Header().Set(api.ScheduledOutcomeCodeHeader, "invalid_record")
			w.WriteHeader(http.StatusOK)
			_, _ = w.Write([]byte(`{"ok":true}`))
		})
	}}
	out, status, err := a.forwardInvocationWithStatus(context.Background(), gateway.Target{
		InstanceID: "instance-1", NodeID: "node-1",
	}, state.Invocation{ID: "inv-cron", AppID: "app-1", Source: state.InvocationCron})
	if err != nil || status != http.StatusOK || out.OutcomeCode != "invalid_record" {
		t.Fatalf("scheduled response = code %q status %d err %v", out.OutcomeCode, status, err)
	}
}

func TestScheduledInvocationOutcomeCodeRejectsMalformedOrAmbiguousHeaders(t *testing.T) {
	for name, values := range map[string][]string{
		"missing": {}, "uppercase": {"Invalid"}, "whitespace": {" invalid"},
		"too long": {strings.Repeat("a", 65)}, "multiple": {"one", "two"},
	} {
		t.Run(name, func(t *testing.T) {
			header := make(http.Header)
			for _, value := range values {
				header.Add(api.ScheduledOutcomeCodeHeader, value)
			}
			if got := scheduledInvocationOutcomeCode(header); got != "" {
				t.Fatalf("scheduledInvocationOutcomeCode = %q; want empty", got)
			}
		})
	}
}

func TestSynthAdapterForwardInvocationKeepsOrdinaryServerErrorRetryable(t *testing.T) {
	var forwarded gateway.Target
	a := &synthAdapter{forward: func(target gateway.Target) http.Handler {
		forwarded = target
		return http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
			w.WriteHeader(http.StatusServiceUnavailable)
			_, _ = w.Write([]byte(`{"error":"upstream_unavailable"}`))
		})
	}}
	out, statusCode, err := a.InvokeWithTargetStatus(context.Background(), "app-1", state.Invocation{
		ID: "inv-1", Source: state.InvocationAsyncInvoke,
	}, gateway.Target{InstanceID: "instance-1", NodeID: "node-1"})
	if err != nil {
		t.Fatalf("InvokeWithTargetStatus: %v", err)
	}
	if statusCode != http.StatusServiceUnavailable || out.State != state.InvocationDispatching {
		t.Fatalf("status/state = %d/%q, want 503/dispatching", statusCode, out.State)
	}
	if forwarded.AppID != "app-1" {
		t.Fatalf("forwarded target app_id = %q, want authoritative invocation app_id", forwarded.AppID)
	}
	if out.AppID != "app-1" {
		t.Fatalf("result app_id = %q, want authoritative invocation app_id", out.AppID)
	}
}

func TestSynthAdapterDebugReplayUsesMirrorTargetAndStripsMetadata(t *testing.T) {
	b := &replayTestBackend{
		rule: gateway.MirrorRuleRow{
			ID:                 "rule-1",
			AccountID:          "acct-1",
			AppID:              "app-1",
			SourceDeploymentID: "dep-source",
			MirrorDeploymentID: "dep-mirror",
			Enabled:            true,
		},
		target: gateway.Target{NodeID: "node-mirror", InstanceID: "instance-mirror", DeploymentID: "dep-mirror"},
	}
	metadata, err := json.Marshal(map[string]string{
		api.DebugReplayRequestIDHeader:     "request-1",
		api.DebugReplayDeploymentIDHeader:  "dep-source",
		api.DebugReplayMirrorRuleIDHeader:  "rule-1",
		api.DebugReplaySourceStatusHeader:  "200",
		api.DebugReplaySourceLatencyHeader: "12",
		api.DebugReplayTraceIDHeader:       "trace-1",
	})
	if err != nil {
		t.Fatalf("marshal metadata: %v", err)
	}
	a := &synthAdapter{
		backend: b,
		forward: func(target gateway.Target) http.Handler {
			if target != b.target {
				t.Fatalf("target = %#v, want mirror target %#v", target, b.target)
			}
			return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				body, _ := io.ReadAll(r.Body)
				if len(body) != 0 {
					t.Errorf("replay body = %q, want empty body", body)
				}
				for _, key := range []string{
					api.DebugReplayRequestIDHeader,
					api.DebugReplayDeploymentIDHeader,
					api.DebugReplayMirrorRuleIDHeader,
				} {
					if got := r.Header.Get(key); got != "" {
						t.Errorf("replay leaked %s=%q to mirror", key, got)
					}
				}
				if got := r.Header.Get("X-Trace-Id"); got != "trace-1" {
					t.Errorf("trace header = %q, want retained trace id", got)
				}
				w.WriteHeader(http.StatusOK)
			})
		},
	}
	out, status, err := a.InvokeWithStatus(context.Background(), "app-1", state.Invocation{
		ID:        "inv-1",
		AppID:     "app-1",
		AccountID: "acct-1",
		Source:    state.InvocationReplay,
		Method:    http.MethodGet,
		Path:      "/replayed",
		Payload:   []byte(`{"sensitive":"discard"}`),
		Headers:   metadata,
	})
	if err != nil {
		t.Fatalf("InvokeWithStatus: %v", err)
	}
	if status != http.StatusOK {
		t.Fatalf("status = %d, want 200", status)
	}
	if b.scheduleCalls.Load() != 1 {
		t.Fatalf("ScheduleMirrorTarget calls = %d, want 1", b.scheduleCalls.Load())
	}
	var result struct {
		SourceStatusCode int  `json:"source_status_code"`
		MirrorStatusCode int  `json:"mirror_status_code"`
		StatusDiff       bool `json:"status_diff"`
		Crashed          bool `json:"crashed"`
	}
	if err := json.Unmarshal(out.Result, &result); err != nil {
		t.Fatalf("decode replay result %q: %v", out.Result, err)
	}
	if result.SourceStatusCode != 200 || result.MirrorStatusCode != 200 || result.StatusDiff || result.Crashed {
		t.Fatalf("replay result = %+v, want matching healthy statuses", result)
	}
}

// A telemetry replay has no body, so an unsafe method needs the mirror rule's
// own allow_unsafe_methods opt-in, as live mirroring does. With it, a bodyless
// POST is run but its comparison is marked incomplete rather than a diff.
func TestSynthAdapterDebugReplayUnsafeMethodNeedsRuleOptIn(t *testing.T) {
	metadata, err := json.Marshal(map[string]string{
		api.DebugReplayRequestIDHeader:     "request-1",
		api.DebugReplayDeploymentIDHeader:  "dep-source",
		api.DebugReplayMirrorRuleIDHeader:  "rule-1",
		api.DebugReplaySourceStatusHeader:  "201",
		api.DebugReplaySourceLatencyHeader: "12",
	})
	if err != nil {
		t.Fatalf("marshal metadata: %v", err)
	}
	for _, allowUnsafe := range []bool{false, true} {
		b := &replayTestBackend{
			rule: gateway.MirrorRuleRow{
				ID: "rule-1", AccountID: "acct-1", AppID: "app-1",
				SourceDeploymentID: "dep-source", MirrorDeploymentID: "dep-mirror",
				Enabled: true, AllowUnsafeMethods: allowUnsafe,
			},
			target: gateway.Target{NodeID: "node-mirror", InstanceID: "instance-mirror", DeploymentID: "dep-mirror"},
		}
		a := &synthAdapter{
			backend: b,
			forward: func(gateway.Target) http.Handler {
				return http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
					w.WriteHeader(http.StatusBadRequest)
				})
			},
		}
		out, _, err := a.InvokeWithStatus(context.Background(), "app-1", state.Invocation{
			ID: "inv-1", AppID: "app-1", AccountID: "acct-1", Source: state.InvocationReplay,
			Method: http.MethodPost, Path: "/orders", Headers: metadata,
		})
		if !allowUnsafe {
			if !errors.Is(err, schedpkg.ErrPermanentInvoke) {
				t.Fatalf("safe-only rule: err = %v, want permanent refusal", err)
			}
			if b.scheduleCalls.Load() != 0 {
				t.Fatalf("safe-only rule scheduled the mirror target %d times", b.scheduleCalls.Load())
			}
			continue
		}
		if err != nil {
			t.Fatalf("opted-in rule: %v", err)
		}
		var result struct {
			StatusDiff           bool `json:"status_diff"`
			ComparisonIncomplete bool `json:"comparison_incomplete"`
		}
		if err := json.Unmarshal(out.Result, &result); err != nil {
			t.Fatalf("decode replay result %q: %v", out.Result, err)
		}
		if result.StatusDiff || !result.ComparisonIncomplete {
			t.Fatalf("bodyless POST result = %+v, want incomplete and no status diff", result)
		}
	}
}

func TestSynthAdapterSanitizedReplayForwardsPayloadAndComparesBodyHash(t *testing.T) {
	const responseBody = `{"result":"same"}`
	expectedHash := sha256.Sum256([]byte(responseBody))
	b := &replayTestBackend{
		rule: gateway.MirrorRuleRow{
			ID: "rule-1", AccountID: "acct-1", AppID: "app-1",
			SourceDeploymentID: "dep-source", MirrorDeploymentID: "dep-mirror",
			Enabled: true, IncludeBody: true, RedactHeaders: []string{"X-Tenant-Secret"},
		},
		target: gateway.Target{NodeID: "node-mirror", InstanceID: "instance-mirror", DeploymentID: "dep-mirror"},
	}
	metadata, err := json.Marshal(map[string]string{
		api.DebugReplayRequestIDHeader:        "request-1",
		api.DebugReplayDeploymentIDHeader:     "dep-source",
		api.DebugReplayMirrorRuleIDHeader:     "rule-1",
		api.DebugReplaySourceStatusHeader:     "200",
		api.DebugReplaySourceBodyHashHeader:   hex.EncodeToString(expectedHash[:]),
		api.DebugReplaySanitizedPayloadHeader: "true",
		"Content-Type":                        "application/json",
		"X-Keep":                              "safe",
		"Authorization":                       "Bearer must-not-pass",
		"X-Tenant-Secret":                     "must-not-pass",
	})
	if err != nil {
		t.Fatal(err)
	}
	a := &synthAdapter{
		backend: b,
		store:   state.NewMemStore(),
		forward: func(gateway.Target) http.Handler {
			return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				body, _ := io.ReadAll(r.Body)
				if string(body) != `{"order":"sanitized"}` {
					t.Errorf("body = %q", body)
				}
				if r.URL.RequestURI() != "/checkout?dry_run=1" || r.Header.Get("X-Keep") != "safe" {
					t.Errorf("request uri/headers = %q %#v", r.URL.RequestURI(), r.Header)
				}
				if r.Header.Get("Authorization") != "" || r.Header.Get("X-Tenant-Secret") != "" || r.Header.Get(api.DebugReplayRequestIDHeader) != "" {
					t.Errorf("sensitive/internal headers leaked: %#v", r.Header)
				}
				_, _ = w.Write([]byte(responseBody))
			})
		},
	}
	out, status, err := a.InvokeWithStatus(context.Background(), "app-1", state.Invocation{
		ID: "inv-1", AppID: "app-1", AccountID: "acct-1", Source: state.InvocationReplay,
		Method: http.MethodPost, Path: "/checkout?dry_run=1", Payload: json.RawMessage(`{"order":"sanitized"}`), Headers: metadata,
	})
	if err != nil || status != http.StatusOK {
		t.Fatalf("InvokeWithStatus status=%d err=%v", status, err)
	}
	var result api.DebugReplayComparison
	if err := json.Unmarshal(out.Result, &result); err != nil {
		t.Fatal(err)
	}
	if result.StatusDiff || result.BodyDiff || result.Crashed {
		t.Fatalf("comparison = %+v", result)
	}
	rows, err := a.store.ListMirrorResults(context.Background(), "rule-1", time.Time{}, 10)
	if err != nil || len(rows) != 1 {
		t.Fatalf("mirror ledger rows = %d, err=%v; want one result", len(rows), err)
	}
	if len(rows[0].BodyHash) != 0 || len(rows[0].SourceBodyHash) != 0 {
		t.Fatalf("debug replay persisted raw response hashes: body=%x source=%x", rows[0].BodyHash, rows[0].SourceBodyHash)
	}
}

func TestSynthAdapterPreservesWorkflowRetryAfter(t *testing.T) {
	a := &synthAdapter{forward: func(gateway.Target) http.Handler {
		return http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
			w.Header().Set("Retry-After", "120")
			w.WriteHeader(http.StatusTooManyRequests)
		})
	}}
	before := time.Now().UTC()
	out, status, err := a.forwardInvocationWithStatus(context.Background(), gateway.Target{InstanceID: "instance-1", NodeID: "node-1"}, state.Invocation{ID: "inv-1", AppID: "app-1", Source: state.InvocationSource("workflow")})
	if err != nil || status != http.StatusTooManyRequests || api.WorkflowRetryAfter(out.ResponseRetryAfter, time.Now().UTC()).Before(before.Add(120*time.Second)) {
		t.Fatalf("response=%+v status=%d err=%v", out, status, err)
	}
}

// production-us hunt #5 (H5-44): only schedd's workflow orchestrator may
// assert workflow step identity to the guest; a queued or CLI envelope that
// carries the same headers loses them.
func TestSynthAdapterKeepsWorkflowHeadersOnlyForWorkflowInvocations(t *testing.T) {
	headers := `{"X-Faas-Workflow-Run-Id":"run-1","X-Faas-Workflow-Step":"charge","X-Faas-Workflow-Attempt":"2"}`
	for _, tc := range []struct {
		source state.InvocationSource
		want   string
	}{
		{state.InvocationSource("workflow"), "2"},
		{state.InvocationQueue, ""},
		{state.InvocationAsyncInvoke, ""},
	} {
		var got string
		a := &synthAdapter{forward: func(gateway.Target) http.Handler {
			return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				got = r.Header.Get(api.WorkflowAttemptHeader)
				_, _ = w.Write([]byte(`{}`))
			})
		}}
		if _, err := a.forwardInvocation(context.Background(), gateway.Target{InstanceID: "instance-1", NodeID: "node-1"}, state.Invocation{
			ID: "inv-1", AppID: "app-1", Source: tc.source, Headers: []byte(headers),
		}); err != nil {
			t.Fatal(err)
		}
		if got != tc.want {
			t.Errorf("source %s: attempt header = %q, want %q", tc.source, got, tc.want)
		}
	}
}
