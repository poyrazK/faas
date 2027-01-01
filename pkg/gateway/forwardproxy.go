// Issue #98 / ADR-028: gatewayd-internal's HTTP→gRPC forwarder.
//
// gatewayd-internal's hot path looks up the compute_node.id an instance lives on
// (cached in PGBackend.targets after Wake) and forwards the inbound HTTP
// request to vmmd's ForwardHTTP RPC. vmmd then nsenter's the per-instance
// netns and dials netns.GuestIP:netns.AppPort on the inner side (see
// pkg/vmmdgrpc/forward.go). This file is the gateway-side half of that
// bridge.
//
// Why HTTP→gRPC and not direct HTTP to the overlay: vmmd's only listener
// is its gRPC server (issue #95), so reusing it for the bridge keeps the
// transport stack flat. Adding a second listener per vmmd box would
// double the surface for the §11 auth model (unix-socket mode 0660 +
// group-`faas` for v1.0, mTLS for multi-host) and we already have mTLS
// from issue #95 — forwarding over the same gRPC channel reuses the
// certs, the overlay dial (pkg/wire.DialContext), and the auth shape.
//
// Per-node client caching: each compute_node gets one *grpc.ClientConn
// cached for the process lifetime. The first request to a node pays the
// dial cost (≈30-80 ms on the Lima arm64 nested-KVM guest, plus mTLS
// handshake); subsequent requests hit the cached conn. Eviction is the
// LISTEN/NOTIFY channel `compute_node_changed` which the cache listens
// on; an admin DELETE /v1/compute-nodes or a stale-heartbeat
// deactivation drops the cached conn so the next request re-dials
// against the fresh node row.

package gateway

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"github.com/onebox-faas/faas/pkg/logsanitize"
	"io"
	"log/slog"
	"net/http"
	"strconv"
	"strings"
	"sync"
	"time"

	forwardpb "github.com/onebox-faas/faas/api/proto/onebox/faas/forward/v1"
	vmmdpb "github.com/onebox-faas/faas/api/proto/onebox/faas/vmmd/v1"
	"github.com/onebox-faas/faas/pkg/api"
	evts "github.com/onebox-faas/faas/pkg/events"
	"github.com/onebox-faas/faas/pkg/gateway/drain"
	"github.com/onebox-faas/faas/pkg/gateway/egresssink"
	"github.com/onebox-faas/faas/pkg/reqbudget"
	"github.com/onebox-faas/faas/pkg/wire"
	"github.com/prometheus/client_golang/prometheus"
	"google.golang.org/grpc"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"
)

type syntheticInvocationContextKey struct{}

type trustedServiceCallerAssertionContextKey struct{}

// trustedServiceCallerEnvContextKey marks a request whose preview markers
// (X-Faas-Caller-Env, X-Faas-Caller-Preview-Of) ServiceProxy set after
// resolving the caller. They are documented for the target to read, so they
// must cross the guest boundary; customer-authored copies never carry the
// mark and stay stripped (ADR-20261107090000).
type trustedServiceCallerEnvContextKey struct{}

// WithSyntheticInvocation marks an internal scheduler-to-runner request.
// Platform-owned invocation metadata may cross the vmmd HTTP bridge only for
// this context; ordinary customer requests keep the x-faas-* strip policy.
func WithSyntheticInvocation(ctx context.Context) context.Context {
	return context.WithValue(ctx, syntheticInvocationContextKey{}, true)
}

// isPlatformDeliveryHeader reports a header only the platform may set on a
// request it delivers: operation headers, event delivery metadata
// (x-gregale-event-*) and verified inbound webhook metadata
// (x-gregale-webhook-*). A public request carrying one has it dropped. The
// webhook prefix was not dropped, so any caller could send
// `X-Gregale-Webhook-Provider: stripe` to an app (production-us 2026-11-07).
// The batched trigger marker (X-Gregale-Batch-Size) was missing too, and the
// SDKs take a request carrying it for a broker batch (prod hunt r80). The
// send() completion header was not dropped either, so any caller could post
// a forged "succeeded" completion to a function (async assessment
// 2026-11-28). The async hop count is platform-stamped too: a caller who set
// it high could get the app's own async work dead-lettered
// (ADR-20261201020000).
func isPlatformDeliveryHeader(name string) bool {
	return api.IsReservedOperationHeader(name) || api.HasLowerPrefix(name, "x-gregale-event-") || api.HasLowerPrefix(name, "x-gregale-webhook-") ||
		strings.EqualFold(name, api.TriggerBatchSizeHeader) || strings.EqualFold(name, api.InvocationCompletionHeader) ||
		strings.EqualFold(name, api.AsyncHopHeader)
}

func isSyntheticInvocation(ctx context.Context) bool {
	v, _ := ctx.Value(syntheticInvocationContextKey{}).(bool)
	return v
}

// guestReceivesFaasHeader reports whether an x-faas-* header may cross the
// guest boundary. The guest receives platform-authored identity, client IP,
// and invocation headers. Only a scheduler-marked synthetic request may carry
// invocation source and the workflow step headers; customer-authored values
// remain internal. Dropping the workflow headers broke the documented
// X-Faas-Workflow-Attempt contract (production-us hunt #5, H5-44).
func guestReceivesFaasHeader(ctx context.Context, name string) bool {
	return guestFaasHeaderPolicyFrom(ctx).receives(name)
}

// guestFaasHeaderPolicy is guestReceivesFaasHeader with its context marks
// read once. The forwarders classify every x-faas-* header of a request, and
// each mark is a context.Value walk of the request's ~60-layer context chain;
// the request context does not change while its headers are classified, so
// reading the marks once gives every header the same answer.
type guestFaasHeaderPolicy struct {
	callerAssertion bool // trustedServiceCallerAssertionContextKey
	callerEnv       bool // trustedServiceCallerEnvContextKey
	synthetic       bool // syntheticInvocationContextKey
	market          bool // marketHeadersKey
	sandboxCaller   bool // trustedSandboxCallerContextKey
}

func guestFaasHeaderPolicyFrom(ctx context.Context) guestFaasHeaderPolicy {
	var p guestFaasHeaderPolicy
	p.callerAssertion, _ = ctx.Value(trustedServiceCallerAssertionContextKey{}).(bool)
	p.callerEnv, _ = ctx.Value(trustedServiceCallerEnvContextKey{}).(bool)
	p.synthetic = isSyntheticInvocation(ctx)
	p.market, _ = ctx.Value(marketHeadersKey{}).(bool)
	p.sandboxCaller, _ = ctx.Value(trustedSandboxCallerContextKey{}).(bool)
	return p
}

func (p guestFaasHeaderPolicy) receives(name string) bool {
	return (p.callerAssertion && strings.EqualFold(name, ServiceCallerAssertionHeader)) ||
		(p.callerEnv && (strings.EqualFold(name, ServiceCallerEnvHeader) || strings.EqualFold(name, ServiceCallerPreviewOfHeader))) ||
		(p.sandboxCaller && (strings.EqualFold(name, api.SandboxCallerHeader) || strings.EqualFold(name, api.AgentRunCallerHeader) || strings.EqualFold(name, api.AgentCallerHeader))) ||
		strings.EqualFold(name, api.InvocationIDHeader) ||
		(p.market && (strings.EqualFold(name, api.MarketSubscriptionHeader) || strings.EqualFold(name, api.MarketCallHeader))) ||
		(p.synthetic && (strings.EqualFold(name, api.InvocationSourceHeader) || api.IsInvocationAttemptHeader(name) || api.IsWorkflowStepHeader(name))) ||
		api.IsGuestIdentityHeader(name) ||
		api.IsOutboundWebhookHeader(name) ||
		strings.EqualFold(name, wire.ClientIPHeader)
}

// guestDeadlineHeader tells the guest how long the request may still run:
// the request budget left at dispatch (ADR-1150). The function runner bounds
// the invocation by it. Customer-supplied x-faas-* headers are dropped before
// this is appended, so the guest only ever sees the platform's value. A
// request without a budget (synthetic invocations) carries none.
func guestDeadlineHeader(ctx context.Context) (*vmmdpb.Header, bool) {
	b, ok := reqbudget.FromContext(ctx)
	if !ok {
		return nil, false
	}
	remaining := b.Remaining(time.Time{})
	if remaining <= 0 {
		return nil, false
	}
	return &vmmdpb.Header{Name: api.DeadlineHeader, Value: strconv.FormatInt(remaining.Milliseconds(), 10)}, true
}

// withTrustedServiceCallerAssertion marks the assertion that ServiceProxy
// minted after resolving and authorizing a service caller. Customer-supplied
// x-faas-* headers remain stripped at the guest boundary; only this
// platform-authored assertion may cross it.
func withTrustedServiceCallerAssertion(r *http.Request) *http.Request {
	return r.WithContext(context.WithValue(r.Context(), trustedServiceCallerAssertionContextKey{}, true))
}

func isTrustedServiceCallerAssertion(ctx context.Context, header string) bool {
	trusted, _ := ctx.Value(trustedServiceCallerAssertionContextKey{}).(bool)
	return trusted && strings.EqualFold(header, ServiceCallerAssertionHeader)
}

// NodeClientLookup resolves a compute_node.id to a cached
// *grpc.ClientConn dialed to that node's vmmd gRPC server. Implementations
// must be safe for concurrent use. The gateway owns the cache
// (cmd/gatewayd-internal/nodecache.go); tests pass a fake.
type NodeClientLookup interface {
	// ClientFor returns a *grpc.ClientConn for the named compute node
	// and a close function the caller MUST call when done with it.
	// ok=false when the node is unknown to the cache (admin DELETE'd
	// it, never registered, or just deactivated). The handler surfaces
	// 503 in that case.
	ClientFor(ctx context.Context, nodeID string) (cli vmmdpb.VmmdClient, closer io.Closer, ok bool)
}

// hopByHopHeaders are stripped from the request before forwarding
// (RFC 7230 §6.1). They have meaning only on the inbound hop and
// re-injecting them inside the bridge confuses the guest (e.g.
// Connection: close would make the guest reply, then close, then the
// response would be truncated on the next request). Keep this list in
// one place — handler/forwardproxy/cert-manager all need the same set.
var hopByHopHeaders = []string{
	"Connection",
	"Keep-Alive",
	"Proxy-Authenticate",
	"Proxy-Authorization",
	"Te",
	"Trailer",
	"Trailers",
	"Transfer-Encoding",
	"Upgrade",
}

// stripHopByHop removes fixed hop-by-hop headers and Connection options
// from a clone, leaving the inbound request's headers intact.
func stripHopByHop(h http.Header) http.Header {
	out := h.Clone()
	stripHopByHopInPlace(out)
	return out
}

// ForwardingReverseProxy returns an http.Handler that forwards r to
// the vmmd that owns the instance the node id routes to. It is the
// post-#98 / ADR-028 replacement for defaultProxy: defaultProxy
// assumed `addr = host_ip:8080` and dialed the inner side directly;
// the inner side is reachable only from inside the vmmd host's netns
// (10.100.x.y/16 is bound on veth_peer per ADR-009) so gatewayd-internal can't
// reach it from a remote box. This handler instead asks vmmd to
// bridge the bytes via the bidi ForwardHTTPStream RPC.
//
// ctxHook (optional) lets the caller cancel the bridge mid-flight
// when the inbound request is cancelled (client disconnect). nil
// means "no special cancellation"; we still wire the inbound ctx to
// the bridge call so the standard http.Server cancellation works.
//
// PR-C (issue #460 / ADR-053): the returned closure receives the
// full Target so the per-deployment override port (Target.Port) can
// be stamped onto ForwardHTTPRequestInit.port. vmmd's bridge resolves
// port=0 to netns.AppPort (8080) so legacy cached targets keep
// working bit-for-bit.
//
// PR-D / ADR-047: the legacy unary ForwardHTTP RPC was removed. The
// streaming RPC is the only bridge today — see fwdStreamOnce below.
//
// Deprecated: PR-C (issue #517 / ADR-064) added the events-aware
// sibling; the legacy 3-arg signature exists only to keep the
// pre-PR-C caller surface compiling. Gateway production wiring
// has moved to ForwardingReverseProxyWithEvents. A future cleanup
// PR will drop this wrapper.
func ForwardingReverseProxy(nodes NodeClientLookup, log *slog.Logger) func(t Target) http.Handler {
	return ForwardingReverseProxyWithEvents(nodes, log, nil)
}

// ForwardingReverseProxyWithEvents (issue #517 / PR-C / ADR-064) is
// the events-aware variant of ForwardingReverseProxy. The Platform
// emits wake.proxy_first_byte on the first downstream byte (the
// Response Init frame's WriteHeader). nil events opts out (legacy
// callers and the test corpus).
func ForwardingReverseProxyWithEvents(nodes NodeClientLookup, log *slog.Logger, events *evts.Platform) func(t Target) http.Handler {
	if log == nil {
		log = slog.Default()
	}
	return func(t Target) http.Handler {
		return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			// Stamp the proxy start so the wake.proxy_first_byte
			// emit can compute latency_ms = first_byte - start.
			// The metric is the customer-facing "how long until
			// the upstream answered"; pre-PR-C the gateway had
			// no introspection here.
			ctx := contextWithProxyStart(r.Context(), time.Now())
			fwdOnceWithEvents(w, r.WithContext(ctx), nodes, log, t, events)
		})
	}
}

// proxyStartKey is the unexported context key for the proxy start
// timestamp. Used by wake.proxy_first_byte to compute latency_ms
// without re-deriving it from the Accept timestamp (PR-A).
type proxyStartKey struct{}

// contextWithProxyStart returns a copy of ctx with the proxy start
// timestamp stored under proxyStartKey.
func contextWithProxyStart(ctx context.Context, t time.Time) context.Context {
	return context.WithValue(ctx, proxyStartKey{}, t)
}

// proxyStartFromContext returns the proxy start timestamp stored
// on ctx, or a zero time if the stamp is missing (the legacy
// fwdOnce path, which doesn't thread the events seam).
func proxyStartFromContext(ctx context.Context) time.Time {
	if v, ok := ctx.Value(proxyStartKey{}).(time.Time); ok {
		return v
	}
	return time.Time{}
}

// fwdOnce runs a single forward. Extracted so the test harness can
// drive it without standing up an http.Server. The defer at the top
// is the only panic-safety net — if a future maintainer adds a step
// that panics on a malformed request, we still observe the request
// via slog instead of crashing the listener.
//
// Deprecated: PR-C (issue #517 / ADR-064) added the events-aware
// sibling; this 5-arg signature exists only to keep the pre-PR-C
// test corpus compiling. New code should call fwdOnceWithEvents
// directly. A future cleanup PR will drop this wrapper.
//
// PR-D / ADR-047: this is now a thin wrapper that delegates to
// fwdStreamOnce (the bidi ForwardHTTPStream RPC is the only bridge
// today). The buffered unary path was removed; the streaming path
// handles small/short responses correctly because the bridge pipes
// bytes through Go's bufio and never enforces a latency floor.
//
//nolint:unused // removed-from-API 5-arg wrapper; kept for the pre-PR-C test corpus. Future cleanup PR drops it.
func fwdOnce(w http.ResponseWriter, r *http.Request, nodes NodeClientLookup, log *slog.Logger, t Target) {
	fwdOnceWithEvents(w, r, nodes, log, t, nil)
}

// writeForwarderProblem keeps infrastructure vocabulary out of customer
// responses. The detailed node, stream and gRPC errors remain in logs; app
// visitors get a stable code, a safe explanation and one next action.
func writeForwarderProblem(w http.ResponseWriter, status int) {
	// The gateway, not the app, answers: its bytes are never the app's egress.
	markPlatformResponse(w)
	var problem *api.Problem
	switch status {
	case http.StatusServiceUnavailable:
		problem = api.NewProblem(status, api.CodeAppUnavailable,
			"App temporarily unavailable",
			"Gregale could not reach this app.").
			WithHeader("Retry-After", "5").
			WithHint("Retry the request in a few seconds.").
			WithDocs("https://gregale.dev/status")
	case http.StatusBadGateway:
		problem = api.NewProblem(status, api.CodeBadGateway,
			"App connection failed",
			"Gregale could not complete the connection to this app.").
			WithHint("Retry the request; if it still fails, check the app logs.").
			WithDocs("https://gregale.dev/docs")
	default:
		problem = api.ErrInternal("Gregale encountered an unexpected gateway error.").
			WithHint("Retry the request; if it still fails, contact support.")
	}
	api.WriteProblem(w, problem)
}

// fwdOnceWithEvents (issue #517 / PR-C / ADR-064) is the
// events-aware variant of fwdOnce. The events seam threads
// through to fwdStreamOnce so wake.proxy_first_byte can be
// emitted on the first downstream byte (the Response Init
// frame's WriteHeader). nil opts out (pre-PR-C fixtures + the
// legacy fwdOnce entry).
func fwdOnceWithEvents(w http.ResponseWriter, r *http.Request, nodes NodeClientLookup, log *slog.Logger, t Target, events *evts.Platform) {
	defer func() {
		if rec := recover(); rec != nil {
			if err, ok := rec.(error); ok && errors.Is(err, http.ErrAbortHandler) {
				// A deliberate abort of an already-committed response:
				// writing a problem document now would append it to the
				// customer's body. Let net/http tear the stream down.
				panic(rec)
			}
			log.Error("gateway: forwarder panic",
				"node", t.NodeID, "err", fmt.Sprintf("%v", rec))
			writeForwarderProblem(w, http.StatusInternalServerError)
		}
	}()

	if t.NodeID == "" {
		// Defensive: an empty node id would mean the routing cache
		// evicted between Target() and the proxy call. Surface 503 so
		// the client retries; this should not happen because the
		// Target-check and the proxy call run on the same goroutine
		// under the WakeGate, but the contract has to outlive the
		// goroutine.
		writeForwarderProblem(w, http.StatusServiceUnavailable)
		return
	}

	cli, closer, ok := nodes.ClientFor(r.Context(), t.NodeID)
	if !ok {
		markUndeliveredTarget(r.Context())
		// This gateway cannot reach the target's vmmd; another node's
		// gateway may (ADR-20261022184531 step 5).
		markNotDispatched(w, r, NotDispatchedProxyRefused)
		writeForwarderProblem(w, http.StatusServiceUnavailable)
		return
	}
	defer func() { _ = closer.Close() }()

	// PR-D / ADR-047: the streaming RPC is the only bridge today.
	// The Handler still stamps `x-faas-stream: true` on the inbound
	// request (handler.go:setupStreamingWriter) as the load-bearing
	// signal for the vmmd-side cap-lift; the gateway forwarder
	// strips it before bridging (see the x-faas-* skip below) so
	// the guest never observes the internal signal.
	fwdStreamOnceWithEvents(w, r, cli, log, t, events)
}

// fwdStreamOnce is the streaming counterpart of fwdOnce (issue
// #471 PR-B + PR-C / ADR-047). It opens a bidi
// ForwardHTTPStream, sends the request init frame, streams the
// request body in 8 KiB chunks, and reads response frames back
// into the statusRecorder (which fires the per-flush
// egressSink.RecordResponseBytes deltas via onFlush).
//
// Why this is a separate function and not a branch in fwdOnce:
// the request body is no longer buffered — it's pipelined into
// the bidi stream as it arrives. A streaming client that
// uploads 50 MB via chunked transfer no longer hits the 25 MiB
// cap (the cap-lift to 100 MB applies on the vmmd side). A
// client disconnect tears down the bridge cleanly via the
// inbound request context.
//
// Error mapping mirrors fwdOnce (Unavailable → 503, NotFound →
// 503, anything else → 502). The Handler's statusRecorder
// translates 4xx/5xx into "no body bytes to meter" so the
// e2e quota AC stays correct under error paths.
//
// Deprecated: PR-C (issue #517 / ADR-064) added the events-aware
// sibling; this 5-arg signature exists only to keep the pre-PR-C
// test corpus compiling. New code should call
// fwdStreamOnceWithEvents directly. A future cleanup PR will drop
// this wrapper.
//
//nolint:unused // deprecated 5-arg wrapper; kept for the pre-PR-C test corpus. Future cleanup PR drops it.
func fwdStreamOnce(w http.ResponseWriter, r *http.Request, cli vmmdpb.VmmdClient, log *slog.Logger, t Target) {
	fwdStreamOnceWithEvents(w, r, cli, log, t, nil)
}

// recordForwardResponseAbort carries a classified failure to the observer
// while net/http tears down the already-started wire response.
func recordForwardResponseAbort(w http.ResponseWriter, status int) {
	for w != nil {
		switch writer := w.(type) {
		case *serviceProxyResponseWriter:
			writer.abortStatus = status
			return
		case *serviceProxyUpgradeProbeWriter:
			writer.abortStatus = status
			return
		case *statusRecorder:
			writer.forwardAbortStatus = status
			return
		case interface{ Unwrap() http.ResponseWriter }:
			w = writer.Unwrap()
		default:
			return
		}
	}
}

// fwdStreamOnceWithEvents (issue #517 / PR-C / ADR-064) is the
// events-aware variant of fwdStreamOnce. wake.proxy_first_byte is
// emitted on the first downstream byte (the Response Init
// frame's WriteHeader). nil events opts out (pre-PR-C fixtures).
//
// ADR-570: ordinary responses retain their budget through the full body.
// Explicit streams and gRPC detach after successful headers, retaining the
// independent session ceiling, idle bound and client cancellation.
func fwdStreamOnceWithEvents(w http.ResponseWriter, r *http.Request, cli vmmdpb.VmmdClient, log *slog.Logger, t Target, events *evts.Platform) {
	ctx, detachBudget, touch, cancel := newHTTPForwardSession(r.Context(), isLongLivedForward(r))
	defer cancel()

	// ADR-126: Handler.ServeHTTP stamps the app's wire-protocol choice
	// on the request. ForwardHTTPRequestInit carries it to vmmd, which
	// maps http1 to the H1 bridge and http2/grpc to the H2C bridge.
	protocol := r.Header.Get("X-Faas-Protocol")
	if protocol == "" {
		protocol = "http1"
	}
	grpcDuplex := protocol == "grpc"
	if grpcDuplex {
		_ = http.NewResponseController(w).EnableFullDuplex()
	}
	if log.Enabled(r.Context(), slog.LevelDebug) {
		log.Debug("gateway: framing selection",
			"node", t.NodeID,
			"app", logsanitize.Field(r.Header.Get("X-Faas-App")),
			"app_protocol", logsanitize.Field(protocol))
	}

	stream, err := cli.ForwardHTTPStream(grpcStreamContext{wire.ForwardContext(wire.WithRequestCorrelationOutgoing(withForwarddRoute(ctx, routingWake(t), len(edgeSecretHeadersFrom(r.Context())) > 0)))}) //nolint:contextcheck // authenticated private-hop and correlation metadata; preserve cancellation and hide only grpc-timeout.
	if err != nil {
		if handleForwardRequestCancellation(w, r, true) {
			return
		}
		responseStatus := http.StatusBadGateway
		if st, ok := status.FromError(err); ok && st.Code() == codes.Unavailable {
			markUndeliveredTargetErr(r.Context(), err)
			responseStatus = http.StatusServiceUnavailable
		}
		log.Error("gateway: forwarder stream open failed",
			"node", t.NodeID, "err", err.Error())
		// No stream, so no request byte left this gateway
		// (ADR-20261022184531 step 5).
		markNotDispatched(w, r, NotDispatchedProxyRefused)
		writeForwarderProblem(w, responseStatus)
		return
	}

	// Build the init frame from the inbound request headers.
	// Hop-by-hop and x-faas-* headers are stripped (mirrors
	// fwdOnce); everything else is forwarded as-is. The body
	// is NOT included — it streams in via the body-copy
	// goroutine below.
	//
	// PR-C (issue #463 / ADR-069 / ADR-071 / PR-C §5): the
	// per-request sidecar-port override (stamped by the
	// handler when the routing-key resolver picks a sidecar)
	// takes precedence over Target.Port. The handler can't
	// mutate Target.Port on the per-target cursor (the
	// target set is shared across all instances of a
	// deployment), so the override rides the request context
	// and the forwarder reads it here. Port=0 means "no
	// override" — the forwarder falls back to Target.Port
	// (the main workload's port).
	port := uint32(t.Port)
	if sidecarPort := SidecarPortFrom(r); sidecarPort != 0 {
		port = uint32(sidecarPort)
	}
	init := &vmmdpb.ForwardHTTPRequestInit{
		Instance:           r.Header.Get("X-Faas-Instance"),
		Method:             r.Method,
		RequestUri:         r.URL.RequestURI(),
		Port:               port,
		Stream:             true,
		AppProtocol:        protocol,
		ContentLength:      max(r.ContentLength, 0),
		ContentLengthKnown: r.ContentLength >= 0 && len(r.TransferEncoding) == 0,
		// ADR-20261110210000 slice 3i: sealed rule headers vmmd adds.
		EdgeSecretHeaders: edgeSecretHeadersFrom(r.Context()),
		// forwardd resolves the instance's bridge by wake; vmmd ignores it.
		WakeId: routingWake(t),
	}
	// The gRPC client handler propagates the current span to vmmd, but
	// the guest request is a new HTTP carrier assembled from this init
	// frame. Inject the request-scoped W3C context here so customer OTel
	// SDKs can join the platform trace, including on warm instances.
	guestHeaders := stripHopByHop(r.Header)
	injectGuestTraceContext(r.Context(), guestHeaders)
	faasPolicy := guestFaasHeaderPolicyFrom(r.Context())
	// One backing array holds every header frame of the init (each was its
	// own allocation, ~25 per request), filled in place and addressed, never
	// copied. Sized for every value plus Host; the deadline header is its
	// own message.
	values := 0
	for _, vals := range guestHeaders {
		values += len(vals)
	}
	frames := make([]vmmdpb.Header, values+1)
	used := 0
	frame := func(name, value string) *vmmdpb.Header {
		h := &frames[used]
		used++
		h.Name, h.Value = name, value
		return h
	}
	init.Headers = make([]*vmmdpb.Header, 0, values+2)
	for name, vals := range guestHeaders {
		if api.HasLowerPrefix(name, "x-faas-") && !faasPolicy.receives(name) {
			continue
		}
		for _, v := range vals {
			init.Headers = append(init.Headers, frame(name, v))
		}
	}
	// net/http moves Host out of r.Header into r.Host, so the loop above
	// never carries it and the stream bridge fell back to the guest's own
	// address: apps saw "Host: 10.0.0.2:<port>", which breaks Django's
	// ALLOWED_HOSTS, absolute URL and OAuth redirect generation, and apps
	// served on several hostnames (production-us hunt #9, H9-98). ADR-028:
	// the guest sees the request's Host.
	if r.Host != "" {
		init.Headers = append(init.Headers, frame("Host", r.Host))
	}
	if deadline, ok := guestDeadlineHeader(r.Context()); ok {
		init.Headers = append(init.Headers, deadline)
	}
	for _, kv := range guestEdgeJWTHeaders(r.Context()) {
		init.Headers = append(init.Headers, &vmmdpb.Header{Name: kv[0], Value: kv[1]})
	}
	if err := stream.Send(&vmmdpb.ForwardHTTPStreamRequest{
		Frame: &vmmdpb.ForwardHTTPStreamRequest_Init{Init: init},
	}); err != nil {
		err = forwardingSendStatus(err, stream)
		if handleForwardRequestCancellation(w, r, true) {
			return
		}
		if writeNodeAdmissionRefusal(w, r, err) {
			return
		}
		if st, ok := status.FromError(err); ok && st.Code() == codes.Unavailable {
			markStaleTargetErr(r.Context(), err)
		}
		log.Error("gateway: forwarder stream init send failed",
			"node", t.NodeID, "err", err.Error())
		writeForwarderProblem(w, http.StatusBadGateway)
		return
	}

	// Body-copy goroutine: stream r.Body → stream in 8 KiB
	// chunks. The first error (client disconnect, send
	// failure) wins; the receiver goroutine below surfaces
	// it via sendErr so the bidi close is clean.
	//
	// Cancellation: when the derived stream context is cancelled
	// (client disconnect, gateway-side deadline, or upstream
	// receiver failure), the goroutine exits promptly via the
	// ctxReader closing r.Body. Without this, a client that uploads 1 byte
	// per second and then disconnects would leave the
	// goroutine blocked on r.Body.Read until the gateway's
	// http.Server.ReadTimeout fires — that's a goroutine
	// leak visible in production dashboards. (Issue #471
	// review F3 fix.)
	bodyErrCh := make(chan error, 1)
	if r.Body == nil || r.Body == http.NoBody {
		// No body: end the request half now, with the outcome the pump
		// reports for an empty body, instead of a goroutine, a ctxReader
		// and an 8 KiB buffer per request.
		_ = stream.CloseSend()
		bodyErrCh <- nil
		close(bodyErrCh)
	} else {
		body := r.Body
		if isGRPCRequest(r) {
			body = &grpcSessionBody{ReadCloser: body, ctx: r.Context()}
		}
		go pumpForwardRequestBody(ctx, body, stream, touch, bodyErrCh)
	}

	// ADR-696: join the body pump even if the response writer or receiver
	// panics. Explicit error reads below preserve outcome classification;
	// closing the channel also lets this defer wait after those reads.
	defer finishForwardRequestBody(cancel, bodyErrCh)

	// Receiver loop: read frames and pipe into w. The first
	// frame is ForwardHTTPResponseInit (status + headers);
	// subsequent frames are body_chunk bytes that go
	// straight to w.Write (which the statusRecorder
	// intercepts to fire maybeFlush → onFlush).
	wroteHeader := false
	budgetDetached := false
	var grpcResponse bool
	var responseMessages grpcSessionMessages
	for {
		frame, err := stream.Recv()
		touch()
		if errors.Is(err, io.EOF) {
			if wroteHeader && trafficRevocationCause(r.Context()) != nil {
				panic(http.ErrAbortHandler)
			}
			break
		}
		if err != nil {
			streamErr := ctx.Err()
			// Cancel the derived stream context so the request body is
			// closed and the body goroutine can finish before return.
			cancel()
			<-bodyErrCh
			if wroteHeader && trafficRevocationCause(r.Context()) != nil {
				panic(http.ErrAbortHandler)
			}
			budgetExpired := requestBudgetExpired(r.Context())
			if wroteHeader && !budgetDetached && (streamErr != nil || budgetExpired) {
				// A partial ordinary response must be visibly truncated,
				// never terminated as a complete short body.
				if budgetExpired && !errors.Is(r.Context().Err(), context.Canceled) {
					recordForwardResponseAbort(w, http.StatusGatewayTimeout)
				}
				panic(http.ErrAbortHandler)
			}
			if streamErr != nil && wroteHeader {
				return
			}
			if handleForwardRequestCancellation(w, r, !wroteHeader) {
				return
			}
			if wroteHeader {
				// The status line, headers and part of the body are
				// already on the wire. A problem document written now
				// would be appended to the customer's body under the
				// committed status — a corrupt payload that ends cleanly
				// and looks complete. Abort instead so the client sees a
				// transport error, matching the public edge's
				// mid-body failure handling (internal_proxy.go).
				if st, ok := status.FromError(err); ok && (st.Code() == codes.Unavailable || st.Code() == codes.NotFound) {
					markStaleTargetErr(r.Context(), err)
				}
				log.Warn("gateway: forwarder stream failed after response commit; aborting",
					"node", t.NodeID, "err", err.Error())
				recordForwardResponseAbort(w, http.StatusBadGateway)
				panic(http.ErrAbortHandler)
			}
			if writeNodeAdmissionRefusal(w, r, err) {
				return
			}
			if st, ok := status.FromError(err); ok && st.Code() == codes.Unavailable {
				markStaleTargetErr(r.Context(), err)
				log.Warn("gateway: forwarder stream Unavailable; surfacing 503",
					"node", t.NodeID)
				writeForwarderProblem(w, http.StatusServiceUnavailable)
				return
			}
			if st, ok := status.FromError(err); ok && st.Code() == codes.NotFound {
				// The routed instance has no VM on its node. Say so: a row the
				// scheduler still calls RUNNING otherwise answers 503 silently.
				// vmmd answers NotFound before dialing the guest bridge, so no
				// guest saw this request (ADR-1133).
				markUndeliveredTarget(r.Context())
				log.Warn("gateway: forwarder target not found on node; surfacing 503",
					"node", t.NodeID, "instance", t.InstanceID)
				markNotDispatched(w, r, NotDispatchedProxyRefused)
				writeForwarderProblem(w, http.StatusServiceUnavailable)
				return
			}
			log.Error("gateway: forwarder stream Recv failed",
				"node", t.NodeID, "err", err.Error())
			writeForwarderProblem(w, http.StatusBadGateway)
			return
		}
		if init := frame.GetInit(); init != nil && !wroteHeader {
			// Recv can deliver a queued init after the wall-clock budget
			// expires, before cancellation reaches the transport. Keep the
			// uncommitted response available for the canonical timeout.
			if handleForwardRequestCancellation(w, r, true) {
				cancel()
				<-bodyErrCh
				return
			}
			recordGuestResponse(r.Context(), t.DeploymentID)
			recordForwardedFirstByte(r.Context())
			// The session context drops only the handshake budget after a
			// successful long response. Its lifetime fence still interrupts writes.
			stopWriteGuard := sync.OnceFunc(guardResponseWrites(ctx, w))
			defer stopWriteGuard()
			stampDeploymentSmokeResponse(r.Context(), w.Header())
			stampPreviewBrowserResponse(r.Context(), w.Header())
			// Connection can nominate headers appearing anywhere in the
			// frame, so filter the complete block before forwarding fields.
			responseHeaders := make(http.Header, len(init.GetHeaders()))
			for _, h := range init.GetHeaders() {
				responseHeaders.Add(h.GetName(), h.GetValue())
			}
			stripHopByHopInPlace(responseHeaders)
			trailersOnly := takeGRPCTrailersOnlyStatus(responseHeaders)
			for name, values := range responseHeaders {
				for _, value := range values {
					forwardedResponseHeader(r.Context(), w.Header(), name, value)
				}
			}
			stampInstanceNode(r.Context(), w.Header(), t.NodeID)
			for _, trailer := range init.GetTrailers() {
				if name := strings.TrimSpace(trailer.GetName()); name != "" && !isTrafficResponseControlHeader(name) {
					w.Header().Add("Trailer", name)
				}
			}
			// H2 gRPC can carry trailers that are unknown at header time.
			// Its HTTP/1 translation must remain eligible for chunked framing.
			contentType := w.Header().Get("Content-Type")
			grpcResponse = isGRPCContentType(contentType)
			if strings.HasPrefix(strings.ToLower(contentType), "application/grpc") {
				w.Header().Del("Content-Length")
			}
			success := init.GetStatus() >= http.StatusOK && init.GetStatus() < http.StatusBadRequest
			budgetDetached = success && isLongLivedForward(r)
			eventStream := budgetDetached && isEventStream(w.Header())
			if eventStream {
				recordTrafficLongLivedSession(r.Context())
			}
			w.WriteHeader(int(init.GetStatus()))
			wroteHeader = true
			for name, values := range trailersOnly {
				for _, value := range values {
					forwardedResponseTrailer(r.Context(), w.Header(), name, value)
				}
			}
			// Only an explicit long-lived response may detach its handshake
			// budget. Ordinary HTTP uses the same RPC framing but stays bounded.
			if success {
				detachBudget()
				if budgetDetached {
					recordTrafficStreamDetached(r.Context())
					if eventStream {
						// An EventSource reconnects with Last-Event-ID, so a
						// gateway restart ends it cleanly below rather than
						// holding the drain open. Ordinary responses keep
						// the drain grace and finish within their budget.
						// Lift the write fence first so the stream's end
						// reaches the client instead of an abort.
						drain.EndOnShutdown(ctx, func() { stopWriteGuard(); cancel() })
					}
				}
			}
			if grpcDuplex {
				flushSafe(w)
			}
			touch()
			// issue #517 / PR-C / ADR-064 — emit
			// wake.proxy_first_byte on the first downstream
			// byte. The wake_id is the per-wake correlation
			// handle minted by the engine (Target.WakeID — the
			// gateway-fanout cache sets it from the
			// AdmitInstanceResponse on the wake). requestID
			// is the inbound x-faas-request-id minted by the
			// gateway edge. latency_ms starts at request/wake
			// acceptance; proxy_latency_ms keeps the final bridge
			// hop separately. nil opts out (pre-PR-C fixtures).
			//
			// `evs` aliases the parameter so the package
			// name `evts.ProxyFirstByte` is still reachable
			// inside the if-block (the local parameter
			// otherwise shadows the package).
			if evs := events; evs != nil && t.WakeID != "" {
				started := proxyStartFromContext(r.Context())
				emitAt := time.Now().UTC()
				var gatewayPhasesMS map[string]int64
				if trace := wakePhaseTraceFrom(r.Context()); trace != nil {
					gatewayPhasesMS = trace.gatewayPhasesMS(emitAt)
				}
				evs.EmitAsyncOnceCovering(r.Context(), firstByteOnceKey(r, t.WakeID), t.WakeID, evts.ProxyFirstByte{
					EmitAt:          emitAt,
					WakeID:          t.WakeID,
					AppID:           t.AppID,
					RequestID:       requestIDFrom(r),
					InstanceID:      t.InstanceID,
					NodeID:          t.NodeID,
					LatencyMs:       time.Since(wakeTimelineStart(r)).Milliseconds(),
					ProxyLatencyMs:  time.Since(started).Milliseconds(),
					GatewayPhasesMs: gatewayPhasesMS,
				})
			}
			continue
		}
		if init := frame.GetInit(); init != nil && wroteHeader {
			if len(init.GetTrailers()) > 0 {
				// Commit a chunked response before handler completion can select
				// Content-Length for a small body and discard late trailers.
				flushSafe(w)
			}
			for _, trailer := range init.GetTrailers() {
				if name := strings.TrimSpace(trailer.GetName()); name != "" {
					forwardedResponseTrailer(r.Context(), w.Header(), name, trailer.GetValue())
				}
			}
			continue
		}
		if chunk := frame.GetBodyChunk(); len(chunk) > 0 {
			if grpcResponse && responseMessages.observe(chunk) {
				recordTrafficLongLivedSession(r.Context())
			}
			if _, werr := w.Write(chunk); werr != nil {
				if wroteHeader && errors.Is(werr, errResponseCapExceeded) {
					// The body passed the plan's response cap after the
					// status went out. Returning would end the chunked body
					// cleanly and the client would take the truncated
					// payload for the whole one (Hunt 11 H11-36); abort so
					// it sees a transport error instead.
					cancel()
					<-bodyErrCh
					log.Warn("gateway: streamed response exceeded its body cap after commit; aborting",
						"node", t.NodeID, "instance", t.InstanceID)
					recordForwardResponseAbort(w, http.StatusBadGateway)
					panic(http.ErrAbortHandler)
				}
				// Client disconnect mid-stream. The
				// receiver stops reading frames. The
				// body-copy goroutine is cancelled via
				// the ctxReader (F3 fix) so it exits
				// within the stream-teardown window;
				// drain bodyErrCh so the handler
				// doesn't return while the goroutine
				// is still unwinding.
				log.Debug("gateway: forwarder stream client write failed",
					"node", t.NodeID, "err", werr.Error())
				cancel()
				<-bodyErrCh
				if trafficRevocationCause(r.Context()) != nil {
					panic(http.ErrAbortHandler)
				}
				if !budgetDetached && requestBudgetExpired(r.Context()) {
					if !errors.Is(r.Context().Err(), context.Canceled) {
						recordForwardResponseAbort(w, http.StatusGatewayTimeout)
					}
					panic(http.ErrAbortHandler)
				}
				return
			}
			if grpcDuplex {
				// Small messages must arrive before the client closes its send side.
				flushSafe(w)
			}
		}
	}

	// Wait for the body goroutine to drain so we can
	// distinguish a clean bidi close from a client-disconnect
	// (which surfaces as a Send error).
	<-bodyErrCh
	// The response is complete. A guest that answered before reading the
	// whole body left the rest of the upload unread; on HTTP/1 net/http
	// would then close the connection with unread data, resetting it, and
	// the hop in front (Caddy, Cloudflare) dropped the response: clients saw
	// an empty reply for bodies above about 1 MB. Drain it, bounded in bytes
	// and by a read deadline. HTTP/2 resets only the stream, after END_STREAM,
	// and gRPC trailers must not wait, so neither drains.
	if wroteHeader && r.ProtoMajor == 1 && !grpcDuplex {
		flushSafe(w)
		if http.NewResponseController(w).SetReadDeadline(time.Now().Add(api.ForwardRequestBodyDiscardTimeout)) == nil {
			discardForwardRequestBody(r.Body, make([]byte, 8*1024), forwardRequestBodyDiscardMaxBytes)
		}
	}
}

// grpcTrailersOnlyFields are the status fields a gRPC server sends in a
// Trailers-Only response (one HEADERS frame with END_STREAM).
var grpcTrailersOnlyFields = []string{"Grpc-Status", "Grpc-Message", "Grpc-Status-Details-Bin"}

// takeGRPCTrailersOnlyStatus removes and returns the status fields of a gRPC
// Trailers-Only answer. The guest's H2 frame carries them with the headers,
// so the bridge reports them as headers; sent on as a header block followed
// by a bare end of stream, a gRPC client reports "server closed the stream
// without sending trailers" instead of the status. Moving them to trailers
// keeps the status where every gRPC client reads it.
func takeGRPCTrailersOnlyStatus(header http.Header) http.Header {
	if !strings.HasPrefix(strings.ToLower(header.Get("Content-Type")), "application/grpc") || header.Get("Grpc-Status") == "" {
		return nil
	}
	moved := make(http.Header, len(grpcTrailersOnlyFields))
	for _, name := range grpcTrailersOnlyFields {
		if values := header.Values(name); len(values) > 0 {
			moved[name] = append([]string(nil), values...)
			header.Del(name)
		}
	}
	return moved
}

// H2 can reveal trailer names only after body EOF. Apply the normal guest
// header policy before using Go's late-trailer convention on the HTTP hop.
func forwardedResponseTrailer(ctx context.Context, dst http.Header, name, value string) {
	filtered := make(http.Header)
	forwardedResponseHeader(ctx, filtered, name, value)
	for key, values := range filtered {
		for _, item := range values {
			dst.Add(http.TrailerPrefix+key, item)
		}
	}
}

// rawStreamSessionDeadline is the wall-clock ceiling for a single
// raw-bytes Upgrade session (issue #676 / ADR-080). WebSocket
// sessions and long-poll clients are long-lived by design — a
// chat-completion agent WS can hold a connection for hours. The
// deadline is intentionally generous (24h) so customers don't see
// forced reconnects during a normal session; the per-connection
// inbound body cap (api.RawStreamMaxRequestBytes, 100 MiB) is the
// load-bearing memory bound on the gateway side. The bridge
// (cmd/vmmd-raw-bridge) is unbounded on the session body because
// the inbound cap is enforced at the init frame.
const rawStreamSessionDeadline = 24 * time.Hour

// rawStreamOnceWithEvents (issue #676 / ADR-080) is the events-aware
// raw-bytes forwarder for WebSocket / h2c / MQTT-over-WS / long-poll
// Upgrade traffic. Where fwdStreamOnceWithEvents parses the inbound
// request into Method/URL/Headers and reconstructs the response
// from a parsed init + chunked body, rawStreamOnceWithEvents carries
// bytes verbatim — gatewayd-internal → vmmd ForwardRawStream →
// vmmd-raw-bridge → guest netns TCP socket — and back. This
// preserves the Connection: Upgrade + Upgrade: <token> handshake
// that the plain-HTTP forwarder's hop-by-hop strip would destroy.
//
// The shape mirrors fwdStreamOnceWithEvents: NodeClientLookup
// resolution (handled by the caller, ForwardingRawReverseProxy),
// a ctxReader-based body-copy goroutine, a receiver loop that
// writes the init frame's status + headers then streams body
// chunks via Write+Flush, and the same bodyErrCh drain on exit.
//
// Why a Flush per Write:
//
//   - The inbound transport is H2C (gRPC-gatewayd-internal); H2 has
//     no "raw mode" but DATA frames are just bytes. Every Flush
//     emits a DATA frame to the customer so a WS server's slow
//     trickle (1 byte per 100 ms) reaches the customer within the
//     flush interval rather than the 32 KiB io.Copy buffer.
//
// Why a 24h session deadline:
//
//   - WS sessions are long-lived by design. The deadline is the
//     memory bound on the gateway-side goroutine pair, not a
//     customer-visible timeout. A customer who exceeds 24h simply
//     reconnects; the metrics layer (gateway_ws_session_duration_seconds)
//     records the disconnect.
//
// nil events opts out (legacy callers and the test corpus).
//
// ADR-093 follow-up: when the inbound request carries an end-to-end
// budget, it governs admission and the upgrade response headers. Once
// a successful upgrade starts, newStreamSession detaches that budget;
// the raw session remains bounded by activity, the 24 h ceiling, and
// the independent idle timer.
func rawStreamOnceWithEvents(w http.ResponseWriter, r *http.Request, cli vmmdpb.VmmdClient, log *slog.Logger, t Target, events *evts.Platform, sink *egresssink.EgressSink) {
	if len(r.TransferEncoding) > 0 {
		// net/http has removed the chunk framing the request head would
		// still announce. The guest would then parse the body itself as
		// framing, so it would read other bytes, or another request, than
		// the edge rules checked (ADR-831 amendment 28).
		api.WriteProblem(w, api.NewProblem(http.StatusLengthRequired, api.CodeRequestBodyReadFailed, "Length required",
			"an upgrade request with a body must send Content-Length, not a chunked body"))
		return
	}
	ctx, detachBudget, touch, cancel := newStreamSession(r.Context(), rawStreamSessionDeadline, streamIdleTimeout)
	defer cancel()

	// Issue #676 / ADR-080 follow-up, PR-B: instrument the WS
	// observability surface (gateway_ws_* Prometheus series).
	// The (plan, metrics) pair is stamped onto the request
	// context at the cmd/gatewayd-internal three-input gate
	// (pkg/gateway/handler.go:2899) via withWSContext so the
	// forwarder doesn't need a wider public signature. The
	// outcome variable is captured by reference in the four
	// `return` branches below — each sets it before returning,
	// and the deferred ObserveWSSessionDuration fires on the
	// way out with the resolved label.
	plan, metrics := wsContextFrom(r.Context())
	sessionStart := time.Now()
	if metrics != nil {
		metrics.IncWSSessionStart(string(plan))
	}
	var wsOutcome WSOutcome
	defer func() {
		if metrics == nil {
			return
		}
		// Default to client_disconnect if no branch set the
		// outcome — covers the common case where the function
		// exits via the normal bidi close (no explicit
		// `return` path sets wsOutcome). The receiver loop's
		// EOF branch is the only path that relies on this
		// default; everything else sets wsOutcome before
		// returning.
		if wsOutcome == "" {
			wsOutcome = WSOutcomeClientDisconnect
		}
		metrics.DecWSSessionEnd(string(plan))
		metrics.ObserveWSSessionDuration(string(plan), wsOutcome, time.Since(sessionStart))
	}()

	stream, err := cli.ForwardRawStream(grpcStreamContext{wire.ForwardContext(wire.WithRequestCorrelationOutgoing(withForwarddRoute(ctx, routingWake(t), len(edgeSecretHeadersFrom(r.Context())) > 0)))}) //nolint:contextcheck // authenticated private-hop and correlation metadata; preserve cancellation and hide only grpc-timeout.
	if err != nil {
		if handleForwardRequestCancellation(w, r, true) {
			return
		}
		wsOutcome = WSOutcomeInitFailed
		log.Error("gateway: raw forwarder stream open failed",
			"node", t.NodeID, "err", err.Error())
		writeForwarderProblem(w, http.StatusBadGateway)
		return
	}

	// Init frame: instance + port + per-request body cap. The
	// bridge (pkg/vmmdgrpc/forward.go) clamps MaxRequestBytes
	// DOWN to api.RawStreamMaxRequestBytes (PR-1 review-fix #2)
	// so a misconfigured caller cannot grow the cap past the
	// limit. The gateway-side forwarder just stamps the constant
	// unchanged — the clamp is at the trust boundary.
	//
	// Headers are NOT included in the init frame; the raw bridge
	// expects the inbound HTTP request to arrive as a body_chunk
	// stream (the very first chunk is the request line + headers,
	// the rest is the request body). This is the load-bearing
	// difference from fwdStreamOnceWithEvents: the wire carries
	// the bytes the client wrote, including the Connection +
	// Upgrade headers the hop-by-hop strip would otherwise drop.
	port := uint32(t.Port)
	if sidecarPort := SidecarPortFrom(r); sidecarPort != 0 {
		port = uint32(sidecarPort)
	}
	init := &vmmdpb.ForwardRawRequestInit{
		Instance:        r.Header.Get("X-Faas-Instance"),
		Port:            port,
		MaxRequestBytes: api.RawStreamMaxRequestBytes,
		// ADR-20261110210000 slice 3i: sealed rule headers vmmd adds to
		// the request head below.
		EdgeSecretHeaders: edgeSecretHeadersFrom(r.Context()),
		// forwardd resolves the instance's bridge by wake; vmmd ignores it.
		WakeId: routingWake(t),
	}
	if err := stream.Send(&vmmdpb.ForwardRawRequest{
		Frame: &vmmdpb.ForwardRawRequest_Init{Init: init},
	}); err != nil {
		err = forwardingSendStatus(err, stream)
		if handleForwardRequestCancellation(w, r, true) {
			return
		}
		if writeNodeAdmissionRefusal(w, r, err) {
			wsOutcome = WSOutcomeUpstreamUnavailable
			return
		}
		wsOutcome = WSOutcomeInitFailed
		log.Error("gateway: raw forwarder stream init send failed",
			"node", t.NodeID, "err", err.Error())
		writeForwarderProblem(w, http.StatusBadGateway)
		return
	}

	// The raw RPC init carries routing metadata only. Send the HTTP request
	// line and headers as the first byte frame before streaming r.Body.
	// Without this frame a normal WebSocket GET (empty body) leaves the
	// guest waiting for a handshake while vmmd waits for its response.
	requestHead, err := rawRequestHead(r)
	if err != nil {
		wsOutcome = WSOutcomeInitFailed
		log.Error("gateway: raw forwarder request head build failed",
			"node", t.NodeID, "err", err.Error())
		writeForwarderProblem(w, http.StatusBadGateway)
		return
	}
	if err := stream.Send(&vmmdpb.ForwardRawRequest{
		Frame: &vmmdpb.ForwardRawRequest_BodyChunk{BodyChunk: requestHead},
	}); err != nil {
		err = forwardingSendStatus(err, stream)
		if handleForwardRequestCancellation(w, r, true) {
			return
		}
		if writeNodeAdmissionRefusal(w, r, err) {
			wsOutcome = WSOutcomeUpstreamUnavailable
			return
		}
		wsOutcome = WSOutcomeInitFailed
		log.Error("gateway: raw forwarder request head send failed",
			"node", t.NodeID, "err", err.Error())
		writeForwarderProblem(w, http.StatusBadGateway)
		return
	}
	if metrics != nil {
		metrics.AddWSSessionBytes(string(plan), WSDirectionTx, int64(len(requestHead)))
	}

	// Body-copy goroutine: stream r.Body → stream in 8 KiB
	// chunks. The first error wins; the receiver loop below
	// surfaces it via bodyErrCh so the bidi close is clean.
	//
	// Cancellation: when the derived stream context is cancelled
	// (client disconnect, gateway-side deadline, or upstream
	// receiver failure), the goroutine exits promptly via the
	// ctxReader closing r.Body. Same F3 fix as fwdStreamOnceWithEvents.
	//
	// Issue #676 / ADR-080 follow-up, PR-B: the tx byte counter
	// increments per `stream.Send` (the bytes flowing
	// customer→guest). The counter is increment-after-send so a
	// half-send that the receiver catches surfaces as the
	// upstream_unavailable outcome rather than a missing-byte
	// observation. Prometheus counters are atomic, so the
	// concurrent tx/rx increment from the body goroutine +
	// receiver loop is race-free without a mutex.
	upgradeReader := make(chan io.ReadCloser, 1)
	bodyErrCh := rawRequestBodyLoop(ctx, r.Body, stream, upgradeReader, touch, cancel, metrics, plan)
	defer finishForwardRequestBody(cancel, bodyErrCh)
	var rawOutput io.Writer = w
	upgraded := false

	// Receiver loop: read frames and pipe into w. The first
	// frame is ForwardRawResponseInit (status + headers + error);
	// subsequent frames are body_chunk bytes that go straight
	// to w.Write + Flush (the statusRecorder intercepts Write
	// to fire maybeFlush → onFlush; the explicit Flush on the
	// raw path guarantees the H2C DATA frame emits even when
	// the chunk is below the 32 KiB maybeFlush threshold).
	wroteHeader := false
	upgradeEstablished := false
	// refusalRemaining counts the body bytes still owed by a guest that
	// refused an upgrade with a Content-Length response; -1 otherwise. A
	// keep-alive guest does not close its socket after the refusal, so the
	// stream ends here once the declared body is relayed, not when the request
	// budget expires (issue #2681).
	refusalRemaining := int64(-1)
	// refusalChunked decodes a chunked refusal the same way: the payload is
	// relayed and the stream ends at the terminating chunk.
	var refusalChunked *chunkedRefusal
	var stopResponseWrites func()
	defer func() {
		if stopResponseWrites != nil {
			stopResponseWrites()
		}
	}()
	for {
		frame, err := stream.Recv()
		touch()
		if errors.Is(err, io.EOF) {
			if refusalRemaining <= 0 && (refusalChunked == nil || refusalChunked.done) {
				break
			}
			// The raw RPC can finish cleanly when the guest closes its socket
			// before sending the complete HTTP response body.
			err = io.ErrUnexpectedEOF
		}
		if err != nil {
			streamErr := ctx.Err()
			// Cancel the derived stream context so the request body is
			// closed and the body goroutine can finish before return.
			cancel()
			bodyErr := <-bodyErrCh
			var sendErr *rawRequestSendError
			if errors.As(bodyErr, &sendErr) {
				wsOutcome = WSOutcomeUpstreamUnavailable
			}
			if wroteHeader {
				budgetExpired := requestBudgetExpired(r.Context())
				upstreamFailed := streamErr == nil && !budgetExpired
				if upstreamFailed {
					wsOutcome = WSOutcomeUpstreamUnavailable
					if st, ok := status.FromError(err); ok && (st.Code() == codes.Unavailable || st.Code() == codes.NotFound) {
						markStaleTargetErr(r.Context(), err)
					}
				}
				if !upgradeEstablished {
					if trafficRevocationCause(r.Context()) == nil {
						switch {
						case budgetExpired && !errors.Is(r.Context().Err(), context.Canceled):
							recordForwardResponseAbort(w, http.StatusGatewayTimeout)
						case upstreamFailed:
							log.Warn("gateway: raw forwarder failed after response commit; aborting", "node", t.NodeID, "err", err.Error())
							recordForwardResponseAbort(w, http.StatusBadGateway)
						}
					}
					panic(http.ErrAbortHandler)
				}
				// Once a session starts, its transport closes without
				// writing a new HTTP response.
				return
			}
			if handleForwardRequestCancellation(w, r, true) {
				return
			}
			if writeNodeAdmissionRefusal(w, r, err) {
				wsOutcome = WSOutcomeUpstreamUnavailable
				return
			}
			if st, ok := status.FromError(err); ok && st.Code() == codes.Unavailable {
				wsOutcome = WSOutcomeUpstreamUnavailable
				markStaleTargetErr(r.Context(), err)
				log.Warn("gateway: raw forwarder stream Unavailable; surfacing 503",
					"node", t.NodeID)
				writeForwarderProblem(w, http.StatusServiceUnavailable)
				return
			}
			if st, ok := status.FromError(err); ok && st.Code() == codes.NotFound {
				wsOutcome = WSOutcomeUpstreamUnavailable
				markStaleTarget(r.Context())
				log.Warn("gateway: raw forwarder target not found on node; surfacing 503",
					"node", t.NodeID, "instance", t.InstanceID)
				writeForwarderProblem(w, http.StatusServiceUnavailable)
				return
			}
			wsOutcome = WSOutcomeUpstreamUnavailable
			log.Error("gateway: raw forwarder stream Recv failed",
				"node", t.NodeID, "err", err.Error())
			writeForwarderProblem(w, http.StatusBadGateway)
			return
		}
		if init := frame.GetInit(); init != nil && !wroteHeader {
			// A buffered response init does not outrank an expired handshake.
			if handleForwardRequestCancellation(w, r, true) {
				cancel()
				<-bodyErrCh
				return
			}
			if init.GetStatus() != http.StatusSwitchingProtocols {
				recordForwardedFirstByte(r.Context())
				stopResponseWrites = guardResponseWrites(ctx, w)
			}
			for _, h := range init.GetHeaders() {
				forwardedResponseHeaderWithUpgrade(r.Context(), w.Header(), h.GetName(), h.GetValue(), init.GetStatus() == http.StatusSwitchingProtocols)
			}
			stampInstanceNode(r.Context(), w.Header(), t.NodeID)
			if init.GetStatus() == http.StatusSwitchingProtocols {
				conn, reader, responseStarted, err := beginRawUpgrade(w)
				if err != nil {
					cancel()
					<-bodyErrCh
					wsOutcome = WSOutcomeInitFailed
					if errors.Is(err, errUsageNotDurable) {
						recordTrafficRefusal(r.Context(), "usage_unavailable")
						return
					}
					log.Error("gateway: raw upgrade failed", "err", err)
					recordTrafficRefusal(r.Context(), "upgrade_handoff_failed")
					if responseStarted {
						recordForwardResponseAbort(w, http.StatusBadGateway)
						panic(http.ErrAbortHandler)
					}
					for _, name := range []string{"Connection", "Upgrade", "Sec-WebSocket-Accept", "Sec-WebSocket-Protocol", "Sec-WebSocket-Extensions"} {
						w.Header().Del(name)
					}
					writeForwarderProblem(w, http.StatusBadGateway)
					return
				}
				defer func() { _ = conn.Close() }()
				recordForwardedFirstByte(r.Context())
				rawOutput, upgraded = &rawUpgradeOutput{Conn: conn, response: w}, true
				upgradeReader <- reader
			} else {
				w.WriteHeader(int(init.GetStatus()))
				upgradeReader <- nil
				if isUpgradeRequest(r) && init.Error == "" {
					switch {
					case r.Method == http.MethodHead, init.GetStatus() == http.StatusNoContent, init.GetStatus() == http.StatusNotModified:
						refusalRemaining = 0
					case init.GetStatus() >= http.StatusOK:
						refusalRemaining = rawResponseContentLength(init.GetHeaders())
						if refusalRemaining < 0 && rawResponseChunked(init.GetHeaders()) {
							refusalChunked = &chunkedRefusal{}
						}
					}
				}
			}
			wroteHeader = true
			if upgraded || (!isUpgradeRequest(r) && isLongLivedForward(r) && init.GetStatus() >= http.StatusOK && init.GetStatus() < http.StatusBadRequest) {
				// A socket upgrade or declared raw stream has started. Drop only the ordinary
				// request budget; the raw session remains bounded by activity,
				// the 24-hour ceiling, and client cancellation.
				detachBudget()
				recordTrafficStreamDetached(r.Context())
				if upgraded {
					recordTrafficLongLivedSession(r.Context())
					observeRawUpgrade(r)
				}
				upgradeEstablished = true
			}
			if upgraded {
				// WebSocket clients reconnect; a restart closes the session
				// now instead of holding the drain for its whole grace.
				drain.EndOnShutdown(ctx, cancel)
			}
			touch()
			// Mirror fwdStreamOnceWithEvents: emit
			// wake.proxy_first_byte on the first downstream
			// byte. nil events opts out (legacy callers and
			// the test corpus).
			if evs := events; evs != nil && t.WakeID != "" {
				started := proxyStartFromContext(r.Context())
				emitAt := time.Now().UTC()
				var gatewayPhasesMS map[string]int64
				if trace := wakePhaseTraceFrom(r.Context()); trace != nil {
					gatewayPhasesMS = trace.gatewayPhasesMS(emitAt)
				}
				evs.EmitAsyncOnceCovering(r.Context(), firstByteOnceKey(r, t.WakeID), t.WakeID, evts.ProxyFirstByte{
					EmitAt:          emitAt,
					WakeID:          t.WakeID,
					AppID:           t.AppID,
					RequestID:       requestIDFrom(r),
					InstanceID:      t.InstanceID,
					NodeID:          t.NodeID,
					LatencyMs:       time.Since(wakeTimelineStart(r)).Milliseconds(),
					ProxyLatencyMs:  time.Since(started).Milliseconds(),
					GatewayPhasesMs: gatewayPhasesMS,
				})
			}
			// If the init carries an error string (the bridge
			// failed to dial the guest and wrote a synthetic
			// 502 with the dial error in the body), surface
			// that as the response body so a customer reading
			// `init.error != ''` sees the cause. The status
			// was already written above; the body is the
			// last write before the receiver loop exits.
			if init.Error != "" {
				markStaleTarget(r.Context())
				// Bridge dial failure is an upstream-
				// availability issue — the bridge wrote
				// the synthetic 502 from inside the
				// per-instance netns because the guest
				// refused the connect. Without this
				// label, the defer's default of
				// WSOutcomeClientDisconnect would tag
				// the histogram as customer-side churn
				// (PR-B code review finding #1:
				// polluting the
				// rate(gateway_ws_session_duration_seconds{outcome="client_disconnect"})
				// panel when the bridge is the source of
				// the failure).
				wsOutcome = WSOutcomeUpstreamUnavailable
				// The bridge wrote this synthetic 502 because
				// the guest refused the connect: it is the
				// platform's response, not app egress, so its
				// bytes are not billed.
				markPlatformResponse(w)
				_, _ = w.Write([]byte(init.Error + "\n"))
				flushSafe(w)
			}
			if refusalRemaining == 0 {
				flushSafe(w)
				break
			}
			continue
		}
		if chunk := frame.GetBodyChunk(); len(chunk) > 0 {
			if refusalChunked != nil {
				decoded, derr := refusalChunked.feed(chunk)
				if derr != nil {
					log.Debug("gateway: malformed chunked upgrade refusal from the guest; aborting",
						"node", t.NodeID, "err", derr.Error())
					wsOutcome = WSOutcomeUpstreamUnavailable
					recordForwardResponseAbort(w, http.StatusBadGateway)
					panic(http.ErrAbortHandler)
				}
				chunk = decoded
			}
			if refusalRemaining >= 0 && int64(len(chunk)) > refusalRemaining {
				chunk = chunk[:refusalRemaining]
			}
			// Issue #676 / ADR-080 follow-up, PR-B: rx byte
			// counter increments per chunk received
			// (guest→customer). Counter is increment-before-
			// write so the gauge / counter pair stays
			// self-consistent even if w.Write fails — the
			// bytes DID arrive from the guest, the
			// client_disconnect outcome label is for the
			// fact that they didn't reach the customer.
			if metrics != nil {
				metrics.AddWSSessionBytes(string(plan), WSDirectionRx, int64(len(chunk)))
			}
			if _, werr := rawOutput.Write(chunk); werr != nil {
				// Client disconnect mid-stream. The
				// receiver stops reading frames. The
				// body-copy goroutine is cancelled via
				// the ctxReader (F3 fix) so it exits
				// within the stream-teardown window;
				// drain bodyErrCh so the handler
				// doesn't return while the goroutine
				// is still unwinding.
				wsOutcome = WSOutcomeClientDisconnect
				log.Debug("gateway: raw forwarder stream client write failed",
					"node", t.NodeID, "err", werr.Error())
				cancel()
				<-bodyErrCh
				if wroteHeader && !upgradeEstablished {
					if trafficRevocationCause(r.Context()) == nil && requestBudgetExpired(r.Context()) && !errors.Is(r.Context().Err(), context.Canceled) {
						recordForwardResponseAbort(w, http.StatusGatewayTimeout)
					}
					panic(http.ErrAbortHandler)
				}
				return
			}
			// Egress ring: every raw-stream byte the gateway
			// forwards to the client counts toward this
			// instance's usage_minutes.tx_bytes bucket.
			// RecordResponseBytes is nil-safe on a nil
			// receiver and on an empty InstanceID (skip),
			// so the production path and the unit-test
			// corpus both call it unconditionally and the
			// guard lives at the sink boundary.
			if sink != nil {
				sink.RecordResponseBytes(t.InstanceID, int64(len(chunk)))
			}
			// Flush per Write so the H2C transport emits
			// a DATA frame on every body_chunk. The
			// statusRecorder's maybeFlush only fires at
			// the 32 KiB threshold or the periodic timer;
			// a WS frame of 256 bytes would otherwise
			// buffer in the gateway until one of those
			// triggers fired.
			if !upgraded {
				flushSafe(w)
			}
			if refusalRemaining > 0 {
				refusalRemaining -= int64(len(chunk))
				if refusalRemaining == 0 {
					break
				}
			}
			if refusalChunked != nil && refusalChunked.done {
				break
			}
		}
	}

	// Disarm the write callback before normal RPC cleanup cancels its context.
	// net/http still needs to flush the final chunk after this handler returns.
	if stopResponseWrites != nil {
		stopResponseWrites()
		stopResponseWrites = nil
	}
	cancel()
	// Wait for the body goroutine to drain so we can
	// distinguish a clean bidi close from a client-disconnect
	// (which surfaces as a Send error).
	var sendErr *rawRequestSendError
	if errors.As(<-bodyErrCh, &sendErr) {
		wsOutcome = WSOutcomeUpstreamUnavailable
	}
	// wsOutcome stays at WSOutcomeClientDisconnect (the defer's
	// default) for the clean bidi close. A future enhancement
	// could inspect bodyErrCh's final value to distinguish
	// client-initiated FIN from server-initiated close; for
	// PR-B the customer-side churn signal is sufficient.
}

// rawResponseContentLength is the guest response's Content-Length, or -1 when
// it has none or an unusable one.
func rawResponseContentLength(headers []*vmmdpb.Header) int64 {
	for _, h := range headers {
		if strings.EqualFold(h.GetName(), "Content-Length") {
			n, err := strconv.ParseInt(strings.TrimSpace(h.GetValue()), 10, 64)
			if err != nil || n < 0 {
				return -1
			}
			return n
		}
	}
	return -1
}

// finishForwardRequestBody joins the request pump on every exit, including
// panic, before the forwarding factory releases its activity slot (ADR-696).
func finishForwardRequestBody(cancel context.CancelFunc, result <-chan error) {
	cancel()
	for range result {
	}
}

// rawRequestHead reconstructs the inbound HTTP/1 request head for the raw
// Upgrade bridge. net/http has already parsed the wire bytes, so ordering and
// header casing may change, but the method, request target, Host, and all
// Upgrade semantics are preserved. Platform-only x-faas metadata follows the
// same guest-boundary policy as the ordinary HTTP forwarder.
func rawRequestHead(r *http.Request) ([]byte, error) {
	method := r.Method
	if method == "" {
		method = http.MethodGet
	}
	requestURI := r.URL.RequestURI()
	if requestURI == "" {
		requestURI = "/"
	}
	proto := r.Proto
	if proto == "" || strings.HasPrefix(proto, "HTTP/2") {
		proto = "HTTP/1.1"
	}

	headers := r.Header.Clone()
	faasPolicy := guestFaasHeaderPolicyFrom(r.Context())
	for name := range headers {
		if api.HasLowerPrefix(name, "x-faas-") && !faasPolicy.receives(name) {
			headers.Del(name)
		}
	}
	for _, kv := range guestEdgeJWTHeaders(r.Context()) {
		headers.Set(kv[0], kv[1])
	}
	injectGuestTraceContext(r.Context(), headers)

	var buf bytes.Buffer
	if _, err := fmt.Fprintf(&buf, "%s %s %s\r\n", method, requestURI, proto); err != nil {
		return nil, err
	}
	host := r.Host
	if host == "" {
		host = r.URL.Host
	}
	if host != "" {
		if _, err := fmt.Fprintf(&buf, "Host: %s\r\n", host); err != nil {
			return nil, err
		}
	}
	if r.ContentLength > 0 && headers.Get("Content-Length") == "" && len(r.TransferEncoding) == 0 {
		if _, err := fmt.Fprintf(&buf, "Content-Length: %d\r\n", r.ContentLength); err != nil {
			return nil, err
		}
	}
	if len(r.TransferEncoding) > 0 && headers.Get("Transfer-Encoding") == "" {
		headers.Set("Transfer-Encoding", strings.Join(r.TransferEncoding, ", "))
	}
	if err := headers.Write(&buf); err != nil {
		return nil, err
	}
	_, _ = buf.WriteString("\r\n")
	return buf.Bytes(), nil
}

// flushSafe is a recover-guarded wrapper around http.Flusher.Flush
// (via http.NewResponseController) for the raw-bytes Upgrade path.
// The inbound transport is H2C in production (a real Flusher), but
// the test corpus uses httptest.NewRecorder which is NOT a Flusher.
// http.NewResponseController(w).Flush() panics on a non-Flusher
// transport; recover() turns the panic into a no-op so the test
// corpus keeps working without per-test transport plumbing. The
// recover is per-call so a panic in production code surfaces
// correctly on the next Flush.
func flushSafe(w http.ResponseWriter) {
	defer func() {
		_ = recover() // non-Flusher transport: degrade to buffered Write
	}()
	_ = http.NewResponseController(w).Flush()
}

// ForwardingRawReverseProxy returns an http.Handler factory that
// drives the raw-bytes bridge (issue #676 / ADR-080). Where
// ForwardingReverseProxy routes plain HTTP through
// fwdOnceWithEvents → fwdStreamOnceWithEvents → ForwardHTTPStream,
// this factory routes Upgrade traffic through rawStreamOnceWithEvents
// → ForwardRawStream. The handler.ServeHTTP call site decides which
// factory's output to invoke (per the isUpgradeRequest detector);
// the factories share the same NodeClientLookup so the underlying
// gRPC channel is reused regardless of which RPC is in flight.
//
// sink is the per-instance egress ring (see pkg/gateway/egresssink)
// that the raw path's bytes flow into via
// rawStreamOnceWithEvents's RecordResponseBytes hook — the legacy
// setupStreamingWriter wrap at handler.go:2836-2838 is gated by
// !isUpgradeRequest(r), so the raw path does not install that
// onFlush hook itself. nil sink opts out (the test corpus and any
// pre-egress-ring callers); RecordResponseBytes is nil-safe.
func ForwardingRawReverseProxy(nodes NodeClientLookup, log *slog.Logger, sink *egresssink.EgressSink) func(t Target) http.Handler {
	return ForwardingRawReverseProxyWithEvents(nodes, log, nil, sink)
}

// ForwardingRawReverseProxyWithEvents is the events-aware variant
// of ForwardingRawReverseProxy (issue #676 / ADR-080). nil events
// opts out (pre-PR-C fixtures and the unit-test corpus).
func ForwardingRawReverseProxyWithEvents(nodes NodeClientLookup, log *slog.Logger, events *evts.Platform, sink *egresssink.EgressSink) func(t Target) http.Handler {
	return ForwardingRawReverseProxyWithEventsAndDrain(nodes, log, events, sink, nil)
}

// ForwardingRawReverseProxyWithEventsAndDrain (issue #587 / PR-A)
// is the drain-aware variant. The drain tracker, when non-nil, is
// held for the duration of the raw-stream pump so the gateway's
// graceful-shutdown drain waits for hijacked Upgrade pumps (which
// run outside any ServeHTTP envelope) instead of force-closing the
// conn on TimeoutStopSec=30s.
//
// The tracker is held by the closure returned for each Target via
// `tracker.Begin("upgrade")()` at the top of the inner handler.
// Storing the Done closure on conn-scoped state isn't possible
// here because the hijacker lives inside rawStreamOnceWithEvents;
// the simplest correct invariant is "the closure fires when this
// http.HandlerFunc returns, regardless of whether ServeHTTP has
// returned to net/http". The closure is the canonical
// defer-done pattern: it captures the per-request drain slot and
// releases it when the inner function exits.
//
// nil tracker = pre-PR-A behaviour, preserved for unit tests
// and the e2e harness.
func ForwardingRawReverseProxyWithEventsAndDrain(nodes NodeClientLookup, log *slog.Logger, events *evts.Platform, sink *egresssink.EgressSink, tracker *drain.Tracker) func(t Target) http.Handler {
	if log == nil {
		log = slog.Default()
	}
	return func(t Target) http.Handler {
		return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			// Drain tracker: holds the per-raw-pump drain slot
			// for the FULL lifetime of the hijacked Upgrade pump
			// (which outlives ServeHTTP's envelope — the bidi
			// gRPC stream keeps the conn open past this
			// function return).
			//
			// Correct shape is `defer tracker.Begin("upgrade")()`:
			//   - Begin("upgrade") runs IMMEDIATELY at the defer
			//     statement (increments the WaitGroup).
			//   - The Done closure is what gets deferred.
			//
			// The WRONG shape `defer func(){ tracker.Begin(...)() }()`
			// evaluates the entire closure body at function return
			// — Begin+Done both fire then, so the tracker never
			// sees a slot held during the pump.
			//
			// Begin is NOT nil-safe (it's a method on *Tracker), so
			// guard explicitly when the tracker is absent (e2e
			// harness, unit tests). When tracker == nil, returning
			// the no-op closure let the same `defer ...()` shape
			// be used at the call site without an if-defender
			// outside the defer statement itself.
			done := func() {}
			if tracker != nil {
				done = tracker.Begin("upgrade")
			}
			defer done()
			ctx := drain.WithShutdownNotice(contextWithProxyStart(r.Context(), time.Now()), tracker)
			cli, closer, ok := nodes.ClientFor(r.Context(), t.NodeID)
			if !ok {
				markStaleTarget(r.Context())
				writeForwarderProblem(w, http.StatusServiceUnavailable)
				return
			}
			defer func() { _ = closer.Close() }()
			rawStreamOnceWithEvents(w, r.WithContext(ctx), cli, log, t, events, sink)
		})
	}
}

// ctxReader is a context-aware io.Reader wrapper used by the
// stream body-copy goroutines. Request bodies normally implement
// io.Closer, so newCtxReader watches the derived stream context and
// closes them to unblock a real network read. The pre-read check handles
// already-cancelled contexts without touching the body and avoids a
// helper goroutine allocation for every body chunk.
//
// Issue #471 review F3: the body goroutine still exits when an inbound
// HTTP request is cancelled because the server closes its Request.Body.
// The previous implementation created an additional goroutine and
// channel for every Read call, which amplified allocations and goroutine
// pressure for large uploads.
type ctxReader struct {
	r        io.Reader
	ctx      context.Context
	closer   io.Closer
	done     chan struct{}
	stopOnce sync.Once
}

// newCtxReader attaches cancellation to a closable reader. The returned stop
// function must be called when the owning goroutine exits so the watcher does
// not outlive a completed request body.
func newCtxReader(ctx context.Context, r io.Reader) (*ctxReader, func()) {
	cr := &ctxReader{r: r, ctx: ctx}
	closer, ok := r.(io.Closer)
	if !ok {
		return cr, func() {}
	}
	cr.closer = closer
	cr.done = make(chan struct{})
	go func() {
		select {
		case <-ctx.Done():
			_ = closer.Close()
		case <-cr.done:
		}
	}()
	return cr, cr.stop
}

func (cr *ctxReader) stop() {
	if cr.done != nil {
		cr.stopOnce.Do(func() { close(cr.done) })
	}
}

func (cr *ctxReader) Read(p []byte) (int, error) {
	if cr == nil || cr.r == nil {
		return 0, io.EOF
	}
	if cr.ctx != nil {
		select {
		case <-cr.ctx.Done():
			return 0, cr.ctx.Err()
		default:
		}
	}
	n, err := cr.r.Read(p)
	if cr.ctx != nil {
		if ctxErr := cr.ctx.Err(); ctxErr != nil {
			return 0, ctxErr
		}
	}
	return n, err
}

// NodeClientCache is the production implementation of NodeClientLookup.
// It caches one *grpc.ClientConn per compute_node.id, dialed lazily on
// first use. Eviction: a per-cache subscribe call drops entries when
// the underlying compute_nodes row changes (admin update) or is
// deactivated (heartbeat watchdog). Closer-on-each-call lets the cache
// track outstanding leases — used in tests to assert the cache is
// touched exactly once per request.
type NodeClientCache struct {
	mu      sync.Mutex
	clients map[string]*nodeConn // nodeID -> current conn
	// dialing coalesces the first-use resolver + gRPC dial for a node.
	// Without this map, a burst that lands on a new node makes every
	// request perform the same Postgres target lookup and start a
	// duplicate connection before the cache re-check wins.
	dialing map[string]*nodeDialCall

	dial func(ctx context.Context, target string) (*grpc.ClientConn, error)
	// nodeName and dialNode, set by WithNodeBinding, replace dial so each
	// connection accepts only the vmmd leaf of the node it was opened for
	// (ADR-20261108124106).
	nodeName func(ctx context.Context, nodeID string) (string, bool)
	dialNode func(ctx context.Context, target, name string) (*grpc.ClientConn, error)
	log      *slog.Logger
	// restartNotices, when set, holds stream opens through a node's planned
	// vmmd restart (vmmd_restart_hold.go).
	restartNotices *restartNotices
	// forwardTarget and dialForward, set by WithForwarders, give a node that
	// runs forwardd a second connection its forwards prefer
	// (forwardd_route.go).
	forwardTarget func(ctx context.Context, nodeID string) (target, name string, ok bool)
	dialForward   func(ctx context.Context, target, name string) (*grpc.ClientConn, error)
	forwardRoutes *prometheus.CounterVec
}

// nodeConn is one dialed connection and the leases on it. Leases are counted
// per connection, not per node: the count used to live in a map keyed by node
// ID, so an eviction with requests in flight dropped the count and leaked the
// connection, and the old leases then decremented the next connection's count
// until an eviction closed it under live requests (bug hunt 2026-10-28 B17).
// Guarded by NodeClientCache.mu.
type nodeConn struct {
	conn *grpc.ClientConn
	// fwd is the node's forwardd connection, nil when it runs none.
	fwd    *grpc.ClientConn
	target string
	refs   int
	// retired is set once the conn left the cache; the last lease closes it.
	retired bool
}

// WithRestartNotices makes forwards to a node whose vmmd is restarting under
// a planned notice wait for the successor instead of failing. Startup only.
func (c *NodeClientCache) WithRestartNotices(store RestartNoticeReader) *NodeClientCache {
	if c != nil && store != nil {
		c.restartNotices = &restartNotices{store: store, now: time.Now}
	}
	return c
}

// WithForwarders makes forwards to a node that runs forwardd prefer it
// (connection-survival ADR §1, slice 7). target resolves a node's forwardd
// dial target and the name its leaf must carry; dial opens it. routes, if
// set, counts each forward by the daemon that carried it. Startup only.
func (c *NodeClientCache) WithForwarders(target func(ctx context.Context, nodeID string) (string, string, bool), dial func(ctx context.Context, target, name string) (*grpc.ClientConn, error), routes *prometheus.CounterVec) *NodeClientCache {
	if c != nil && target != nil && dial != nil {
		c.forwardTarget, c.dialForward, c.forwardRoutes = target, dial, routes
	}
	return c
}

// dialForwarder opens nodeID's forwardd connection, or returns nil when the
// node runs none or the dial fails: its forwards then go to vmmd alone.
func (c *NodeClientCache) dialForwarder(ctx context.Context, nodeID string) *grpc.ClientConn {
	if c.forwardTarget == nil {
		return nil
	}
	target, name, ok := c.forwardTarget(ctx, nodeID)
	if !ok || target == "" {
		return nil
	}
	conn, err := c.dialForward(ctx, target, name)
	if err != nil {
		if c.log != nil {
			c.log.Warn("gateway: forwardd dial failed; forwarding through vmmd",
				"node", nodeID, "target", target, "err", err.Error())
		}
		return nil
	}
	return conn
}

// close closes the node's connections.
func (n *nodeConn) close() error {
	var errs []error
	if n.conn != nil {
		errs = append(errs, n.conn.Close())
	}
	if n.fwd != nil {
		errs = append(errs, n.fwd.Close())
	}
	return errors.Join(errs...)
}

// WithNodeBinding makes every dial name the node it is for: name resolves a
// compute_nodes.id to its compute_nodes.name, and dial must accept only a
// vmmd leaf whose CN is that name (wire.ExpectPeerCN). The target_url
// alone is a row compute nodes can write, so without the binding a
// compromised node could take another node's forwards (ADR-20261108124106).
// Startup only.
func (c *NodeClientCache) WithNodeBinding(name func(ctx context.Context, nodeID string) (string, bool), dial func(ctx context.Context, target, name string) (*grpc.ClientConn, error)) *NodeClientCache {
	if c != nil && name != nil && dial != nil {
		c.nodeName, c.dialNode = name, dial
	}
	return c
}

// dialFor opens the connection for nodeID at target, bound to the node's
// name when WithNodeBinding is set.
func (c *NodeClientCache) dialFor(ctx context.Context, nodeID, target string) (*grpc.ClientConn, error) {
	if c.dialNode != nil {
		name, ok := c.nodeName(ctx, nodeID)
		if !ok || name == "" {
			return nil, fmt.Errorf("gateway: no compute_nodes.name for node %q to bind the dial to", nodeID)
		}
		return c.dialNode(ctx, target, name)
	}
	if c.dial == nil {
		return nil, errors.New("gateway: node client cache has no dialer")
	}
	return c.dial(ctx, target)
}

// client is the VmmdClient a lease of entry hands out.
func (c *NodeClientCache) client(nodeID string, entry *nodeConn) vmmdpb.VmmdClient {
	cli := vmmdpb.VmmdClient(vmmdpb.NewVmmdClient(entry.conn))
	if c.restartNotices != nil {
		cli = restartHoldClient{VmmdClient: cli, conn: entry.conn, node: nodeID, notices: c.restartNotices, log: c.log}
	}
	if entry.fwd != nil {
		cli = forwarddClient{VmmdClient: cli, fwd: forwardpb.NewForwarderClient(entry.fwd), fwdConn: entry.fwd, vmmdConn: entry.conn, node: nodeID, routes: c.forwardRoutes, log: c.log}
	}
	return cli
}

// leaseLocked takes a lease on entry. Caller holds c.mu.
func (c *NodeClientCache) leaseLocked(nodeID string, entry *nodeConn) (vmmdpb.VmmdClient, io.Closer) {
	entry.refs++
	return c.client(nodeID, entry), &leaseCloser{c: c, entry: entry}
}

type nodeDialCall struct {
	done        chan struct{}
	invalidated bool
}

// NewNodeClientCache wires a cache with the given dialer (production:
// pkg/wire.DialContext; tests: a fake that returns an in-process
// bufconn). log may be nil.
func NewNodeClientCache(dial func(ctx context.Context, target string) (*grpc.ClientConn, error), log *slog.Logger) *NodeClientCache {
	if log == nil {
		log = slog.Default()
	}
	return &NodeClientCache{
		clients: map[string]*nodeConn{},
		dialing: map[string]*nodeDialCall{},
		dial:    dial,
		log:     log,
	}
}

// ClientFor resolves nodeID to a VmmdClient on a cached
// *grpc.ClientConn. Returns ok=false on a dial failure; the caller
// surfaces 503. Each successful call leases the connection so Evict()
// can wait for in-flight requests before closing it.
//
// On a cache miss, one caller looks the node's dial target up via the
// resolver (production: pkg/state.ComputeNodeByID; tests: a fixed
// map) and establishes the connection. Concurrent callers wait for
// that same dial and then lease the resulting connection.
func (c *NodeClientCache) ClientFor(ctx context.Context, nodeID string) (vmmdpb.VmmdClient, io.Closer, bool) {
	if c == nil || nodeID == "" {
		return nil, nil, false
	}
	c.mu.Lock()
	if c.clients == nil {
		c.clients = map[string]*nodeConn{}
	}
	if entry, ok := c.clients[nodeID]; ok {
		cli, lease := c.leaseLocked(nodeID, entry)
		c.mu.Unlock()
		return cli, lease, true
	}
	if c.dialing == nil {
		c.dialing = map[string]*nodeDialCall{}
	}
	if call, exists := c.dialing[nodeID]; exists {
		c.mu.Unlock()
		select {
		case <-call.done:
			c.mu.Lock()
			defer c.mu.Unlock()
			entry, ok := c.clients[nodeID]
			if !ok {
				return nil, nil, false
			}
			cli, lease := c.leaseLocked(nodeID, entry)
			return cli, lease, true
		case <-ctx.Done():
			return nil, nil, false
		}
	}
	call := &nodeDialCall{done: make(chan struct{})}
	c.dialing[nodeID] = call
	c.mu.Unlock()

	// Resolve and dial outside the cache lock: resolver/database work
	// must not block hits for other nodes.
	target, ok := c.resolveTarget(ctx, nodeID)
	if !ok {
		c.finishNodeDial(nodeID, call, nil, nil, "")
		return nil, nil, false
	}
	if c.dial == nil && c.dialNode == nil {
		c.finishNodeDial(nodeID, call, nil, nil, "")
		return nil, nil, false
	}
	conn, err := c.dialFor(ctx, nodeID, target)
	if err != nil {
		if c.log != nil {
			c.log.Warn("gateway: vmmd dial failed",
				"node", nodeID, "target", target, "err", err.Error())
		}
		c.finishNodeDial(nodeID, call, nil, nil, "")
		return nil, nil, false
	}
	fwd := c.dialForwarder(ctx, nodeID)
	cli, lease, ok := c.finishNodeDial(nodeID, call, conn, fwd, target)
	if !ok {
		// The node was evicted or the cache was closed while the dial
		// was in flight. The dial result was not published and is now
		// owned by this caller.
		_ = (&nodeConn{conn: conn, fwd: fwd}).close()
		return nil, nil, false
	}
	return cli, lease, true
}

// finishNodeDial publishes a successful connection with the leader's lease
// and wakes all waiters. It returns ok=false when an eviction/close
// invalidated the in-flight dial.
func (c *NodeClientCache) finishNodeDial(nodeID string, call *nodeDialCall, conn, fwd *grpc.ClientConn, target string) (vmmdpb.VmmdClient, io.Closer, bool) {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.dialing != nil {
		delete(c.dialing, nodeID)
	}
	if call.invalidated || conn == nil {
		close(call.done)
		return nil, nil, false
	}
	if c.clients == nil {
		c.clients = map[string]*nodeConn{}
	}
	entry := &nodeConn{conn: conn, fwd: fwd, target: target}
	c.clients[nodeID] = entry
	cli, lease := c.leaseLocked(nodeID, entry)
	close(call.done)
	return cli, lease, true
}

// resolveTarget is the seam that turns a compute_node.id into the
// dial target string ("tcp://<overlay-ip>:50051" for a remote box,
// "unix:///run/faas/vmmd.sock" for default-local). Production wires
// this to pkg/state.ComputeNodeByID + ParseTarget; tests pass a fixed
// map. Returning the empty string means "unknown node" and yields
// ok=false from ClientFor.
var resolveNodeTarget = func(ctx context.Context, nodeID string) (string, bool) {
	// Production resolver installed by cmd/gatewayd-internal/at startup.
	return "", false
}

// SetNodeResolver replaces the package-level resolver. Production
// calls this once during wiring; tests inject a fake. Splitting the
// resolver out (rather than passing it through NodeClientCache's
// constructor) lets the same cache type serve cmd/gatewayd-internal's wiring
// without dragging state.Store into the gateway package — pkg/gateway
// stays pkg/api-only by design (CLAUDE.md ownership).
func SetNodeResolver(fn func(ctx context.Context, nodeID string) (string, bool)) {
	resolveNodeTarget = fn
}

func (c *NodeClientCache) resolveTarget(ctx context.Context, nodeID string) (string, bool) {
	return resolveNodeTarget(ctx, nodeID)
}

// Evict drops the cached conn for nodeID. Safe to call from a
// LISTEN/NOTIFY goroutine; requests that leased the conn finish on it,
// and the last of them closes it.
func (c *NodeClientCache) Evict(nodeID string) { c.evict(nodeID) }

// evict is Evict, reporting whether a cached conn was dropped.
func (c *NodeClientCache) evict(nodeID string) bool {
	c.mu.Lock()
	if c.dialing != nil {
		if call, ok := c.dialing[nodeID]; ok {
			call.invalidated = true
		}
	}
	entry, ok := c.clients[nodeID]
	if !ok {
		c.mu.Unlock()
		return false
	}
	delete(c.clients, nodeID)
	entry.retired = true
	idle := entry.refs == 0
	c.mu.Unlock()
	if idle {
		_ = entry.close()
	}
	return true
}

// EvictIfChanged drops the cached conn for nodeID when the node is no
// longer active or its dial target changed. Every heartbeat re-registration
// fires compute_node_changed, and evicting on each one re-dialed every node
// about 360 times an hour per gateway (bug hunt 2026-10-28 B17).
func (c *NodeClientCache) EvictIfChanged(ctx context.Context, nodeID string, active bool) bool {
	if active {
		c.mu.Lock()
		entry, cached := c.clients[nodeID]
		c.mu.Unlock()
		if !cached {
			return false
		}
		if target, ok := c.resolveTarget(ctx, nodeID); ok && target == entry.target {
			return false
		}
	}
	return c.evict(nodeID)
}

// Close shuts down every cached conn. Called by cmd/gatewayd-internal/on
// SIGHUP / SIGTERM. In-flight requests see a closed conn (gRPC
// surfaces Unavailable); the listener stops accepting new ones.
func (c *NodeClientCache) Close() error {
	c.mu.Lock()
	for _, call := range c.dialing {
		call.invalidated = true
	}
	entries := c.clients
	c.clients = map[string]*nodeConn{}
	for _, entry := range entries {
		entry.retired = true
	}
	c.mu.Unlock()
	var errs []error
	for _, entry := range entries {
		if err := entry.close(); err != nil {
			errs = append(errs, err)
		}
	}
	return errors.Join(errs...)
}

// leaseCloser releases one lease on the connection it was taken on. The
// connection stays cached for the next caller; once evicted, the last lease
// closes it. Close is idempotent.
type leaseCloser struct {
	c        *NodeClientCache
	entry    *nodeConn
	released bool
}

func (l *leaseCloser) Close() error {
	l.c.mu.Lock()
	if l.released {
		l.c.mu.Unlock()
		return nil
	}
	l.released = true
	l.entry.refs--
	closeConn := l.entry.retired && l.entry.refs == 0
	l.c.mu.Unlock()
	if closeConn {
		return l.entry.close()
	}
	return nil
}

// forwardBodySender is the request half of a ForwardHTTPStream.
type forwardBodySender interface {
	Send(*vmmdpb.ForwardHTTPStreamRequest) error
	CloseSend() error
}

const (
	// forwardRequestBodyDiscardMaxBytes bounds how much of an upload the
	// gateway reads and discards after a complete response whose guest did
	// not read the whole body (fwdStreamOnceWithEvents). It matches the
	// largest body any forward path accepts.
	forwardRequestBodyDiscardMaxBytes = api.RawStreamMaxRequestBytes
)

// pumpForwardRequestBody streams body to the forward stream in 8 KiB chunks
// and reports the first error (client disconnect, send failure) on result,
// which it closes. A cancelled ctx closes body through the ctxReader, so a
// stalled upload does not hold the goroutine until the server's ReadTimeout
// (issue #471 review F3).
func pumpForwardRequestBody(ctx context.Context, body io.Reader, stream forwardBodySender, touch func(), result chan<- error) {
	defer close(result)
	cr, stopReader := newCtxReader(ctx, body)
	defer stopReader()
	buf := make([]byte, 8*1024)
	for {
		n, err := cr.Read(buf)
		if n > 0 {
			touch()
			if serr := stream.Send(&vmmdpb.ForwardHTTPStreamRequest{
				Frame: &vmmdpb.ForwardHTTPStreamRequest_BodyChunk{
					BodyChunk: append([]byte(nil), buf[:n]...),
				},
			}); serr != nil {
				result <- serr
				return
			}
		}
		if errors.Is(err, io.EOF) {
			_ = stream.CloseSend()
			result <- nil
			return
		}
		if err != nil {
			_ = stream.CloseSend()
			result <- err
			return
		}
	}
}

// discardForwardRequestBody reads and drops the rest of a request body the
// guest no longer accepts, up to limit bytes. It stops at the end of the
// body, on any read error (the discard's read deadline, the ctxReader's
// cancellation), or at the cap, past which the connection closes as before.
// It does not refresh the session's idle timer: discarding is not activity.
func discardForwardRequestBody(body io.Reader, buf []byte, limit int64) {
	var read int64
	for read < limit {
		n, err := body.Read(buf)
		read += int64(n)
		if err != nil {
			return
		}
	}
}
