package forwardstream

import (
	"context"
	"errors"
	"io"

	"google.golang.org/grpc"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"

	vmmdpb "github.com/onebox-faas/faas/api/proto/onebox/faas/vmmd/v1"
	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/udpwire"
)

// UDPStream is the server side of ForwardUDPStream.
type UDPStream = grpc.BidiStreamingServer[vmmdpb.ForwardUDPRequest, vmmdpb.ForwardUDPResponse]

// UDPFrames moves datagrams both ways until either direction ends or ctx
// does. Either direction must be able to end it even if the other is blocked
// in gRPC flow control: returning cancels the server stream through gRPC,
// and joining its Send/Recv goroutines first would deadlock. stopped reports
// that ctx ended because the instance was torn down.
func UDPFrames(ctx context.Context, stream UDPStream, input io.Writer, output io.Reader, init *vmmdpb.ForwardUDPRequestInit, stopped func(context.Context) bool) (retErr error) {
	defer func() {
		if stopped(ctx) {
			retErr = status.Error(codes.Unavailable, "UDP stream: instance stopped")
		}
	}()
	requests := make(chan error, 1)
	responses := make(chan error, 1)
	go func() { requests <- UDPRequestFrames(stream, input, NewUDPBudget(init)) }()
	go func() { responses <- UDPResponseFrames(stream, output, NewUDPBudget(init)) }()
	select {
	case err := <-requests:
		return err
	case err := <-responses:
		return err
	case <-ctx.Done():
		return status.FromContextError(ctx.Err()).Err()
	}
}

// UDPBudget is one direction's datagram and byte allowance.
type UDPBudget struct {
	Bytes     int64
	Datagrams uint64
}

// NewUDPBudget is the platform cap, lowered by the caller's init.
func NewUDPBudget(init *vmmdpb.ForwardUDPRequestInit) *UDPBudget {
	b := &UDPBudget{Bytes: api.UDPStreamMaxBytes, Datagrams: api.UDPStreamMaxDatagrams}
	if init.MaxBytes > 0 && init.MaxBytes < b.Bytes {
		b.Bytes = init.MaxBytes
	}
	if init.MaxDatagrams > 0 && init.MaxDatagrams < b.Datagrams {
		b.Datagrams = init.MaxDatagrams
	}
	return b
}

// Consume spends one datagram of payload's size.
func (b *UDPBudget) Consume(payload []byte) error {
	if len(payload) > api.UDPDatagramMaxBytes {
		return status.Error(codes.InvalidArgument, "UDP datagram exceeds guest payload limit")
	}
	if b.Datagrams == 0 || int64(len(payload)) > b.Bytes {
		return status.Error(codes.ResourceExhausted, "UDP peer session budget exhausted")
	}
	b.Datagrams--
	b.Bytes -= int64(len(payload))
	return nil
}

// UDPRequestFrames writes the client's datagrams to output.
func UDPRequestFrames(stream UDPStream, output io.Writer, budget *UDPBudget) error {
	for {
		frame, err := stream.Recv()
		if errors.Is(err, io.EOF) {
			return nil
		}
		if err != nil {
			return err
		}
		datagram, ok := frame.GetFrame().(*vmmdpb.ForwardUDPRequest_Datagram)
		if !ok || datagram == nil {
			return status.Error(codes.InvalidArgument, "UDP datagram frame expected")
		}
		if err := budget.Consume(datagram.Datagram); err != nil {
			return err
		}
		if err := udpwire.Write(output, datagram.Datagram); err != nil {
			return err
		}
	}
}

// UDPResponseFrames sends the guest's datagrams from input to the client.
func UDPResponseFrames(stream UDPStream, input io.Reader, budget *UDPBudget) error {
	for {
		payload, err := udpwire.Read(input)
		if errors.Is(err, io.EOF) {
			return nil
		}
		if err != nil {
			return err
		}
		if err := budget.Consume(payload); err != nil {
			return err
		}
		if err := stream.Send(&vmmdpb.ForwardUDPResponse{Frame: &vmmdpb.ForwardUDPResponse_Datagram{Datagram: payload}}); err != nil {
			return err
		}
	}
}
