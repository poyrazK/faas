package main

import (
	"net/http"
	"sync/atomic"
	"time"

	"go.opentelemetry.io/otel/attribute"
	"go.opentelemetry.io/otel/codes"
	"go.opentelemetry.io/otel/propagation"
	oteltrace "go.opentelemetry.io/otel/trace"
	"go.opentelemetry.io/otel/trace/noop"

	"github.com/onebox-faas/faas/pkg/gateway"
	"github.com/onebox-faas/faas/pkg/state"
	"github.com/onebox-faas/faas/pkg/wire/otelinit"
)

// Scheduled and queued invocations (cron, queue, async invoke, delayed
// tasks) reach the guest through synthAdapter, which calls the forwarder
// directly and never passes the public handler's observe. A cron failing
// every 15 minutes for weeks was missing from request metrics, HTTP logs and
// telemetry (prod findings 2026-11-15 #7). Each delivery is now recorded the
// way an internal service call is (gateway.Handler.RecordServiceRequest):
// request-duration metrics and a telemetry row, with no financial usage
// event, since delivery is the platform's work, not ingress.

// invocationRequestObserver hands the public handler's recorder to the synth
// adapter, which runOnPool builds before runWithDeps builds the handler.
type invocationRequestObserver struct {
	fn atomic.Pointer[func(*http.Request, gateway.ServiceRequestObservation)]
}

func (o *invocationRequestObserver) set(fn func(*http.Request, gateway.ServiceRequestObservation)) {
	if o != nil && fn != nil {
		o.fn.Store(&fn)
	}
}

func (o *invocationRequestObserver) observe(r *http.Request, obs gateway.ServiceRequestObservation) {
	if o == nil {
		return
	}
	if fn := o.fn.Load(); fn != nil {
		(*fn)(r, obs)
	}
}

// startInvocationSpan gives a delivered invocation the trace context a public
// request gets from gateway.request. Without it the delivery's telemetry row
// had no trace ID and the guest got no traceparent, so the guest started its
// own root trace. Spans from that work (a cron tick calling another app, a
// queue consumer) then found no row of the producing app to merge into and
// were dropped after the no-row retries.
//
// Each delivery gets its own trace. It continues the traceparent the stored
// request carried (the producer's trace); otherwise it is a new root, linked
// to the delivery's surrounding span (a batch's gregale.invocation) rather
// than a child of it. A child would put every record of a batch on one
// trace, and the span writer merges a trace's spans into every row of the
// app carrying it, so each record's row would show all records' spans. The
// stored trace headers are dropped so the guest never pairs one trace's
// tracestate with another's traceparent; the forwarder injects the new
// context into the guest hop, and observeInvocation reads its trace ID from
// req. A debug mirror replay (publish=false) writes no row, so its guest
// spans could only be dropped: it gets no span.
func startInvocationSpan(req *http.Request, inv state.Invocation, publish bool) (*http.Request, oteltrace.Span) {
	if !publish {
		// A no-op span: ending it must not end the caller's span.
		return req, noop.Span{}
	}
	surrounding := oteltrace.SpanContextFromContext(req.Context())
	// Read the stored traceparent alone: with the surrounding span cleared,
	// an invalid header cannot fall back to it.
	cleared := oteltrace.ContextWithSpanContext(req.Context(), oteltrace.SpanContext{})
	stored := oteltrace.SpanContextFromContext(propagation.TraceContext{}.Extract(cleared, propagation.HeaderCarrier(req.Header)))
	req.Header.Del("Traceparent")
	req.Header.Del("Tracestate")
	opts := []oteltrace.SpanStartOption{oteltrace.WithAttributes(
		attribute.String("gregale.trigger.kind", string(inv.Source)),
		attribute.String("http.method", req.Method))}
	parent := req.Context()
	switch {
	case stored.IsValid():
		parent = oteltrace.ContextWithRemoteSpanContext(parent, stored)
	default:
		opts = append(opts, oteltrace.WithNewRoot())
	}
	if surrounding.IsValid() && surrounding.TraceID() != stored.TraceID() {
		opts = append(opts, oteltrace.WithLinks(oteltrace.Link{SpanContext: surrounding}))
	}
	ctx, span := otelinit.Tracer("trace").Start(parent, "gateway.invocation", opts...)
	//nolint:contextcheck // the span context derives from req.Context.
	return req.WithContext(ctx), span
}

// endInvocationSpan records the delivery's outcome on its span; the caller
// ends it.
func endInvocationSpan(span oteltrace.Span, status int, err error) {
	if err != nil {
		span.RecordError(err)
		span.SetStatus(codes.Error, err.Error())
		return
	}
	span.SetAttributes(attribute.Int("http.status_code", status))
	if status >= http.StatusInternalServerError {
		span.SetStatus(codes.Error, http.StatusText(status))
	}
}

// observeInvocation records one delivered invocation. A delivery that got no
// HTTP status (transport error, abort) is not a request and is left to the
// invocation ledger.
func (a *synthAdapter) observeInvocation(req *http.Request, target gateway.Target, inv state.Invocation, version state.InvocationVersion, started time.Time, status int) {
	if a.requestObserver == nil || status < 100 || status > 599 {
		return
	}
	// A verified deployment outside a release graph is an exact pin.
	deploymentPinned := version.DeploymentID != "" && version.ReleaseID == ""
	a.requestObserver.observe(req, gateway.ServiceRequestObservation{
		AccountID:        inv.AccountID,
		Target:           target,
		ProjectID:        version.ProjectID,
		Scope:            version.Scope,
		ReceivedAt:       started,
		LatencyMS:        int(max(time.Since(started), 0) / time.Millisecond),
		Status:           status,
		InvocationSource: string(inv.Source),
		DeploymentPinned: deploymentPinned,
	})
}
