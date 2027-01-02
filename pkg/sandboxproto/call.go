package sandboxproto

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"sync"
)

// Frame is one frame the host sent after its request.
type Frame struct {
	Type uint32
	Body []byte
}

// Handler runs one validated operation in the guest and returns its result,
// which Serve writes as the result frame. An error that is a *GuestError is
// written as its error frame; any other error as CodeInternal.
type Handler func(ctx context.Context, req Request, call *Call) (any, error)

// Call is the guest's side of one operation: the streams it writes and the
// frames the host sends while it runs.
type Call struct {
	conn    callConn
	ctx     context.Context
	inbound chan Frame
}

// callConn is what a Call runs over: one connection, or a resumable Link.
type callConn interface {
	FrameConn
	WriteJSON(ctx context.Context, frameType uint32, v any) error
}

// Serve reads one request from conn, runs handler and answers it. It closes
// conn when it returns.
func Serve(ctx context.Context, conn net.Conn, handler Handler) error {
	return ServeCalls(ctx, conn, nil, handler)
}

// ServeCalls is Serve for a guest that keeps resumable calls: a request with
// a call_id runs over as many connections as its caller needs, and
// call_resume hands conn to the call it names. nil calls keeps none.
func ServeCalls(ctx context.Context, conn net.Conn, calls *Calls, handler Handler) error {
	if handler == nil {
		return errors.New("sandbox protocol: nil handler")
	}
	c := NewConn(conn)
	defer func() { _ = c.Close() }()
	stop := context.AfterFunc(ctx, func() { _ = c.Close() })
	defer stop()
	frameType, body, err := c.Read(ctx)
	if err != nil {
		return err
	}
	if frameType != FrameRequest {
		_ = c.WriteJSON(ctx, FrameError, ErrorFrame{Code: CodeInvalidRequest, Message: "the first frame must be a request"})
		return fmt.Errorf("%w: type %d before the request", ErrUnexpectedFrame, frameType)
	}
	var req Request
	if err := DecodeStrict(body, &req); err != nil {
		_ = c.WriteJSON(ctx, FrameError, ErrorFrame{Code: CodeInvalidRequest, Message: "the request is not valid JSON"})
		return fmt.Errorf("%w: %w", ErrInvalidRequest, err)
	}
	if err := req.Validate(); err != nil {
		_ = c.WriteJSON(ctx, FrameError, ErrorFrame{Code: CodeInvalidRequest, Message: err.Error()})
		return err
	}
	if calls == nil && (req.CallID != "" || req.Op == OpCallResume) {
		return c.WriteJSON(ctx, FrameError, ErrorFrame{Code: CodeInvalidRequest, Message: "this guest keeps no resumable calls"})
	}
	if req.Op == OpCallResume {
		return serveResume(ctx, calls, req, c, stop)
	}
	if calls != nil && calls.Admit != nil {
		release, err := calls.Admit()
		if err != nil {
			return writeError(ctx, c, err)
		}
		defer release()
	}
	if req.CallID == "" {
		return run(ctx, req, c, handler)
	}
	link, err := calls.open(ctx, req.CallID, c)
	if link == nil {
		return writeError(ctx, c, err)
	}
	defer calls.forget(req.CallID)
	defer func() { _ = link.Close() }()
	if err == nil {
		err = run(ctx, req, link, handler)
		link.Drain(ctx)
	}
	return err
}

// serveResume hands c to the call req continues and waits until that
// connection, or the call, ends.
func serveResume(ctx context.Context, calls *Calls, req Request, c *Conn, stop func() bool) error {
	owned := &ownedConn{Conn: c, closed: make(chan struct{})}
	if err := calls.resume(ctx, req, owned); err != nil {
		return writeError(ctx, c, err)
	}
	_ = stop()
	select {
	case <-owned.closed:
	case <-ctx.Done():
	}
	return nil
}

// ownedConn tells when its new owner closed it.
type ownedConn struct {
	*Conn
	once   sync.Once
	closed chan struct{}
}

func (o *ownedConn) Close() error {
	err := o.Conn.Close()
	o.once.Do(func() { close(o.closed) })
	return err
}

// run runs handler over conn and writes its answer.
func run(ctx context.Context, req Request, c callConn, handler Handler) error {
	call := &Call{conn: c, ctx: ctx, inbound: make(chan Frame, 16)}
	go call.readInbound()
	result, err := handler(ctx, req, call)
	if err != nil {
		return writeError(ctx, c, err)
	}
	return c.WriteJSON(ctx, FrameResult, result)
}

// writeError answers err as its error frame.
func writeError(ctx context.Context, c callConn, err error) error {
	var ge *GuestError
	if !errors.As(err, &ge) {
		ge = &GuestError{Code: CodeInternal}
	}
	return c.WriteJSON(ctx, FrameError, ErrorFrame{Code: ge.Code, Message: ge.Message})
}

// readInbound queues the host's frames until the connection closes.
func (c *Call) readInbound() {
	defer close(c.inbound)
	for {
		frameType, body, err := c.conn.Read(c.ctx)
		if err != nil {
			return
		}
		select {
		case c.inbound <- Frame{Type: frameType, Body: body}:
		case <-c.ctx.Done():
			return
		}
	}
}

// Inbound delivers the frames the host sends after its request; it closes
// when the host closes the connection.
func (c *Call) Inbound() <-chan Frame { return c.inbound }

// Stdout, Stderr and Data write chunked stream frames.
func (c *Call) Stdout() io.Writer { return &frameStream{c: c, frameType: FrameStdout} }
func (c *Call) Stderr() io.Writer { return &frameStream{c: c, frameType: FrameStderr} }
func (c *Call) Data() io.Writer   { return &frameStream{c: c, frameType: FrameData} }

// ReadUpload copies the host's data frames to w until the data-end frame.
// More than max bytes is CodeTooLarge; a connection that closes first, or
// any other frame, ends the upload with an error.
func (c *Call) ReadUpload(w io.Writer, max int64) (int64, error) {
	var n int64
	for f := range c.inbound {
		switch f.Type {
		case FrameData:
			if n += int64(len(f.Body)); n > max {
				return n, &GuestError{Code: CodeTooLarge, Message: fmt.Sprintf("the upload is over %d bytes", max)}
			}
			if _, err := w.Write(f.Body); err != nil {
				return n, err
			}
		case FrameDataEnd:
			return n, nil
		default:
			return n, &GuestError{Code: CodeInvalidRequest, Message: fmt.Sprintf("frame type %d during an upload", f.Type)}
		}
	}
	return n, &GuestError{Code: CodeInvalidRequest, Message: "the upload ended without a data-end frame"}
}

type frameStream struct {
	c         *Call
	frameType uint32
}

func (s *frameStream) Write(p []byte) (int, error) {
	for sent := 0; sent < len(p); {
		end := min(sent+ChunkBytes, len(p))
		if err := s.c.conn.Write(s.c.ctx, s.frameType, p[sent:end]); err != nil {
			return sent, err
		}
		sent = end
	}
	return len(p), nil
}

// Client is the host's side of one operation.
type Client struct {
	conn *Conn
	// download is set for an operation whose answer is one byte stream, which
	// Wait then holds to maxBytes (0: no limit) and to the result's count.
	download bool
	maxBytes int64
}

// Start sends req on conn.
func Start(ctx context.Context, conn net.Conn, req Request) (*Client, error) {
	if err := req.Validate(); err != nil {
		return nil, err
	}
	// A fetch's max_bytes bounds the files, not the stream that carries them,
	// so only these two are held to it.
	download := req.Op == OpFileRead || req.Op == OpArchiveCreate
	c := &Client{conn: NewConn(conn), download: download, maxBytes: req.MaxBytes}
	if err := c.conn.WriteJSON(ctx, FrameRequest, req); err != nil {
		return nil, fmt.Errorf("send request: %w", err)
	}
	return c, nil
}

// Send writes one frame while the operation runs: stdin, a resize, a kill.
func (c *Client) Send(ctx context.Context, frameType uint32, body []byte) error {
	return c.conn.Write(ctx, frameType, body)
}

// Upload streams r as data frames and ends them.
func (c *Client) Upload(ctx context.Context, r io.Reader) error {
	buf := make([]byte, ChunkBytes)
	for {
		n, err := r.Read(buf)
		if n > 0 {
			if werr := c.conn.Write(ctx, FrameData, buf[:n]); werr != nil {
				return werr
			}
		}
		if errors.Is(err, io.EOF) {
			return c.conn.Write(ctx, FrameDataEnd, nil)
		}
		if err != nil {
			return err
		}
	}
}

// Wait reads until the result, handing each stream, data and event frame to
// onFrame, and returns the result's JSON. An error frame is a *GuestError.
//
// The guest is not trusted to keep the request's limit: a file read or an
// archive that streams past max_bytes is CodeTooLarge before the excess
// reaches onFrame, and one whose result miscounts the stream fails.
func (c *Client) Wait(ctx context.Context, onFrame func(frameType uint32, body []byte) error) (json.RawMessage, error) {
	var received int64
	for {
		frameType, body, err := c.conn.Read(ctx)
		if err != nil {
			return nil, err
		}
		if c.download {
			if err := c.checkDownload(frameType, body, &received); err != nil {
				return nil, err
			}
		}
		switch frameType {
		case FrameStdout, FrameStderr, FrameData, FrameEvent:
			if onFrame != nil {
				if err := onFrame(frameType, body); err != nil {
					return nil, err
				}
			}
		case FrameResult:
			return body, nil
		case FrameError:
			var e ErrorFrame
			if err := DecodeStrict(body, &e); err != nil {
				return nil, &GuestError{Code: CodeInternal, Message: "undecodable error frame"}
			}
			return nil, guestError(e)
		default:
			return nil, fmt.Errorf("%w: type %d", ErrUnexpectedFrame, frameType)
		}
	}
}

// checkDownload counts a download's frame into received and refuses what an
// honest guest never sends.
func (c *Client) checkDownload(frameType uint32, body []byte, received *int64) error {
	switch frameType {
	case FrameStdout, FrameStderr, FrameEvent:
		return fmt.Errorf("%w: type %d during a download", ErrUnexpectedFrame, frameType)
	case FrameData:
		*received += int64(len(body))
		if c.maxBytes > 0 && *received > c.maxBytes {
			return &GuestError{Code: CodeTooLarge, Message: fmt.Sprintf("the sandbox sent more than %d bytes", c.maxBytes)}
		}
	case FrameResult:
		var result struct {
			Bytes int64 `json:"bytes"`
		}
		if err := json.Unmarshal(body, &result); err != nil {
			return fmt.Errorf("decode download result: %w", err)
		}
		if result.Bytes != *received {
			return fmt.Errorf("%w: it reported %d bytes and sent %d", ErrDownloadMismatch, result.Bytes, *received)
		}
	}
	return nil
}

// Close closes the operation's connection.
func (c *Client) Close() error { return c.conn.Close() }

// Do runs one operation that takes no input and decodes its result into
// result, which may be nil.
func Do(ctx context.Context, conn net.Conn, req Request, onFrame func(uint32, []byte) error, result any) error {
	c, err := Start(ctx, conn, req)
	if err != nil {
		return err
	}
	defer func() { _ = c.Close() }()
	stop := context.AfterFunc(ctx, func() { _ = c.Close() })
	defer stop()
	raw, err := c.Wait(ctx, onFrame)
	if err != nil || result == nil {
		return err
	}
	return DecodeStrict(raw, result)
}
