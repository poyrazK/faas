// Package forwardstream is the forwarding core vmmd and forwardd share
// (connection-survival ADR §1, P2): a session on an instance bridge's data
// socket, and the TCP and UDP stream pumps between a Forward* gRPC stream and
// that session. vmmd forwards through it today; forwardd takes the RPCs over
// with the same code.
package forwardstream

import (
	"bufio"
	"context"
	"errors"
	"fmt"
	"io"
	"net"
	"sync"

	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/grpcerr"
	"github.com/onebox-faas/faas/pkg/instancebridge"
)

// ErrSessionsUnsupported is a bridge that does not speak the session
// protocol (one from before it).
var ErrSessionsUnsupported = errors.New("instance bridge does not serve sessions")

// FrozenStatus fails a forward to a frozen instance: Unavailable with code
// instance_frozen, which the gateway answers with a wake.
func FrozenStatus() error {
	return grpcerr.ToStatus(api.NewProblem(503, api.CodeInstanceFrozen,
		"Instance frozen", "the instance is frozen; schedd thaws it on the next wake"))
}

// Waiter ends a bridge connection: Wait is nil for a clean end.
type Waiter interface{ Wait() error }

// Session is a session on a bridge's data socket.
type Session struct {
	sock    *net.UnixConn
	frames  *instancebridge.FrameReader
	stopCtx func() bool
	// OnRelease runs once at Release; vmmd releases its bridge lease there.
	OnRelease func()

	// readMu serializes reads: a handler's deferred Wait drains the
	// session while its response goroutine may still be reading it.
	readMu  sync.Mutex
	mu      sync.Mutex
	ended   bool
	result  error
	message string
	once    sync.Once
}

// Dial opens a kind session to the guest's port on the bridge at socket.
// verifyPeer checks the bridge's credentials before anything is sent. The
// session ends when ctx does. Errors are gRPC statuses, but for
// ErrSessionsUnsupported. A raw session whose guest dial failed is returned
// already ended, as the per-connection raw bridge reported it.
func Dial(ctx context.Context, socket string, verifyPeer func(net.Conn) error, kind string, port uint32) (*Session, error) {
	if port == 0 || port > 65535 {
		return nil, status.Error(codes.InvalidArgument, "guest port must be between 1 and 65535")
	}
	var d net.Dialer
	c, err := d.DialContext(ctx, "unix", socket)
	if err != nil {
		return nil, status.Errorf(codes.Unavailable, "instance bridge dial: %v", err)
	}
	sock, ok := c.(*net.UnixConn)
	if !ok {
		_ = c.Close()
		return nil, status.Error(codes.Internal, "instance bridge socket is not a unix connection")
	}
	if err := verifyPeer(c); err != nil {
		_ = c.Close()
		return nil, status.Errorf(codes.Unavailable, "instance bridge peer: %v", err)
	}
	s := &Session{sock: sock}
	// The session context ends with the client or the instance (H9-129).
	s.stopCtx = context.AfterFunc(ctx, func() { _ = sock.Close() })
	if err := instancebridge.WriteHello(sock, kind, uint16(port)); err != nil {
		s.Release()
		return nil, status.Errorf(codes.Unavailable, "instance bridge hello: %v", err)
	}
	r := bufio.NewReader(sock)
	err = instancebridge.ReadReady(r)
	var dial *instancebridge.DialError
	switch {
	case err == nil:
		s.frames = instancebridge.NewFrameReader(r)
		return s, nil
	case errors.As(err, &dial) && dial.Resuming():
		// A quiet gate held the session for its whole resume wait (vmmd
		// restarting, P1d): retryable, never the guest's fault.
		s.Release()
		return nil, status.Errorf(codes.Unavailable, "instance bridge: %s", dial.Message)
	case errors.As(err, &dial) && dial.Frozen():
		// A frozen gate (P1d slice 3): the gateway wakes the instance.
		s.Release()
		return nil, FrozenStatus()
	case errors.As(err, &dial) && dial.Closing():
		s.Release()
		return nil, status.Errorf(codes.Unavailable, "instance bridge: %s", dial.Message)
	case errors.As(err, &dial) && kind == instancebridge.KindRaw:
		s.end(&instancebridge.SessionError{Code: instancebridge.CodeDial, Message: dial.Message})
		return s, nil
	case errors.As(err, &dial):
		s.Release()
		return nil, status.Errorf(codes.Unavailable, "guest socket dial failed: %s", dial.Message)
	case ctx.Err() == nil && !errors.Is(err, io.ErrUnexpectedEOF):
		s.Release()
		return nil, fmt.Errorf("%w: %w", ErrSessionsUnsupported, err)
	}
	s.Release()
	return nil, status.Errorf(codes.Unavailable, "instance bridge ready: %v", err)
}

// Read returns the guest's bytes, then EOF at the session's end; the end's
// outcome is Wait's.
func (s *Session) Read(p []byte) (int, error) {
	s.readMu.Lock()
	defer s.readMu.Unlock()
	s.mu.Lock()
	ended := s.ended
	s.mu.Unlock()
	if ended || s.frames == nil {
		return 0, io.EOF
	}
	n, err := s.frames.Read(p)
	if err != nil {
		s.end(err)
		return n, io.EOF
	}
	return n, nil
}

// end records the session's outcome once: nil for a clean end frame.
func (s *Session) end(err error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.ended {
		return
	}
	s.ended = true
	var sessionErr *instancebridge.SessionError
	switch {
	case errors.Is(err, io.EOF):
		return
	case errors.As(err, &sessionErr):
		s.result, s.message = sessionErr, sessionErr.Message
	default:
		s.result = &instancebridge.SessionError{Code: instancebridge.CodeIO, Message: "session ended without an end frame: " + err.Error()}
		s.message = s.result.Error()
	}
}

// Wait reads the rest of the bridge's output and returns the session's
// outcome, as a process's Wait returns its exit.
func (s *Session) Wait() error {
	_, _ = io.Copy(io.Discard, s)
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.result
}

// Stderr is the failed end's message, as a process's stderr.
func (s *Session) Stderr() string {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.message
}

// Kill closes the connection at once.
func (s *Session) Kill() { _ = s.sock.Close() }

// Input is the request side: Close half-closes it, the end of the request
// the guest sees.
func (s *Session) Input() io.WriteCloser { return sessionInput{s.sock} }

// Release closes the session and runs OnRelease, once.
func (s *Session) Release() {
	s.once.Do(func() {
		if s.stopCtx != nil {
			s.stopCtx()
		}
		_ = s.sock.Close()
		if s.OnRelease != nil {
			s.OnRelease()
		}
	})
}

type sessionInput struct{ sock *net.UnixConn }

func (i sessionInput) Write(p []byte) (int, error) { return i.sock.Write(p) }
func (i sessionInput) Close() error                { return i.sock.CloseWrite() }
