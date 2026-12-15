package gateway

// TCP forwarding is deliberately separate from the HTTP reverse proxy. A
// public Layer-4 listener has no request headers to parse and must preserve
// half-closes and arbitrary application bytes (for example an SSH or
// PostgreSQL startup packet).

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net"
	"sync/atomic"
	"time"

	vmmdpb "github.com/onebox-faas/faas/api/proto/onebox/faas/vmmd/v1"
	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/tcpmetrics"
	"github.com/onebox-faas/faas/pkg/wire"
	"google.golang.org/grpc"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"
)

// TCPForwarder connects one accepted public TCP socket to a guest listener
// through vmmd's protocol-neutral ForwardTCPStream RPC. The caller resolves
// the public endpoint to a Target before invoking ServeConn; this keeps the
// transport independent of the future tcpd listener and route store.
type TCPForwarder struct {
	Nodes NodeClientLookup
	// MaxBytes bounds each direction of a session. Zero uses the platform
	// default. A smaller value is useful for plan-specific admission.
	MaxBytes int64
	// IdleTimeout is the maximum quiet period for either direction of a TCP
	// session. Zero uses the platform default; activity in either direction
	// resets the timer.
	IdleTimeout time.Duration
	Metrics     *tcpmetrics.Metrics
}

// ErrTCPGuestUnreachable reports that ServeConnAwaitingDial could not reach
// the guest listener before reading a byte from the client. The connection
// is still open and unread, so the caller may try another replica.
var ErrTCPGuestUnreachable = errors.New("guest TCP listener unreachable")

// ServeConn forwards conn until either side closes or the stream fails. It
// returns a gRPC status for transport failures so tcpd can distinguish a
// missing compute node from a guest-side close in its metrics.
func (f TCPForwarder) ServeConn(ctx context.Context, conn net.Conn, target Target) error {
	return f.serveConn(ctx, conn, target, false)
}

// ServeConnAwaitingDial is ServeConn for callers that can retry another
// replica (ADR-576). It waits for vmmd to confirm the guest dial before it
// reads from conn. A failure up to that point returns an error wrapping
// ErrTCPGuestUnreachable and leaves conn open; every other outcome closes it.
// Client bytes simply wait in the socket buffer meanwhile: vmmd could not
// deliver them before the guest dial completes anyway.
func (f TCPForwarder) ServeConnAwaitingDial(ctx context.Context, conn net.Conn, target Target) error {
	return f.serveConn(ctx, conn, target, true)
}

func (f TCPForwarder) serveConn(ctx context.Context, conn net.Conn, target Target, awaitDial bool) error { //nolint:contextcheck // this transport boundary derives an activity-cancelled context before dialing or streaming.
	if f.Nodes == nil {
		return status.Error(codes.FailedPrecondition, "TCP forwarder has no node lookup")
	}
	if conn == nil {
		return status.Error(codes.InvalidArgument, "TCP forwarder received a nil connection")
	}
	if target.Port < 0 || target.Port > 65535 {
		return status.Error(codes.InvalidArgument, "guest TCP port must be 0 or between 1 and 65535")
	}
	// handBack keeps conn open for a retry after a pre-dial failure. It is
	// set before the deferred stop cancels idleCtx, so the closer goroutine
	// observes it.
	var handBack atomic.Bool
	defer func() {
		if !handBack.Load() {
			_ = conn.Close()
		}
	}()
	unreachable := func(format string, args ...any) error {
		if awaitDial {
			handBack.Store(true)
			return fmt.Errorf("%w: %s", ErrTCPGuestUnreachable, fmt.Sprintf(format, args...))
		}
		return status.Errorf(codes.Unavailable, format, args...)
	}

	idle := f.IdleTimeout
	if idle <= 0 {
		idle = api.StreamingIdleTimeoutDefault
	}
	idleSession := newIdleSession(ctx, idle)
	defer idleSession.stop()
	idleCtx := idleSession.ctx //nolint:contextcheck // the idle-session context inherits the caller and adds activity-based cancellation.
	go func() {
		<-idleCtx.Done()
		if !handBack.Load() {
			_ = conn.Close()
		}
	}()

	cli, closer, ok := f.Nodes.ClientFor(idleCtx, target.NodeID) //nolint:contextcheck // idleCtx is the caller context augmented with the session idle timer.
	if !ok || cli == nil {
		return unreachable("compute node %q is unavailable", target.NodeID)
	}
	if closer != nil {
		defer func() { _ = closer.Close() }()
	}

	streamCtx, cancel := context.WithCancel(idleCtx)
	defer cancel()
	stream, err := cli.ForwardTCPStream(wire.ForwardContext(withForwarddRoute(streamCtx, routingWake(target), false))) //nolint:contextcheck // retains idle cancellation and authenticated private-hop identity.
	if err != nil {
		return unreachable("open TCP forward stream: %v", err)
	}
	maxBytes := f.MaxBytes
	if maxBytes <= 0 || maxBytes > api.RawTCPStreamMaxBytes {
		maxBytes = api.RawTCPStreamMaxBytes
	}
	if err := stream.Send(&vmmdpb.ForwardTCPRequest{
		Frame: &vmmdpb.ForwardTCPRequest_Init{Init: &vmmdpb.ForwardTCPRequestInit{
			Instance: target.InstanceID,
			Port:     uint32(target.Port),
			MaxBytes: maxBytes,
			// forwardd resolves the instance's bridge by wake; vmmd ignores it.
			WakeId: routingWake(target),
		}},
	}); err != nil {
		return unreachable("send TCP forward init: %v", err)
	}
	if awaitDial {
		if err := awaitTCPGuestDial(stream); err != nil {
			// Keep vmmd's status as the cause: a frozen guest (ADR-1151) is
			// withdrawn and thawed, not quarantined.
			handBack.Store(true)
			return fmt.Errorf("%w: %w", ErrTCPGuestUnreachable, err)
		}
	}

	results := make(chan tcpDirectionResult, 2)
	go func() {
		bytes, err := tcpConnToStream(streamCtx, conn, stream, maxBytes, idleSession.touch)
		results <- tcpDirectionResult{side: tcpDirectionSend, bytes: bytes, err: err}
	}()
	go func() {
		bytes, err := tcpStreamToConn(conn, stream, maxBytes, idleSession.touch, !awaitDial)
		results <- tcpDirectionResult{side: tcpDirectionReceive, bytes: bytes, err: err}
	}()

	first := <-results
	var second tcpDirectionResult
	if first.side == tcpDirectionSend && isCleanTCPShutdown(first.err) {
		// Client half-close is not the end of a TCP session: the guest may
		// still be sending its final response. Keep receiving until vmmd
		// closes its half of the stream.
		second = <-results
	} else {
		// The guest closed first, or one direction failed. Close the public
		// socket to unblock the remaining copy goroutine.
		cancel()
		_ = conn.Close()
		second = <-results
	}
	cancel()
	_ = conn.Close()
	if f.Metrics != nil {
		for _, result := range []tcpDirectionResult{first, second} {
			direction := "guest_to_client"
			if result.side == tcpDirectionSend {
				direction = "client_to_guest"
			}
			f.Metrics.AddBytes(direction, result.bytes)
		}
		if idleSession.timedOut() {
			f.Metrics.ObserveIdleTimeout()
		}
	}
	if !isCleanTCPShutdown(first.err) {
		return first.err
	}
	if !isCleanTCPShutdown(second.err) {
		return second.err
	}
	return nil
}

const (
	tcpDirectionSend    = "send"
	tcpDirectionReceive = "receive"
)

type tcpDirectionResult struct {
	side  string
	bytes int64
	err   error
}

func tcpConnToStream(ctx context.Context, conn net.Conn, stream grpc.BidiStreamingClient[vmmdpb.ForwardTCPRequest, vmmdpb.ForwardTCPResponse], maxBytes int64, touch func()) (int64, error) {
	buf := make([]byte, 32*1024)
	var total int64
	for {
		n, err := conn.Read(buf)
		if n > 0 {
			if touch != nil {
				touch()
			}
			total += int64(n)
			if total > maxBytes {
				return total, status.Errorf(codes.ResourceExhausted, "TCP request exceeded %d bytes", maxBytes)
			}
			chunk := append([]byte(nil), buf[:n]...)
			if sendErr := stream.Send(&vmmdpb.ForwardTCPRequest{
				Frame: &vmmdpb.ForwardTCPRequest_BodyChunk{BodyChunk: chunk},
			}); sendErr != nil {
				return total, status.Errorf(codes.Unavailable, "send TCP request bytes: %v", sendErr)
			}
		}
		if errors.Is(err, io.EOF) {
			if closeErr := stream.CloseSend(); closeErr != nil {
				return total, status.Errorf(codes.Unavailable, "half-close TCP forward stream: %v", closeErr)
			}
			return total, nil
		}
		if err != nil {
			if ctx.Err() != nil {
				return total, ctx.Err()
			}
			return total, fmt.Errorf("read public TCP connection: %w", err)
		}
	}
}

// awaitTCPGuestDial reads vmmd's response init, which it sends once the
// guest listener is dialed (or failed to dial).
func awaitTCPGuestDial(stream grpc.BidiStreamingClient[vmmdpb.ForwardTCPRequest, vmmdpb.ForwardTCPResponse]) error {
	frame, err := stream.Recv()
	if err != nil {
		return fmt.Errorf("receive TCP forward init: %w", err)
	}
	init := frame.GetInit()
	if init == nil {
		return errors.New("TCP forward stream omitted response init")
	}
	if init.GetError() != "" {
		return fmt.Errorf("guest TCP listener unavailable: %s", init.GetError())
	}
	return nil
}

// tcpStreamToConn copies guest bytes to conn. expectInit is false when the
// caller already consumed the response init with awaitTCPGuestDial.
func tcpStreamToConn(conn net.Conn, stream grpc.BidiStreamingClient[vmmdpb.ForwardTCPRequest, vmmdpb.ForwardTCPResponse], maxBytes int64, touch func(), expectInit bool) (int64, error) {
	first := expectInit
	var total int64
	for {
		frame, err := stream.Recv()
		if errors.Is(err, io.EOF) {
			if first {
				return total, status.Error(codes.Internal, "TCP forward stream ended before response init")
			}
			return total, nil
		}
		if err != nil {
			return total, status.Errorf(codes.Unavailable, "receive TCP response bytes: %v", err)
		}
		if touch != nil {
			touch()
		}
		if first {
			first = false
			init := frame.GetInit()
			if init == nil {
				return total, status.Error(codes.Internal, "TCP forward stream omitted response init")
			}
			if init.GetError() != "" {
				return total, status.Errorf(codes.Unavailable, "guest TCP listener unavailable: %s", init.GetError())
			}
			continue
		}
		chunk := frame.GetBodyChunk()
		if len(chunk) == 0 {
			continue
		}
		total += int64(len(chunk))
		if total > maxBytes {
			return total, status.Errorf(codes.ResourceExhausted, "TCP response exceeded %d bytes", maxBytes)
		}
		if _, err := conn.Write(chunk); err != nil {
			return total, fmt.Errorf("write public TCP connection: %w", err)
		}
	}
}

func isCleanTCPShutdown(err error) bool {
	if err == nil || errors.Is(err, io.EOF) || errors.Is(err, context.Canceled) || errors.Is(err, net.ErrClosed) {
		return true
	}
	if st, ok := status.FromError(err); ok {
		return st.Code() == codes.Canceled
	}
	return false
}
