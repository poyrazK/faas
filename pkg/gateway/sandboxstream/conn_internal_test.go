// adr: 20261027090013 §11 — a port nothing listens on answers as a closed
// port even when the request write loses the race to the guest's error frame,
// and a node that does not run the VM answers ErrNoSession the same way.
package sandboxstream

import (
	"encoding/json"
	"errors"
	"io"
	"testing"

	"google.golang.org/grpc"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"

	vmmdpb "github.com/onebox-faas/faas/api/proto/onebox/faas/vmmd/v1"
	"github.com/onebox-faas/faas/pkg/sandboxproto"
)

// endedCall is a port_connect call the guest already ended: Send finds it
// over, and Recv returns the guest's error frame.
type endedCall struct {
	grpc.ClientStream
	frames chan *vmmdpb.SandboxCallEvent
	// end is Recv's error once frames are drained (io.EOF when nil).
	end error
}

func (c *endedCall) Send(*vmmdpb.SandboxCallRequest) error { return io.EOF }

func (c *endedCall) Recv() (*vmmdpb.SandboxCallEvent, error) {
	if ev, ok := <-c.frames; ok {
		return ev, nil
	}
	if c.end != nil {
		return nil, c.end
	}
	return nil, io.EOF
}

func TestWriteAfterTheGuestEndedTheCallReportsItsResult(t *testing.T) {
	body, err := json.Marshal(sandboxproto.ErrorFrame{Code: sandboxproto.CodePortClosed})
	if err != nil {
		t.Fatal(err)
	}
	call := &endedCall{frames: make(chan *vmmdpb.SandboxCallEvent, 1)}
	call.frames <- &vmmdpb.SandboxCallEvent{Frame: &vmmdpb.SandboxFrame{Type: sandboxproto.FrameError, Body: body}}
	close(call.frames)
	c := &Conn{stream: plainStream{call, func() {}}, ended: make(chan struct{})}
	read := make(chan error, 1)
	go func() {
		_, err := c.Read(make([]byte, 1))
		read <- err
	}()
	if _, err := c.Write([]byte("GET / HTTP/1.1\r\n\r\n")); !errors.Is(err, ErrPortClosed) {
		t.Fatalf("write = %v, want the closed port", err)
	}
	if err := <-read; !errors.Is(err, ErrPortClosed) {
		t.Fatalf("read = %v", err)
	}
}

func TestWriteAfterTheNodeRefusedTheCallReportsNoSession(t *testing.T) {
	call := &endedCall{frames: make(chan *vmmdpb.SandboxCallEvent), end: status.Error(codes.NotFound, "no such sandbox session")}
	close(call.frames)
	c := &Conn{stream: plainStream{call, func() {}}, ended: make(chan struct{})}
	read := make(chan error, 1)
	go func() {
		_, err := c.Read(make([]byte, 1))
		read <- err
	}()
	if _, err := c.Write([]byte("GET / HTTP/1.1\r\n\r\n")); !errors.Is(err, ErrNoSession) {
		t.Fatalf("write = %v, want ErrNoSession", err)
	}
	if err := <-read; !errors.Is(err, ErrNoSession) {
		t.Fatalf("read = %v", err)
	}
}
