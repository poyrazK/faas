package main

import (
	"net/http"
	"sync/atomic"
	"time"

	"go.opentelemetry.io/otel/attribute"
	"go.opentelemetry.io/otel/codes"
	"go.opentelemetry.io/otel/propagation"
	oteltrace "go.opentelemetry.io/otel/trace"

	"github.com/onebox-faas/faas/pkg/gateway"
	"github.com/onebox-faas/faas/pkg/state"
	pkgtrace "github.com/onebox-faas/faas/pkg/trace"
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
// were dropped after the no-row retries. The span continues the caller's
// context when the delivery already has one (a batch's gregale.invocation)
// or the stored request carried a valid traceparent; otherwise it starts a
// root. The forwarder injects it into the guest hop, and observeInvocation
// reads its trace ID from req.
func startInvocationSpan(req *http.Request, inv state.Invocation) (*http.Request, oteltrace.Span) {
	parent := req.Context()
	if !oteltrace.SpanContextFromContext(parent).IsValid() {
		parent = propagation.TraceContext{}.Extract(parent, propagation.HeaderCarrier(req.Header))
	}
	ctx, span := pkgtrace.StartSpan(parent, "gateway.invocation",
		attribute.String("gregale.trigger.kind", string(inv.Source)),
		attribute.String("http.method", req.Method))
	//nolint:contextcheck // the span context derives from req.Context.
	return req.WithContext(ctx), span
}

// endInvocationSpan records the delivery's outcome on its span; the caller
// ends it.
func endInvocationSpan(span oteltrace.Span, status int, err error) {
	if err != nil {
		span.SetStatus(codes.Error, "forward failed")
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
func (a *synthAdapter) observeInvocation(req *http.Request, target gateway.Target, inv state.Invocation, started time.Time, status int) {
	if a.requestObserver == nil || status < 100 || status > 599 {
		return
	}
	a.requestObserver.observe(req, gateway.ServiceRequestObservation{
		AccountID:        inv.AccountID,
		Target:           target,
		ReceivedAt:       started,
		LatencyMS:        int(max(time.Since(started), 0) / time.Millisecond),
		Status:           status,
		InvocationSource: string(inv.Source),
	})
}
