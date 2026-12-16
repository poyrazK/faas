// adr: 1138, 20261102082606
package vmmdgrpc

import (
	"context"
	"net/netip"
	"sync"
	"time"

	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"

	vmmdpb "github.com/onebox-faas/faas/api/proto/onebox/faas/vmmd/v1"
	"github.com/onebox-faas/faas/pkg/fcvm"
	"github.com/onebox-faas/faas/pkg/instancebridge"
)

// inflightForward is what vmmd keeps of an HTTP forward while it is in
// flight: its traceparent (ADR-1138) and when its request budget runs out
// (ADR-20261102082606). Either may be empty.
type inflightForward struct {
	traceparent string
	deadline    time.Time
}

// inflightTraces keeps the traceparent and deadline of each HTTP forward
// while it is in flight, next to the activity counter and nothing else of
// the request. The zero value is ready to use.
type inflightTraces struct {
	mu         sync.Mutex
	next       uint64
	byInstance map[string]map[uint64]inflightForward
}

// begin records one HTTP forward and returns the func that ends it. The
// forward may carry neither a traceparent nor a deadline: it still counts, so
// an instance serving one traced and one untraced request is not mistaken
// for serving one.
func (t *inflightTraces) begin(instance string, forward inflightForward) func() {
	if instance == "" {
		return func() {}
	}
	t.mu.Lock()
	defer t.mu.Unlock()
	if t.byInstance == nil {
		t.byInstance = map[string]map[uint64]inflightForward{}
	}
	forwards := t.byInstance[instance]
	if forwards == nil {
		forwards = map[uint64]inflightForward{}
		t.byInstance[instance] = forwards
	}
	t.next++
	id := t.next
	forwards[id] = forward
	return func() {
		t.mu.Lock()
		defer t.mu.Unlock()
		delete(t.byInstance[instance], id)
		if len(t.byInstance[instance]) == 0 {
			delete(t.byInstance, instance)
		}
	}
}

// only returns the instance's one HTTP forward in flight.
func (t *inflightTraces) only(instance string) (inflightForward, bool) {
	t.mu.Lock()
	defer t.mu.Unlock()
	forwards := t.byInstance[instance]
	if len(forwards) != 1 {
		return inflightForward{}, false
	}
	for _, forward := range forwards {
		return forward, true
	}
	return inflightForward{}, false
}

// forwardOf is what vmmd keeps of an HTTP forward that starts at now.
func forwardOf(req *vmmdpb.ForwardHTTPRequestInit, now time.Time) inflightForward {
	return inflightForward{traceparent: forwardTraceparent(req), deadline: forwardDeadline(req, now)}
}

// forwardDeadline is when the request's X-Faas-Deadline-Ms budget, counted
// from now, runs out; zero without one (instancebridge.RequestTrace, which
// the bridge applies to forwardd's requests).
func forwardDeadline(req *vmmdpb.ForwardHTTPRequestInit, now time.Time) time.Time {
	_, deadline := instancebridge.RequestTrace(initHeaders(req), now)
	return deadline
}

// forwardTraceparent is the request's single valid W3C traceparent, or "".
func forwardTraceparent(req *vmmdpb.ForwardHTTPRequestInit) string {
	traceparent, _ := instancebridge.RequestTrace(initHeaders(req), time.Time{})
	return traceparent
}

func initHeaders(req *vmmdpb.ForwardHTTPRequestInit) [][2]string {
	headers := make([][2]string, 0, len(req.GetHeaders()))
	for _, h := range req.GetHeaders() {
		if h != nil {
			headers = append(headers, [2]string{h.GetName(), h.GetValue()})
		}
	}
	return headers
}

// InflightRequestTrace answers with the traceparent and deadline of the one
// request the serving instance behind a service call's source address is
// handling (ADR-1138, ADR-20261102082606): only when exactly one forward of
// any kind (HTTP, upgrade, TCP, UDP, dispatch) is in flight and it is an HTTP
// request. The traceparent is set when that request carried a valid one, the
// deadline when it carried a request budget. The caller comes from the same
// host-owned live identity as ResolveServiceCaller, never a cached address
// mapping. Anything else answers empty.
func (s *Server) InflightRequestTrace(ctx context.Context, req *vmmdpb.InflightRequestTraceRequest) (*vmmdpb.InflightRequestTraceResponse, error) {
	address, err := netip.ParseAddr(req.GetSourceIp())
	if err != nil || !address.Is4() {
		return nil, status.Error(codes.InvalidArgument, "invalid service caller address")
	}
	provider, ok := s.vmm.(interface {
		ResolveServiceCaller(netip.Addr) (fcvm.ServiceCallerIdentity, bool)
	})
	if !ok || s.activity == nil {
		return &vmmdpb.InflightRequestTraceResponse{}, nil
	}
	identity, matched := provider.ResolveServiceCaller(address)
	// App and Job tasks serve no requests.
	if !matched || identity.InstanceID == "" || identity.AppTask || identity.JobTask {
		return &vmmdpb.InflightRequestTraceResponse{}, nil
	}
	instance := identity.InstanceID
	var forward inflightForward
	inflight, seen := s.activity.Inflight(instance)
	if s.streamBridges.activityHeld(instance) {
		inflight-- // vmmd's hold for work only the bridge carries
	}
	switch {
	case seen && inflight == 1:
		// vmmd's one forward is the instance's only work only when its
		// bridges carry none of forwardd's beside it.
		if open, known := s.streamBridges.bridgeReportedOpenKnown(instance); !known || open != 0 {
			ok = false
			break
		}
		forward, ok = s.inflightTraces.only(instance)
	case inflight == 0:
		// Nothing through vmmd: the request may be one forwardd carries,
		// which only its bridge knows (bridge_events.go).
		forward, ok = s.streamBridges.bridgeInflight(ctx, instance)
	default:
		ok = false
	}
	if !ok {
		return &vmmdpb.InflightRequestTraceResponse{}, nil
	}
	resp := &vmmdpb.InflightRequestTraceResponse{Traceparent: forward.traceparent}
	if !forward.deadline.IsZero() {
		resp.DeadlineUnixMs = forward.deadline.UnixMilli()
	}
	return resp, nil
}
