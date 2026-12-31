package gateway

// forwardd routing (connection-survival ADR §1, P2 slice 7). A node that
// publishes compute_nodes.forward_target_url runs forwardd, which carries
// streams through the instance's bridge without vmmd, so a vmmd restart
// cuts none of them. The gateway prefers it for a forward that names its
// wake and carries no sealed edge secrets (only vmmd opens those).
//
// forwardd answers from the node's bridge registry, which lists only
// instances on registered bridges. So a forward first sends its init to
// forwardd and waits for the response headers forwardd sends once it has
// the bridge. Before those, no request byte past the init has left the
// gateway, so on NotFound, Unavailable, Unimplemented or FailedPrecondition
// it opens the same stream through vmmd and resends the init. A frozen
// instance is answered as vmmd would answer it. Once forwardd has sent its
// headers the stream stays on forwardd.

import (
	"context"
	"errors"
	"io"
	"log/slog"

	"github.com/prometheus/client_golang/prometheus"
	"google.golang.org/grpc"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/connectivity"
	"google.golang.org/grpc/status"

	forwardpb "github.com/onebox-faas/faas/api/proto/onebox/faas/forward/v1"
	vmmdpb "github.com/onebox-faas/faas/api/proto/onebox/faas/vmmd/v1"
)

// Route reasons for gateway_forward_route_total.
const (
	forwardRouteForwardd = "forwardd"
	forwardRouteVmmd     = "vmmd"

	routeReasonServed     = "served"
	routeReasonIneligible = "ineligible"
	routeReasonOpen       = "open_failed"
)

// NewForwardRouteMetric is gateway_forward_route_total{route,reason}: each
// forward a forwardd-enabled node carried, by the daemon that carried it and
// why. Register it on the gateway's registry.
func NewForwardRouteMetric() *prometheus.CounterVec {
	return prometheus.NewCounterVec(prometheus.CounterOpts{
		Name: "gateway_forward_route_total",
		Help: "Forwards to nodes that run forwardd, by the daemon that carried them (forwardd or vmmd) and why (connection-survival ADR §1).",
	}, []string{"route", "reason"})
}

type forwarddRouteKey struct{}

// withForwarddRoute marks a forward forwardd may carry: it names its wake.
func withForwarddRoute(ctx context.Context, wakeID string, sealedHeaders bool) context.Context {
	if wakeID == "" || sealedHeaders {
		return ctx
	}
	return context.WithValue(ctx, forwarddRouteKey{}, true)
}

func forwarddRouted(ctx context.Context) bool {
	routed, _ := ctx.Value(forwarddRouteKey{}).(bool)
	return routed
}

// routingWake is the wake a forward to t is bound to.
func routingWake(t Target) string {
	if t.routingWakeID != "" {
		return t.routingWakeID
	}
	return t.WakeID
}

// forwarddClient is a node's VmmdClient whose Forward* streams prefer the
// node's forwardd.
type forwarddClient struct {
	vmmdpb.VmmdClient
	fwd forwardpb.ForwarderClient
	// fwdConn and vmmdConn carry fwd and VmmdClient; nil in tests.
	fwdConn, vmmdConn *grpc.ClientConn

	node   string
	routes *prometheus.CounterVec
	log    *slog.Logger
}

func (c forwarddClient) ForwardHTTPStream(ctx context.Context, opts ...grpc.CallOption) (grpc.BidiStreamingClient[vmmdpb.ForwardHTTPStreamRequest, vmmdpb.ForwardHTTPStreamResponse], error) {
	return preferForwardd(ctx, c,
		func(ctx context.Context) (grpc.BidiStreamingClient[vmmdpb.ForwardHTTPStreamRequest, vmmdpb.ForwardHTTPStreamResponse], error) {
			return c.fwd.ForwardHTTPStream(ctx, opts...)
		},
		func(ctx context.Context) (grpc.BidiStreamingClient[vmmdpb.ForwardHTTPStreamRequest, vmmdpb.ForwardHTTPStreamResponse], error) {
			return c.VmmdClient.ForwardHTTPStream(ctx, opts...)
		})
}

// ForwardRawStream stays on vmmd: an upgraded connection holds an HTTP
// admission slot for its life, which only vmmd counts (forwardd refuses it
// too).
func (c forwarddClient) ForwardRawStream(ctx context.Context, opts ...grpc.CallOption) (grpc.BidiStreamingClient[vmmdpb.ForwardRawRequest, vmmdpb.ForwardRawResponse], error) {
	return c.VmmdClient.ForwardRawStream(ctx, opts...)
}

func (c forwarddClient) ForwardTCPStream(ctx context.Context, opts ...grpc.CallOption) (grpc.BidiStreamingClient[vmmdpb.ForwardTCPRequest, vmmdpb.ForwardTCPResponse], error) {
	return preferForwardd(ctx, c,
		func(ctx context.Context) (grpc.BidiStreamingClient[vmmdpb.ForwardTCPRequest, vmmdpb.ForwardTCPResponse], error) {
			return c.fwd.ForwardTCPStream(ctx, opts...)
		},
		func(ctx context.Context) (grpc.BidiStreamingClient[vmmdpb.ForwardTCPRequest, vmmdpb.ForwardTCPResponse], error) {
			return c.VmmdClient.ForwardTCPStream(ctx, opts...)
		})
}

func (c forwarddClient) ForwardUDPStream(ctx context.Context, opts ...grpc.CallOption) (grpc.BidiStreamingClient[vmmdpb.ForwardUDPRequest, vmmdpb.ForwardUDPResponse], error) {
	return preferForwardd(ctx, c,
		func(ctx context.Context) (grpc.BidiStreamingClient[vmmdpb.ForwardUDPRequest, vmmdpb.ForwardUDPResponse], error) {
			return c.fwd.ForwardUDPStream(ctx, opts...)
		},
		func(ctx context.Context) (grpc.BidiStreamingClient[vmmdpb.ForwardUDPRequest, vmmdpb.ForwardUDPResponse], error) {
			return c.VmmdClient.ForwardUDPStream(ctx, opts...)
		})
}

func (c forwarddClient) count(route, reason string) {
	if c.routes != nil {
		c.routes.WithLabelValues(route, reason).Inc()
	}
}

// connectVmmd starts vmmd's connection along with forwardd's when that one is
// down, so a machine that does not answer costs a forward one connect wait,
// not one after the other.
func (c forwarddClient) connectVmmd() {
	if c.fwdConn != nil && c.vmmdConn != nil && c.fwdConn.GetState() != connectivity.Ready {
		c.vmmdConn.Connect()
	}
}

type streamOpener[Req, Resp any] func(context.Context) (grpc.BidiStreamingClient[Req, Resp], error)

// preferForwardd opens a forward on forwardd when it may carry it, and on
// vmmd otherwise or when forwardd's stream does not open.
func preferForwardd[Req, Resp any](ctx context.Context, c forwarddClient, openFwd, openVmmd streamOpener[Req, Resp]) (grpc.BidiStreamingClient[Req, Resp], error) {
	if !forwarddRouted(ctx) {
		c.count(forwardRouteVmmd, routeReasonIneligible)
		return openVmmd(ctx)
	}
	c.connectVmmd()
	fctx, cancel := context.WithCancel(ctx)
	s, err := openFwd(fctx)
	if err != nil {
		cancel()
		c.count(forwardRouteVmmd, routeReasonOpen)
		return openVmmd(ctx)
	}
	return &forwarddProbe[Req, Resp]{BidiStreamingClient: s, ctx: ctx, cancel: cancel, openVmmd: openVmmd, c: c}, nil
}

// forwarddProbe is a forward opened on forwardd. Its first Send (the init)
// waits for forwardd's headers and moves the stream to vmmd on a refusal.
// The callers send the init before any other call on the stream, so the
// swap happens before they read or send anything else.
type forwarddProbe[Req, Resp any] struct {
	grpc.BidiStreamingClient[Req, Resp]
	ctx      context.Context
	cancel   context.CancelFunc
	openVmmd streamOpener[Req, Resp]
	c        forwarddClient
	decided  bool
}

func (p *forwarddProbe[Req, Resp]) Send(m *Req) error {
	if p.decided {
		return p.BidiStreamingClient.Send(m)
	}
	p.decided = true
	err := p.BidiStreamingClient.Send(m)
	if err == nil || errors.Is(err, io.EOF) {
		// io.EOF: forwardd ended the stream; its status follows.
		err = p.awaitHeaders()
	}
	if err == nil {
		p.c.count(forwardRouteForwardd, routeReasonServed)
		return nil
	}
	reason, ok := forwarddFallback(err)
	if !ok || p.ctx.Err() != nil {
		return err
	}
	p.cancel()
	p.c.count(forwardRouteVmmd, reason)
	if p.c.log != nil && reason != codes.NotFound.String() {
		p.c.log.Debug("gateway: forwardd refused a forward; using vmmd", "node", p.c.node, "err", err.Error())
	}
	v, verr := p.openVmmd(p.ctx)
	if verr != nil {
		return verr
	}
	p.BidiStreamingClient = v
	return v.Send(m)
}

// awaitHeaders waits for forwardd's headers. A stream that ended without
// any reports nil metadata and no error; RecvMsg then returns its status
// (grpc.ClientStream.Header).
func (p *forwarddProbe[Req, Resp]) awaitHeaders() error {
	md, err := p.Header()
	if err != nil || md != nil {
		return err
	}
	err = p.RecvMsg(new(Resp))
	if err == nil || errors.Is(err, io.EOF) {
		// No headers yet a message or a clean end: not a forwardd answer.
		return status.Error(codes.Internal, "forwardd ended the stream without headers or a status")
	}
	return err
}

// forwarddFallback reports whether vmmd may carry a forward forwardd
// refused before its headers, and the refusal's reason label.
func forwarddFallback(err error) (string, bool) {
	st, ok := status.FromError(err)
	if !ok {
		return "", false
	}
	switch st.Code() {
	case codes.NotFound, codes.Unimplemented, codes.FailedPrecondition:
		return st.Code().String(), true
	case codes.Unavailable:
		// A frozen instance is answered as vmmd answers it.
		if instanceFrozenRefusal(err) {
			return "", false
		}
		return st.Code().String(), true
	default:
		return "", false
	}
}
