package forwardstream

import (
	"context"
	"errors"
	"io"
	"sync"
	"time"

	"google.golang.org/grpc"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"

	vmmdpb "github.com/onebox-faas/faas/api/proto/onebox/faas/vmmd/v1"
	"github.com/onebox-faas/faas/pkg/api"
)

// TCPStream is the server side of ForwardTCPStream.
type TCPStream = grpc.BidiStreamingServer[vmmdpb.ForwardTCPRequest, vmmdpb.ForwardTCPResponse]

func tcpMax(requested int64) int64 {
	if requested > 0 && requested < api.RawTCPStreamMaxBytes {
		return requested
	}
	return api.RawTCPStreamMaxBytes
}

// TCPBodyLoop copies the client's body frames to w until the client ends
// its side, then closes w. The error channel gets the loop's outcome.
func TCPBodyLoop(stream TCPStream, w io.WriteCloser, requestedMax int64) (chan error, *sync.WaitGroup) {
	maxBytes := tcpMax(requestedMax)
	errCh := make(chan error, 1)
	var wg sync.WaitGroup
	wg.Add(1)
	go func() {
		defer wg.Done()
		defer func() { _ = w.Close() }()
		var total int64
		for {
			frame, err := stream.Recv()
			if errors.Is(err, io.EOF) {
				errCh <- nil
				return
			}
			if err != nil {
				errCh <- err
				return
			}
			if frame == nil {
				errCh <- status.Error(codes.InvalidArgument, "TCP stream received an empty frame")
				return
			}
			if _, ok := frame.GetFrame().(*vmmdpb.ForwardTCPRequest_BodyChunk); !ok {
				errCh <- status.Error(codes.InvalidArgument, "TCP stream body frame expected")
				return
			}
			chunk := frame.GetBodyChunk()
			if len(chunk) == 0 {
				continue
			}
			total += int64(len(chunk))
			if total > maxBytes {
				errCh <- status.Errorf(codes.ResourceExhausted, "TCP stream request exceeded %d bytes", maxBytes)
				return
			}
			if _, err := w.Write(chunk); err != nil {
				errCh <- err
				return
			}
		}
	}()
	return errCh, &wg
}

// TCPPumpBody sends the guest's bytes from r to the client until EOF.
func TCPPumpBody(stream TCPStream, r io.Reader, requestedMax int64) error {
	maxBytes := tcpMax(requestedMax)
	buf := make([]byte, 32*1024)
	var total int64
	for {
		n, err := r.Read(buf)
		if n > 0 {
			total += int64(n)
			if total > maxBytes {
				return status.Errorf(codes.ResourceExhausted, "TCP stream response exceeded %d bytes", maxBytes)
			}
			if sendErr := stream.Send(&vmmdpb.ForwardTCPResponse{
				Frame: &vmmdpb.ForwardTCPResponse_BodyChunk{BodyChunk: append([]byte(nil), buf[:n]...)},
			}); sendErr != nil {
				return status.Errorf(codes.Canceled, "send TCP response: %v", sendErr)
			}
		}
		if errors.Is(err, io.EOF) {
			return nil
		}
		if err != nil {
			return status.Errorf(codes.Unavailable, "read TCP bridge: %v", err)
		}
	}
}

// TCPFinish waits for the bridge and the body loop and returns the stream's
// outcome. stopped reports that streamCtx ended because the instance was
// torn down.
func TCPFinish(run Waiter, bodyErrCh <-chan error, bodyWG *sync.WaitGroup, streamCtx context.Context, stderr func() string, stopped func(context.Context) bool) error {
	waitErr := run.Wait()
	if stopped(streamCtx) {
		return status.Error(codes.Unavailable, "TCP stream: instance stopped")
	}
	done := make(chan struct{})
	go func() { bodyWG.Wait(); close(done) }()
	var bodyErr error
	select {
	case <-done:
		bodyErr = <-bodyErrCh
	case <-streamCtx.Done():
		if stopped(streamCtx) {
			return status.Error(codes.Unavailable, "TCP stream: instance stopped")
		}
		bodyErr = status.Errorf(codes.Canceled, "TCP stream body: %v", streamCtx.Err())
	case <-time.After(2 * time.Second):
		bodyErr = errors.New("TCP stream body did not terminate")
	}
	if st, ok := status.FromError(bodyErr); ok && st.Code() == codes.ResourceExhausted {
		return bodyErr
	}
	if bodyErr != nil && !errors.Is(bodyErr, io.EOF) {
		return status.Errorf(codes.Unavailable, "TCP stream request: %v", bodyErr)
	}
	if waitErr != nil {
		return status.Errorf(codes.Unavailable, "TCP bridge exited: %v (stderr=%q)", waitErr, stderr())
	}
	return nil
}
