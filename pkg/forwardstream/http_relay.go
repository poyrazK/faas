package forwardstream

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net/http"
	"strings"

	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"

	vmmdpb "github.com/onebox-faas/faas/api/proto/onebox/faas/vmmd/v1"
	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/bridgecompletion"
	"github.com/onebox-faas/faas/pkg/grpcerr"
)

// HTTPMaxBodyBytes caps a streamed request body (ADR-047), the Hobby/Pro/
// Scale 100 MB cap of pkg/api.MaxResponseBodyBytes; HTTPUnstreamedMaxBodyBytes
// caps an init frame without stream set.
const (
	HTTPMaxBodyBytes           = 100 * 1024 * 1024
	HTTPUnstreamedMaxBodyBytes = 25 * 1024 * 1024
)

// InstanceBusy refuses a request the instance has no capacity for before it
// reaches the guest: 429 concurrency_throttled. A zero limit leaves the
// limit out of the problem.
func InstanceBusy(limit, observed int) error {
	p := api.NewProblem(http.StatusTooManyRequests, api.CodeConcurrencyThrottled,
		"App busy", "The instance has no free request capacity.")
	if limit > 0 {
		p = p.WithLimit(int64(limit), int64(observed))
	}
	p.DocsURL = "https://gregale.dev/docs/plans#what-each-limit-means"
	return grpcerr.ToStatus(p)
}

// AwaitBridgeCompletion waits, at most api.TrafficBridgeCompletionTimeout,
// for the bridge handler of exchange to return.
func AwaitBridgeCompletion(ctx context.Context, client *http.Client, exchange string) error {
	ctx, cancel := context.WithTimeout(ctx, api.TrafficBridgeCompletionTimeout)
	defer cancel()
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, "http://unix/", nil)
	if err != nil {
		return fmt.Errorf("build completion request: %w", err)
	}
	req.Header.Set(bridgecompletion.WaitHeader, exchange)
	resp, err := client.Do(req)
	if err != nil {
		return fmt.Errorf("wait for completion: %w", err)
	}
	defer func() { _ = resp.Body.Close() }()
	if resp.StatusCode != http.StatusNoContent {
		return fmt.Errorf("bridge completion status %d", resp.StatusCode)
	}
	return nil
}

// HTTPRequestReceiver is the request half of a ForwardHTTPStream.
type HTTPRequestReceiver interface {
	Recv() (*vmmdpb.ForwardHTTPStreamRequest, error)
}

// HTTPBodyLoop copies the stream's body chunks into pw, at most maxBody
// bytes, and closes pw at the end. The channel reports nil at the body's end
// or when the guest stopped reading it.
func HTTPBodyLoop(stream HTTPRequestReceiver, pw *io.PipeWriter, maxBody int64) <-chan error {
	errCh := make(chan error, 1)
	go func() {
		var written int64
		defer func() { _ = pw.Close() }()
		for {
			f, err := stream.Recv()
			if errors.Is(err, io.EOF) {
				errCh <- nil
				return
			}
			if err != nil {
				errCh <- err
				return
			}
			chunk := f.GetBodyChunk()
			if len(chunk) == 0 {
				continue
			}
			written += int64(len(chunk))
			if written > maxBody {
				errCh <- status.Errorf(codes.InvalidArgument, "streaming body exceeds %d bytes", maxBody)
				return
			}
			if _, err := pw.Write(chunk); err != nil {
				if GuestStoppedReadingBody(err) {
					errCh <- nil
					return
				}
				errCh <- err
				return
			}
		}
	}()
	return errCh
}

// privateResponseHeader reports the bridge's own response headers, which
// never reach the client.
func privateResponseHeader(name string) bool {
	for _, h := range []string{BridgeFramingHeader, BridgeGateHeader, bridgecompletion.RetainedHeader,
		bridgecompletion.RefusedHeader, bridgecompletion.GuestErrorHeader, "Transfer-Encoding"} {
		if strings.EqualFold(name, h) {
			return true
		}
	}
	return false
}

// RelayHTTPResponse sends resp to the client: the init frame with the
// guest's headers and declared trailers, the body, and once both the body
// and bodyErr are done the trailers' values. bodyErr is the request body's
// outcome; it is waited for before the trailers.
func RelayHTTPResponse(stream ResponseSender, resp *http.Response, bodyErr <-chan error) (requestErr, responseErr error) {
	headers := make([]*vmmdpb.Header, 0, len(resp.Header))
	for k, vs := range resp.Header {
		if privateResponseHeader(k) {
			continue
		}
		// One Header per value: the proto's Header.Value is single-valued.
		for _, v := range vs {
			headers = append(headers, &vmmdpb.Header{Name: k, Value: v})
		}
	}
	// ADR-126 / G19: an H1 guest's declared trailers arrive in resp.Trailer
	// at body EOF; their names go out now, their values after the body.
	declared := make([]*vmmdpb.Header, 0, len(resp.Trailer))
	for k := range resp.Trailer {
		declared = append(declared, &vmmdpb.Header{Name: k})
	}
	if err := stream.Send(&vmmdpb.ForwardHTTPStreamResponse{
		Frame: &vmmdpb.ForwardHTTPStreamResponse_Init{Init: &vmmdpb.ForwardHTTPResponseInit{
			Status: int32(resp.StatusCode), Headers: headers, Trailers: declared,
		}},
	}); err != nil {
		return nil, status.Errorf(codes.Internal, "send init: %v", err)
	}
	streamErrCh := make(chan error, 1)
	go func() { streamErrCh <- SendResponseBody(stream, resp.Body) }()
	requestErr = <-bodyErr
	responseErr = <-streamErrCh
	if responseErr == nil && len(resp.Trailer) > 0 {
		trailers := make([]*vmmdpb.Header, 0, len(resp.Trailer))
		for k, vs := range resp.Trailer {
			for _, v := range vs {
				trailers = append(trailers, &vmmdpb.Header{Name: k, Value: v})
			}
		}
		if err := stream.Send(&vmmdpb.ForwardHTTPStreamResponse{
			Frame: &vmmdpb.ForwardHTTPStreamResponse_Init{Init: &vmmdpb.ForwardHTTPResponseInit{Trailers: trailers}},
		}); err != nil {
			responseErr = status.Errorf(codes.Internal, "send response trailers: %v", err)
		}
	}
	return requestErr, responseErr
}
