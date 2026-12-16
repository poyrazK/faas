package vmmdgrpc

import (
	"context"
	"errors"
	"io"
	"time"

	vmmdpb "github.com/onebox-faas/faas/api/proto/onebox/faas/vmmd/v1"
	"github.com/onebox-faas/faas/pkg/forwardstream"
	"github.com/onebox-faas/faas/pkg/instancebridge"
	"google.golang.org/grpc"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"
)

// ForwardUDPStream serves one admitted peer. Listener ownership is validated
// by the edge; vmmd resolves only the live instance namespace and guest socket.
func (s *Server) ForwardUDPStream(stream grpc.BidiStreamingServer[vmmdpb.ForwardUDPRequest, vmmdpb.ForwardUDPResponse]) (retErr error) {
	start := time.Now()
	defer func() { s.ops.Observe("ForwardUDPStream", time.Since(start), retErr) }()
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
	if init == nil || init.Instance == "" || init.Port == 0 || init.Port > 65535 || init.MaxBytes < 0 {
		return status.Error(codes.InvalidArgument, "UDP init requires instance, guest port 1..65535 and nonnegative caps")
	}
	// Register before checking liveness so teardown cannot miss an admitted
	// stream. The derived context also interrupts a blocked duplex pump.
	ctx, release := s.forwardSessions.track(stream.Context(), init.Instance)
	defer release()
	netnsName, ok := s.vmm.NetnsFor(init.Instance)
	if !ok {
		return status.Error(codes.NotFound, "UDP instance not live")
	}
	pid, ok := s.vmm.InstancePID(init.Instance)
	if !ok || pid <= 0 {
		return status.Error(codes.NotFound, "UDP instance has no live namespace")
	}
	s.beginActivity(init.Instance)
	defer s.endActivity(init.Instance)
	if err := s.prepareGuest(ctx, init.Instance); err != nil {
		return err
	}
	ctx, cancel := context.WithCancel(ctx)
	defer cancel()
	ctx, err = s.publicForwardContext(ctx, init.Instance)
	if err != nil {
		return err
	}
	bridgeID, err := s.forwardBridgeIdentity(ctx, init.Instance)
	if err != nil {
		return err
	}
	conn, err := s.openBridgeConn(ctx, instancebridge.KindUDP, init.Instance, netnsName, bridgeID, pid, init.Port)
	if err != nil {
		return err
	}
	defer func() { cancel(); conn.close(); conn.kill(); _ = conn.run.Wait() }()
	if err := stream.Send(&vmmdpb.ForwardUDPResponse{Frame: &vmmdpb.ForwardUDPResponse_Init{Init: &vmmdpb.ForwardUDPResponseInit{}}}); err != nil {
		return err
	}
	return udpBridgeFramesContext(ctx, stream, conn.input, conn.output, init)
}

// udpBridgeFramesContext is pkg/forwardstream's UDP pump, which forwardd
// shares.
func udpBridgeFramesContext(ctx context.Context, stream forwardstream.UDPStream, input io.Writer, output io.Reader, init *vmmdpb.ForwardUDPRequestInit) error {
	return forwardstream.UDPFrames(ctx, stream, input, output, init, instanceStopped)
}
