package main

import (
	"context"
	"encoding/json"
	"net/http"
	"testing"
	"time"

	"go.opentelemetry.io/otel"
	sdktrace "go.opentelemetry.io/otel/sdk/trace"
	oteltrace "go.opentelemetry.io/otel/trace"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/gateway"
	"github.com/onebox-faas/faas/pkg/state"
)

// A delivered invocation carries one trace from its telemetry row to the
// guest hop, so spans the guest exports for that work merge into the
// invocation's own row. Before, cron and queue deliveries were recorded with
// no trace ID and the guest started its own root trace: 2026-11-23..28 prod
// dropped 221 traces of one app's cron tick for want of a row.
func TestSynthAdapterDeliveryCarriesOneTrace(t *testing.T) {
	provider := sdktrace.NewTracerProvider(sdktrace.WithSampler(sdktrace.AlwaysSample()))
	previous := otel.GetTracerProvider()
	otel.SetTracerProvider(provider)
	t.Cleanup(func() {
		otel.SetTracerProvider(previous)
		_ = provider.Shutdown(context.Background())
	})

	ctx := context.Background()
	store := state.NewMemStore()
	account, err := store.CreateAccount(ctx, "synth-trace@example.test", api.PlanPro)
	if err != nil {
		t.Fatal(err)
	}
	app, err := store.CreateApp(ctx, state.App{AccountID: account.ID, Slug: "synth-trace", Type: state.AppTypeApp})
	if err != nil {
		t.Fatal(err)
	}
	dep, err := store.CreateDeployment(ctx, state.Deployment{AppID: app.ID, ImageDigest: "sha256:trace"})
	if err != nil {
		t.Fatal(err)
	}
	if err := store.MarkDeploymentLive(ctx, dep.ID); err != nil {
		t.Fatal(err)
	}
	instance, err := store.CreateInstance(ctx, app.ID, dep.ID, string(state.StateRunning), 128, "node", "")
	if err != nil {
		t.Fatal(err)
	}
	target := gateway.Target{DeploymentID: dep.ID, InstanceID: instance.ID, NodeID: instance.NodeID, WakeID: instance.WakeID}

	var observed, forwarded oteltrace.SpanContext
	var forwardedTraceState string
	observer := &invocationRequestObserver{}
	observer.set(func(r *http.Request, _ gateway.ServiceRequestObservation) {
		observed = oteltrace.SpanContextFromContext(r.Context())
	})
	adapter := &synthAdapter{store: store, requestObserver: observer, forward: func(gateway.Target) http.Handler {
		return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			forwarded = oteltrace.SpanContextFromContext(r.Context())
			forwardedTraceState = r.Header.Get("Tracestate")
			w.WriteHeader(http.StatusOK)
		})
	}}
	deliver := func(within context.Context, source state.InvocationSource, headers map[string]string) {
		t.Helper()
		observed, forwarded, forwardedTraceState = oteltrace.SpanContext{}, oteltrace.SpanContext{}, ""
		raw, err := json.Marshal(headers)
		if err != nil {
			t.Fatal(err)
		}
		inv, err := store.EnqueueInvocation(ctx, state.Invocation{AppID: app.ID, AccountID: account.ID,
			Source: source, Method: "POST", Path: "/tick", Headers: raw, DueAt: time.Now()})
		if err != nil {
			t.Fatal(err)
		}
		inv, err = store.ClaimInvocation(ctx, inv.ID, instance.ID, 30)
		if err != nil {
			t.Fatal(err)
		}
		if _, code, err := adapter.InvokeWithTargetStatus(within, app.ID, inv, target); err != nil || code != http.StatusOK {
			t.Fatalf("delivery: status %d, %v", code, err)
		}
		if !observed.IsValid() || observed.TraceID() != forwarded.TraceID() {
			t.Fatalf("row trace %v, guest trace %v; want one valid trace", observed.TraceID(), forwarded.TraceID())
		}
	}

	// A cron tick has no caller: each delivery starts its own root trace.
	deliver(ctx, state.InvocationCron, nil)
	first := observed.TraceID()
	deliver(ctx, state.InvocationCron, nil)
	if observed.TraceID() == first {
		t.Fatalf("two cron deliveries share trace %v", first)
	}

	// A queued call that stored its caller's traceparent continues that trace.
	const caller = "4bf92f3577b34da6a3ce929d0e0e4736"
	deliver(ctx, state.InvocationAsyncInvoke, map[string]string{"Traceparent": "00-" + caller + "-00f067aa0ba902b7-01"})
	if observed.TraceID().String() != caller {
		t.Fatalf("queued delivery trace %v; want caller %s", observed.TraceID(), caller)
	}

	// Records of one batch run under the batch's span but each gets its own
	// trace: the span writer merges a trace's spans into every row carrying
	// it. A stored tracestate whose traceparent is invalid never reaches the
	// guest beside the new trace.
	batchCtx, batch := otel.Tracer("test").Start(ctx, "gregale.invocation")
	defer batch.End()
	deliver(batchCtx, state.InvocationAsyncInvoke, map[string]string{"Traceparent": "garbage", "Tracestate": "vendor=x"})
	recordOne := observed.TraceID()
	deliver(batchCtx, state.InvocationAsyncInvoke, nil)
	if recordOne == batch.SpanContext().TraceID() || observed.TraceID() == batch.SpanContext().TraceID() || recordOne == observed.TraceID() {
		t.Fatalf("batch %v, records %v and %v; want distinct traces", batch.SpanContext().TraceID(), recordOne, observed.TraceID())
	}
	if forwardedTraceState != "" {
		t.Fatalf("guest got stale tracestate %q", forwardedTraceState)
	}
}

// A debug mirror replay writes no telemetry row, so a trace for it could
// only be dropped; its span is a no-op that ending cannot affect the caller's.
func TestStartInvocationSpanSkipsMirrorReplays(t *testing.T) {
	req, err := http.NewRequestWithContext(context.Background(), http.MethodPost, "/replay", nil)
	if err != nil {
		t.Fatal(err)
	}
	got, span := startInvocationSpan(req, state.Invocation{Source: state.InvocationAsyncInvoke}, false)
	if got != req || span.SpanContext().IsValid() {
		t.Fatalf("mirror replay got a span %v", span.SpanContext())
	}
}
