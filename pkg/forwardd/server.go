// Package forwardd serves the Forwarder service (connection-survival ADR §1,
// P2): the Forward* RPCs that vmmd serves today, answered from the node's
// bridge registry instead of vmmd's memory. forwardd resolves (instance,
// wake_id) against the registry vmmd keeps (pkg/bridgeregistry), checks the
// bridge socket's peer is the uid the entry names, and moves bytes through
// a session on that bridge (pkg/forwardstream, the code vmmd forwards with).
// It holds no customer config and never talks to vmmd: an instance's gate,
// activity and teardown live in its bridge, so a forwardd restart cuts only
// its own streams and a vmmd restart cuts none of them.
//
// HTTP goes over the bridge's HTTP/2 server with instancebridge.ReportHeader
// set, so the bridge applies vmmd's per-request duties and reports them to
// vmmd; TCP and UDP are sessions. Requests carrying sealed edge secret
// headers are refused: only vmmd opens them (ADR-20261110210000), so callers
// keep those on vmmd. So are upgraded connections (raw), which hold an HTTP
// admission slot for their life that only vmmd counts, and public forwards
// to an instance with a public forward target, which vmmd carries over the
// host-IP path. Every refusal comes before RouteHeader, so the gateway
// sends the stream to vmmd instead.
package forwardd

import (
	"bufio"
	"context"
	"errors"
	"io"
	"log/slog"
	"net"
	"time"

	"github.com/prometheus/client_golang/prometheus"
	"google.golang.org/grpc"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/metadata"
	"google.golang.org/grpc/status"

	forwardpb "github.com/onebox-faas/faas/api/proto/onebox/faas/forward/v1"
	vmmdpb "github.com/onebox-faas/faas/api/proto/onebox/faas/vmmd/v1"
	"github.com/onebox-faas/faas/pkg/bridgeregistry"
	"github.com/onebox-faas/faas/pkg/forwardstream"
	"github.com/onebox-faas/faas/pkg/instancebridge"
	"github.com/onebox-faas/faas/pkg/wire"
)

// Server is the Forwarder service.
type Server struct {
	forwardpb.UnimplementedForwarderServer
	root    string
	log     *slog.Logger
	metrics *Metrics
	// peerUID reads a bridge socket's peer uid; tests replace it.
	peerUID     func(*net.UnixConn) (int, error)
	httpClients httpClients
}

// New serves the registry at root (bridgeregistry.Root in production).
func New(root string, log *slog.Logger, metrics *Metrics) *Server {
	if log == nil {
		log = slog.Default()
	}
	if metrics == nil {
		metrics = NewMetrics(nil)
	}
	return &Server{root: root, log: log, metrics: metrics, peerUID: func(c *net.UnixConn) (int, error) { return forwardstream.PeerUID(c) }}
}

// Metrics are forwardd's (connection-survival ADR §7).
type Metrics struct {
	streams        *prometheus.GaugeVec
	connectSeconds prometheus.Histogram
	connectFails   *prometheus.CounterVec
}

// Connect failure reasons, a closed set.
const (
	reasonNotFound    = "not_found"
	reasonRegistry    = "registry"
	reasonUnsupported = "unsupported"
	reasonFrozen      = "frozen"
	reasonRefused     = "refused"
	reasonBusy        = "busy"
	reasonClosing     = "closing"
)

// NewMetrics registers forwardd's metrics on reg (none when nil).
func NewMetrics(reg prometheus.Registerer) *Metrics {
	m := &Metrics{
		streams: prometheus.NewGaugeVec(prometheus.GaugeOpts{Name: "forwardd_streams_active",
			Help: "Forward streams open through forwardd, by kind (http, raw, tcp, udp)."}, []string{"kind"}),
		connectSeconds: prometheus.NewHistogram(prometheus.HistogramOpts{Name: "forwardd_bridge_connect_seconds",
			Help:    "Time from a stream's init to its bridge session being ready.",
			Buckets: []float64{0.0005, 0.001, 0.0025, 0.005, 0.01, 0.025, 0.05, 0.1, 0.25, 1, 5, 15}}),
		connectFails: prometheus.NewCounterVec(prometheus.CounterOpts{Name: "forwardd_bridge_connect_failures_total",
			Help: "Streams the bridge did not take, by reason (not_found, registry, unsupported, frozen, refused, busy, closing)."}, []string{"reason"}),
	}
	for _, kind := range []string{kindHTTP, instancebridge.KindRaw, instancebridge.KindTCP, instancebridge.KindUDP} {
		m.streams.WithLabelValues(kind)
	}
	for _, reason := range []string{reasonNotFound, reasonRegistry, reasonUnsupported, reasonFrozen, reasonRefused, reasonBusy, reasonClosing} {
		m.connectFails.WithLabelValues(reason)
	}
	if reg != nil {
		reg.MustRegister(m.streams, m.connectSeconds, m.connectFails)
	}
	return m
}

// resolve reads the registry entry for the instance's wake. No entry is
// NotFound, which the gateway handles as a stale target. A public forward
// to an instance with a public forward target is FailedPrecondition: vmmd
// carries it over the host-IP path.
func (s *Server) resolve(ctx context.Context, instance, wakeID string) (bridgeregistry.Entry, error) {
	entry, err := bridgeregistry.Resolve(s.root, instance, wakeID)
	if err == nil && entry.PublicTarget && !wire.IsPrivateForward(ctx) {
		s.metrics.connectFails.WithLabelValues(reasonUnsupported).Inc()
		return entry, status.Error(codes.FailedPrecondition, "public forwards to this instance go through vmmd")
	}
	if errors.Is(err, bridgeregistry.ErrNotFound) {
		s.metrics.connectFails.WithLabelValues(reasonNotFound).Inc()
		return entry, status.Errorf(codes.NotFound, "instance %q has no bridge for this wake", instance)
	}
	if err != nil {
		s.metrics.connectFails.WithLabelValues(reasonRegistry).Inc()
		s.log.Warn("forwardd: bridge registry", "instance", instance, "err", err)
		return entry, status.Errorf(codes.Unavailable, "bridge registry: %v", err)
	}
	return entry, nil
}

// open starts a kind session on the bridge the registry serves for the
// instance's wake.
func (s *Server) open(ctx context.Context, kind, instance, wakeID string, port uint32) (*forwardstream.Session, error) {
	start := time.Now()
	entry, err := s.resolve(ctx, instance, wakeID)
	if err != nil {
		return nil, err
	}
	if port == 0 {
		// Raw and HTTP default to the app port, the bridge's HTTP port.
		port = entry.HTTPPort
	}
	session, err := forwardstream.Dial(ctx, entry.Socket, s.verifyPeer(entry.BridgeUID), kind, port)
	if err != nil {
		reason := reasonRefused
		switch {
		case errors.Is(err, forwardstream.ErrSessionsUnsupported):
			reason = reasonUnsupported
			err = status.Error(codes.Unavailable, "instance bridge serves no sessions")
		case isFrozen(err):
			reason = reasonFrozen
		}
		s.metrics.connectFails.WithLabelValues(reason).Inc()
		return nil, err
	}
	s.metrics.connectSeconds.Observe(time.Since(start).Seconds())
	return session, nil
}

// verifyPeer accepts only the bridge uid the registry entry names (§6).
func (s *Server) verifyPeer(uid int) func(net.Conn) error {
	return func(conn net.Conn) error {
		unixConn, ok := conn.(*net.UnixConn)
		if !ok {
			return errors.New("bridge connection is not a unix socket")
		}
		got, err := s.peerUID(unixConn)
		if err != nil {
			return err
		}
		if got != uid {
			return status.Errorf(codes.Unavailable, "bridge socket peer uid %d, want %d", got, uid)
		}
		return nil
	}
}

// probeTimeout bounds probeBridge's connect to a local unix socket.
const probeTimeout = time.Second

// probeBridge connects to entry's bridge socket, checks its peer and closes
// the connection. A removed or closed socket refuses at once.
func (s *Server) probeBridge(ctx context.Context, entry bridgeregistry.Entry) error {
	ctx, cancel := context.WithTimeout(ctx, probeTimeout)
	defer cancel()
	var d net.Dialer
	conn, err := d.DialContext(ctx, "unix", entry.Socket)
	if err != nil {
		return err
	}
	defer func() { _ = conn.Close() }()
	return s.verifyPeer(entry.BridgeUID)(conn)
}

// RouteHeader is the response header forwardd sends once it has the
// instance's bridge, before any response frame. Until it arrives a refusal
// (NotFound, Unavailable, ...) leaves the gateway free to resend the init
// to vmmd, since no request byte past the init has left it
// (connection-survival ADR §1, slice 7). So a refusal is returned as a
// status, never after a response frame.
const RouteHeader = "faas-forward-route"

// accept sends RouteHeader: from here on the gateway keeps the stream on
// forwardd.
func accept(stream grpc.ServerStream) error {
	if err := stream.SendHeader(metadata.Pairs(RouteHeader, "forwardd")); err != nil {
		return status.Errorf(codes.Canceled, "send route header: %v", err)
	}
	return nil
}

func isFrozen(err error) bool {
	want := status.Convert(forwardstream.FrozenStatus())
	got, ok := status.FromError(err)
	return ok && got.Code() == want.Code() && got.Message() == want.Message()
}

// ForwardTCPStream carries one TCP connection to the guest's port.
func (s *Server) ForwardTCPStream(stream forwardstream.TCPStream) error {
	frame, err := stream.Recv()
	if err != nil {
		return status.Errorf(codes.InvalidArgument, "expected init frame: %v", err)
	}
	init := frame.GetInit()
	if init == nil || init.GetInstance() == "" || init.GetWakeId() == "" || init.GetPort() == 0 || init.GetPort() > 65535 {
		return status.Error(codes.InvalidArgument, "TCP init requires instance, wake_id and guest port 1..65535")
	}
	ctx := stream.Context()
	session, err := s.open(ctx, instancebridge.KindTCP, init.GetInstance(), init.GetWakeId(), init.GetPort())
	if err != nil {
		return err
	}
	defer session.Release()
	if err := accept(stream); err != nil {
		session.Kill()
		_ = session.Wait()
		return err
	}
	gauge := s.metrics.streams.WithLabelValues(instancebridge.KindTCP)
	gauge.Inc()
	defer gauge.Dec()
	if err := stream.Send(&vmmdpb.ForwardTCPResponse{
		Frame: &vmmdpb.ForwardTCPResponse_Init{Init: &vmmdpb.ForwardTCPResponseInit{}},
	}); err != nil {
		session.Kill()
		_ = session.Wait()
		return status.Errorf(codes.Canceled, "send TCP readiness: %v", err)
	}
	bodyErrCh, bodyWG := forwardstream.TCPBodyLoop(stream, session.Input(), init.GetMaxBytes())
	pumpErr := forwardstream.TCPPumpBody(stream, session, init.GetMaxBytes())
	bridgeErr := forwardstream.TCPFinish(session, bodyErrCh, bodyWG, ctx, session.Stderr, notStopped)
	if pumpErr != nil {
		return pumpErr
	}
	return bridgeErr
}

// ForwardUDPStream carries one admitted UDP peer to the guest's port.
func (s *Server) ForwardUDPStream(stream forwardstream.UDPStream) error {
	frame, err := stream.Recv()
	if err != nil {
		if stream.Context().Err() != nil {
			return status.FromContextError(stream.Context().Err()).Err()
		}
		if !errors.Is(err, io.EOF) {
			return err
		}
		return status.Error(codes.InvalidArgument, "expected UDP init frame before EOF")
	}
	init := frame.GetInit()
	if init == nil || init.GetInstance() == "" || init.GetWakeId() == "" || init.GetPort() == 0 || init.GetPort() > 65535 || init.GetMaxBytes() < 0 {
		return status.Error(codes.InvalidArgument, "UDP init requires instance, wake_id, guest port 1..65535 and nonnegative caps")
	}
	ctx, cancel := context.WithCancel(stream.Context())
	defer cancel()
	session, err := s.open(ctx, instancebridge.KindUDP, init.GetInstance(), init.GetWakeId(), init.GetPort())
	if err != nil {
		return err
	}
	defer func() { cancel(); session.Release(); _ = session.Wait() }()
	if err := accept(stream); err != nil {
		return err
	}
	gauge := s.metrics.streams.WithLabelValues(instancebridge.KindUDP)
	gauge.Inc()
	defer gauge.Dec()
	if err := stream.Send(&vmmdpb.ForwardUDPResponse{Frame: &vmmdpb.ForwardUDPResponse_Init{Init: &vmmdpb.ForwardUDPResponseInit{}}}); err != nil {
		return err
	}
	return forwardstream.UDPFrames(ctx, stream, session.Input(), session, init, notStopped)
}

// rawThroughForwardd is false until the bridges count raw sessions against
// the instance's HTTP cap; tests set it to exercise the raw path.
var rawThroughForwardd = false

// notStopped: forwardd has no teardown of its own. A closing gate ends the
// session with an end frame (§4), which the pumps see as the guest's end.
func notStopped(context.Context) bool { return false }

// ForwardRawStream carries one upgraded connection (a WebSocket): the
// request head and bytes in, the guest's response head and bytes out.
func (s *Server) ForwardRawStream(stream forwardstream.RawStream) error {
	frame, err := stream.Recv()
	if err != nil {
		return status.Errorf(codes.InvalidArgument, "expected init frame: %v", err)
	}
	init := frame.GetInit()
	if init == nil || init.GetInstance() == "" || init.GetWakeId() == "" {
		return status.Error(codes.InvalidArgument, "first frame must include instance and wake_id")
	}
	if len(init.GetEdgeSecretHeaders()) > 0 {
		return status.Error(codes.FailedPrecondition, "sealed edge secret headers are opened by vmmd; forward this stream through vmmd")
	}
	// An upgraded connection holds an HTTP admission slot for its life,
	// which only vmmd counts: the bridges cap and report HTTP exchanges,
	// not raw sessions.
	if !rawThroughForwardd {
		s.metrics.connectFails.WithLabelValues(reasonUnsupported).Inc()
		return status.Error(codes.FailedPrecondition, "upgraded connections are admitted by vmmd; forward this stream through vmmd")
	}
	ctx := stream.Context()
	session, err := s.open(ctx, instancebridge.KindRaw, init.GetInstance(), init.GetWakeId(), init.GetPort())
	if err != nil {
		return err
	}
	defer session.Release()
	if err := accept(stream); err != nil {
		session.Kill()
		_ = session.Wait()
		return err
	}
	gauge := s.metrics.streams.WithLabelValues(instancebridge.KindRaw)
	gauge.Inc()
	defer gauge.Dec()

	bodyErrCh, bodyWG := forwardstream.RawBodyLoop(stream, session.Input(), init.GetMaxRequestBytes())
	finish := func() error {
		return forwardstream.RawFinish(session, bodyErrCh, bodyWG, ctx, session.Stderr, notStopped)
	}
	head := bufio.NewReader(session)
	parsed, err := forwardstream.RawReadHead(head, session.Stderr())
	if err != nil {
		// init.error carries the failure on the wire, as vmmd sends it.
		sendErr := stream.Send(&vmmdpb.ForwardRawResponse{Frame: &vmmdpb.ForwardRawResponse_Init{
			Init: &vmmdpb.ForwardRawResponseInit{Status: 502, Error: err.Error()},
		}})
		_ = finish()
		if sendErr != nil {
			return status.Errorf(codes.Internal, "raw bridge head failed (%v) AND init send failed: %v", err, sendErr)
		}
		return err
	}
	if err := stream.Send(&vmmdpb.ForwardRawResponse{Frame: &vmmdpb.ForwardRawResponse_Init{
		Init: &vmmdpb.ForwardRawResponseInit{Status: parsed.Status, Headers: parsed.Headers},
	}}); err != nil {
		_ = finish()
		return status.Errorf(codes.Internal, "raw bridge init send: %v", err)
	}
	if err := forwardstream.RawPumpBody(stream, head, parsed.Body, init.GetMaxRequestBytes()); err != nil {
		_ = finish()
		return err
	}
	return finish()
}
