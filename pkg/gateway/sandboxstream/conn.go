// Package sandboxstream carries one TCP connection to a sandbox session's
// guest port over a SandboxCall port_connect stream (ADR-20261027090013
// §11). Previews proxy HTTP over it, and the data plane's TCP tunnel
// splices a WebSocket to it.
package sandboxstream

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"net"
	"sync"
	"time"

	vmmdpb "github.com/onebox-faas/faas/api/proto/onebox/faas/vmmd/v1"
	"github.com/onebox-faas/faas/pkg/sandboxproto"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"
)

// ErrNoSession is a call the node refused before any frame because it does
// not run the session's VM there: the session paused or moved. Nothing
// reached a guest, so the caller may find the session again.
var ErrNoSession = errors.New("sandboxstream: the node does not run the session's VM")

// ErrPortClosed is a guest port nothing listens on.
var ErrPortClosed = errors.New("sandboxstream: nothing listens on the guest port")

// ErrGuest is any other guest refusal of port_connect.
var ErrGuest = errors.New("sandboxstream: the guest refused the connection")

// Dial starts a port_connect call to port on the session's VM. The call
// outlives ctx's cancellation and ends when the connection closes; onClose,
// when set, runs once then. A refusal by the guest (a closed port) comes
// from the first Read or Write, not from Dial.
func Dial(ctx context.Context, client vmmdpb.VmmdClient, instance, sandboxID string, port int, onClose func()) (*Conn, error) {
	callCtx, cancel := context.WithCancel(context.WithoutCancel(ctx))
	stream, err := client.SandboxCall(callCtx)
	if err != nil {
		cancel()
		return nil, err
	}
	req := sandboxproto.Request{Op: sandboxproto.OpPortConnect, Port: port}
	if err := req.Validate(); err != nil {
		cancel()
		return nil, err
	}
	body, err := json.Marshal(req)
	if err != nil {
		cancel()
		return nil, err
	}
	start := &vmmdpb.SandboxCallStart{Instance: instance, SandboxId: sandboxID, Request: body}
	if err := stream.Send(&vmmdpb.SandboxCallRequest{Message: &vmmdpb.SandboxCallRequest_Start{Start: start}}); err != nil {
		cancel()
		return nil, err
	}
	return &Conn{stream: stream, cancel: cancel, ended: make(chan struct{}), onClose: onClose}, nil
}

// Conn is one TCP connection to a guest port, carried by a SandboxCall
// port_connect stream: what is written goes as data frames, what the guest
// port sends comes back as data frames, and the call's result is the end of
// the connection.
type Conn struct {
	stream  vmmdpb.Vmmd_SandboxCallClient
	cancel  context.CancelFunc
	onClose func()

	rbuf   []byte
	rerr   error
	framed bool

	// ended closes once Read learns how the call ended; endErr is that
	// result. A Send that finds the call already over waits for it.
	endOnce sync.Once
	ended   chan struct{}
	endErr  error

	wmu       sync.Mutex
	wclosed   bool
	closeOnce sync.Once
}

func (c *Conn) Read(p []byte) (int, error) {
	for len(c.rbuf) == 0 {
		if c.rerr != nil {
			c.end(c.rerr)
			return 0, c.rerr
		}
		ev, err := c.stream.Recv()
		if err != nil {
			c.rerr = io.EOF
			if !errors.Is(err, io.EOF) {
				c.rerr = io.ErrUnexpectedEOF
			}
			if !c.framed && status.Code(err) == codes.NotFound {
				c.rerr = ErrNoSession
			}
			continue
		}
		c.framed = true
		f := ev.GetFrame()
		switch f.GetType() {
		case sandboxproto.FrameData:
			c.rbuf = f.GetBody()
		case sandboxproto.FrameResult:
			c.rerr = io.EOF
		case sandboxproto.FrameError:
			var e sandboxproto.ErrorFrame
			c.rerr = ErrGuest
			if sandboxproto.DecodeStrict(f.GetBody(), &e) == nil && e.Code == sandboxproto.CodePortClosed {
				c.rerr = ErrPortClosed
			}
		}
	}
	n := copy(p, c.rbuf)
	c.rbuf = c.rbuf[n:]
	return n, nil
}

func (c *Conn) Write(p []byte) (int, error) {
	c.wmu.Lock()
	defer c.wmu.Unlock()
	if c.wclosed {
		return 0, net.ErrClosed
	}
	written := 0
	for len(p) > 0 {
		n := min(len(p), sandboxproto.ChunkBytes)
		frame := &vmmdpb.SandboxFrame{Type: sandboxproto.FrameData, Body: append([]byte(nil), p[:n]...)}
		if err := c.stream.Send(&vmmdpb.SandboxCallRequest{Message: &vmmdpb.SandboxCallRequest_Frame{Frame: frame}}); err != nil {
			return written, c.sendErr(err)
		}
		written += n
		p = p[n:]
	}
	return written, nil
}

// callEndWait bounds how long a failed Send waits for Read to learn why the
// call ended. The transport reads the connection while it writes, so the
// result is usually already on its way.
const callEndWait = 5 * time.Second

// end records how the call ended, once.
func (c *Conn) end(err error) {
	c.endOnce.Do(func() {
		c.endErr = err
		if c.ended != nil {
			close(c.ended)
		}
	})
}

// sendErr turns a Send that found the call over (io.EOF) into the call's
// result: a guest that refuses port_connect ends the call at once, and the
// request write can lose that race to the guest's error frame.
func (c *Conn) sendErr(err error) error {
	if !errors.Is(err, io.EOF) || c.ended == nil {
		return err
	}
	timer := time.NewTimer(callEndWait)
	defer timer.Stop()
	select {
	case <-c.ended:
		// ErrNoSession too: a write that lost the race to the node's refusal
		// must report the VM gone, or a preview cannot resume the session.
		if errors.Is(c.endErr, ErrPortClosed) || errors.Is(c.endErr, ErrGuest) || errors.Is(c.endErr, ErrNoSession) {
			return c.endErr
		}
	case <-timer.C:
	}
	return err
}

// CloseWrite ends what is sent to the guest port; the guest half-closes its
// side of the TCP connection.
func (c *Conn) CloseWrite() error {
	c.wmu.Lock()
	defer c.wmu.Unlock()
	if c.wclosed {
		return nil
	}
	c.wclosed = true
	end := &vmmdpb.SandboxFrame{Type: sandboxproto.FrameDataEnd}
	err := c.stream.Send(&vmmdpb.SandboxCallRequest{Message: &vmmdpb.SandboxCallRequest_Frame{Frame: end}})
	_ = c.stream.CloseSend()
	return err
}

// Close ends the call, which closes the guest's TCP connection.
func (c *Conn) Close() error {
	c.closeOnce.Do(func() {
		c.cancel()
		if c.onClose != nil {
			c.onClose()
		}
	})
	return nil
}

func (c *Conn) LocalAddr() net.Addr  { return portAddr{} }
func (c *Conn) RemoteAddr() net.Addr { return portAddr{} }

// Deadlines are not supported: the request's context and the call's
// cancellation bound the connection instead.
func (c *Conn) SetDeadline(time.Time) error      { return nil }
func (c *Conn) SetReadDeadline(time.Time) error  { return nil }
func (c *Conn) SetWriteDeadline(time.Time) error { return nil }

type portAddr struct{}

func (portAddr) Network() string { return "sandbox-port" }
func (portAddr) String() string  { return "sandbox-port" }
