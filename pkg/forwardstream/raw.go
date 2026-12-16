package forwardstream

import (
	"bufio"
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"strconv"
	"strings"
	"sync"
	"syscall"

	"google.golang.org/grpc"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"

	vmmdpb "github.com/onebox-faas/faas/api/proto/onebox/faas/vmmd/v1"
	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/instancebridge"
)

// RawStream is the server side of ForwardRawStream.
type RawStream = grpc.BidiStreamingServer[vmmdpb.ForwardRawRequest, vmmdpb.ForwardRawResponse]

// ParsedResponse is a response head (and any body bytes read with it)
// parsed from a bridge's output.
type ParsedResponse struct {
	Status  int32
	Headers []*vmmdpb.Header
	Body    []byte
}

// GuestStoppedReadingBody reports a request-body write that failed because
// the guest stopped reading (it answered early), which is not an error: the
// loop never waits for the rest of the upload (prod 2026-11-23).
func GuestStoppedReadingBody(err error) bool {
	return errors.Is(err, io.ErrClosedPipe) || errors.Is(err, syscall.EPIPE) || errors.Is(err, os.ErrClosed)
}

// BridgeFailed reports a bridge that ended in failure: a process's nonzero
// exit or a session's failed end.
func BridgeFailed(err error) bool {
	var exitErr *exec.ExitError
	var sessionErr *instancebridge.SessionError
	return errors.As(err, &exitErr) || errors.As(err, &sessionErr)
}

// RawBodyLoop copies the client's request bytes to w until the client half
// closes, capped at api.RawStreamMaxRequestBytes (or the caller's lower cap).
func RawBodyLoop(stream RawStream, w io.WriteCloser, maxRequestBytes int64) (chan error, *sync.WaitGroup) {
	maxBody := api.RawStreamMaxRequestBytes
	if maxRequestBytes > 0 && maxRequestBytes < maxBody {
		maxBody = maxRequestBytes
	}
	bodyErrCh := make(chan error, 1)
	var wg sync.WaitGroup
	wg.Add(1)
	go func() {
		defer wg.Done()
		defer func() { _ = w.Close() }()
		var written int64
		for {
			f, err := stream.Recv()
			if errors.Is(err, io.EOF) {
				bodyErrCh <- nil
				return
			}
			if err != nil {
				bodyErrCh <- err
				return
			}
			chunk := f.GetBodyChunk()
			if len(chunk) == 0 {
				continue
			}
			if written+int64(len(chunk)) > maxBody {
				bodyErrCh <- status.Errorf(codes.ResourceExhausted,
					"raw bridge request body exceeded %d bytes", maxBody)
				return
			}
			if _, err := w.Write(chunk); err != nil {
				bodyErrCh <- err
				return
			}
			written += int64(len(chunk))
		}
	}()
	return bodyErrCh, &wg
}

// RawReadHead reads and parses the guest's response head. The caller sends
// the init frame (with Error on failure) and drains the body loop.
func RawReadHead(r *bufio.Reader, stderr string) (*ParsedResponse, error) {
	head, err := ReadUntilBlankLine(r)
	if err != nil {
		return nil, status.Errorf(codes.Unavailable, "raw bridge head read: %v (stderr=%q)", err, stderr)
	}
	// The splitter consumes the blank line and returns the preceding LF.
	// Restore that separator for the parser; body bytes stay on r unchanged.
	parsed, err := ParseBridgeOutput(append(head, '\n'))
	if err != nil {
		return nil, status.Errorf(codes.Internal, "raw bridge head parse: %v", err)
	}
	return parsed, nil
}

// RawPumpBody streams the guest's response bytes to the client, starting
// with the bytes read with the head, capped at api.RawStreamMaxResponseBytes
// (clamped down by maxResponseBytes, never up): ResourceExhausted past it.
func RawPumpBody(stream RawStream, r *bufio.Reader, initialBody []byte, maxResponseBytes int64) error {
	const respChunkSize = 8 * 1024
	maxBody := int64(api.RawStreamMaxResponseBytes)
	if maxResponseBytes > 0 && maxResponseBytes < maxBody {
		maxBody = maxResponseBytes
	}
	if len(initialBody) > 0 {
		if int64(len(initialBody)) > maxBody {
			return status.Errorf(codes.ResourceExhausted,
				"raw bridge response cap exceeded: %d > %d", len(initialBody), maxBody)
		}
		if err := stream.Send(&vmmdpb.ForwardRawResponse{
			Frame: &vmmdpb.ForwardRawResponse_BodyChunk{
				BodyChunk: append([]byte(nil), initialBody...),
			},
		}); err != nil {
			return status.Errorf(codes.Internal, "raw bridge body send: %v", err)
		}
	}
	buf := make([]byte, respChunkSize)
	var totalRx int64
	for {
		n, rerr := r.Read(buf)
		if n > 0 {
			totalRx += int64(n)
			if totalRx > maxBody {
				return status.Errorf(codes.ResourceExhausted,
					"raw bridge response cap exceeded: >%d bytes (initial + body)", maxBody)
			}
			if err := stream.Send(&vmmdpb.ForwardRawResponse{
				Frame: &vmmdpb.ForwardRawResponse_BodyChunk{
					BodyChunk: append([]byte(nil), buf[:n]...),
				},
			}); err != nil {
				return status.Errorf(codes.Internal, "raw bridge body send: %v", err)
			}
		}
		if errors.Is(rerr, io.EOF) {
			return nil
		}
		if rerr != nil {
			return status.Errorf(codes.Internal, "raw bridge body read: %v", rerr)
		}
	}
}

// RawFinish waits for the bridge and for the body goroutine to exit (not
// just a probe of its channel, which could read nil while it is still
// blocked and report a truncated response as OK), then maps the result to a
// gRPC error. stopped reports a context ended by instance teardown.
func RawFinish(run Waiter, bodyErrCh <-chan error, bodyWG *sync.WaitGroup, streamCtx context.Context, stderr func() string, stopped func(context.Context) bool) error {
	waitErr := run.Wait()
	if stopped(streamCtx) {
		return status.Error(codes.Unavailable, "raw bridge: instance stopped")
	}
	var bodyErr error
	doneCh := make(chan struct{})
	go func() { bodyWG.Wait(); close(doneCh) }()
	select {
	case <-doneCh:
		select {
		case bodyErr = <-bodyErrCh:
		default:
		}
	case <-streamCtx.Done():
		if stopped(streamCtx) {
			return status.Error(codes.Unavailable, "raw bridge: instance stopped")
		}
		// The client went away: Canceled tells the gateway the response
		// was truncated. The goroutine exits with the stream.
		bodyErr = status.Errorf(codes.Canceled, "raw bridge body: client disconnected before request body complete: %v", streamCtx.Err())
	}
	if bodyErr != nil {
		if st, ok := status.FromError(bodyErr); ok && (st.Code() == codes.ResourceExhausted || st.Code() == codes.Canceled) {
			return bodyErr
		}
		if BridgeFailed(waitErr) || BridgeFailed(bodyErr) {
			return status.Errorf(codes.Internal, "raw bridge body: %v wait=%v (stderr=%q)", bodyErr, waitErr, stderr())
		}
	}
	if BridgeFailed(waitErr) {
		return status.Errorf(codes.Internal, "raw bridge exited: %v (stderr=%q)", waitErr, stderr())
	}
	return nil
}

// ReadUntilBlankLine reads a response head up to its blank line, keeping
// each line's LF and dropping the terminator; body bytes read with it stay
// on r. A head over 64 KiB is refused, so a guest that never ends its head
// cannot exhaust memory. A head cut short returns its bytes and io.EOF.
func ReadUntilBlankLine(r *bufio.Reader) ([]byte, error) {
	const headCap = 64 * 1024
	var out []byte
	for {
		// ReadSlice returns at most a buffer's worth, so one endless line
		// is refused at the cap instead of being read whole first.
		lineStart := len(out) == 0 || out[len(out)-1] == '\n'
		frag, err := r.ReadSlice('\n')
		if lineStart && len(frag) == 1 && frag[0] == '\n' {
			return out, nil
		}
		if len(out)+len(frag) > headCap {
			return nil, fmt.Errorf("bridge head exceeds %d bytes", headCap)
		}
		out = append(out, frag...)
		if errors.Is(err, bufio.ErrBufferFull) {
			continue
		}
		if errors.Is(err, io.EOF) {
			return out, io.EOF
		}
		if err != nil {
			return out, err
		}
	}
}

// ParseBridgeOutput splits "<status>\n<header lines>\n\n<body bytes>" into
// a status, headers and the body bytes, which stay binary-safe.
func ParseBridgeOutput(raw []byte) (*ParsedResponse, error) {
	sep := []byte("\n\n")
	idx := bytes.Index(raw, sep)
	if idx < 0 {
		return nil, fmt.Errorf("bridge: malformed output (no header terminator)")
	}
	head, body := raw[:idx], raw[idx+len(sep):]

	lines := bytes.Split(head, []byte("\n"))
	if len(lines) == 0 {
		return nil, fmt.Errorf("bridge: empty status line")
	}
	statusLine := strings.TrimSpace(string(lines[0]))
	// "HTTP/1.1 200 OK" — take the middle token.
	parts := strings.SplitN(statusLine, " ", 3)
	if len(parts) < 2 {
		return nil, fmt.Errorf("bridge: bad status line %q", statusLine)
	}
	code, err := strconv.Atoi(parts[1])
	if err != nil {
		return nil, fmt.Errorf("bridge: bad status code %q", parts[1])
	}
	// Bound check before the int32 cast: a synthetic "HTTP/1.1 9999" would
	// otherwise wrap and look like an Unavailable at the gateway.
	if code < 100 || code > 599 {
		return nil, fmt.Errorf("bridge: out-of-range status code %d", code)
	}

	resp := &ParsedResponse{
		Status: int32(code), //nolint:gosec // Bounded above to a valid HTTP status range.
		Body:   body,
	}
	for _, h := range lines[1:] {
		h := string(h)
		if h == "" {
			continue
		}
		colon := strings.IndexByte(h, ':')
		if colon < 0 {
			continue
		}
		name := strings.TrimSpace(h[:colon])
		value := strings.TrimSpace(h[colon+1:])
		if name == "" {
			continue
		}
		resp.Headers = append(resp.Headers, &vmmdpb.Header{Name: name, Value: value})
	}
	return resp, nil
}
