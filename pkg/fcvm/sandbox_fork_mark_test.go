// adr: 20261227143703 amendment 1 — a fork's guest is told it is one again
// until it answers, or it would bring its source's keep_awake commands along.
package fcvm

import (
	"context"
	"errors"
	"net"
	"testing"

	"github.com/onebox-faas/faas/pkg/sandboxproto"
)

type forkMarkDialer struct {
	fails, dials int
	refusal      *sandboxproto.GuestError
	marked       chan string
}

func (d *forkMarkDialer) DialSandbox(ctx context.Context, _ string) (net.Conn, error) {
	d.dials++
	if d.dials <= d.fails {
		return nil, errors.New("vsock: connection reset")
	}
	host, guest := net.Pipe()
	go func() {
		_ = sandboxproto.Serve(context.WithoutCancel(ctx), guest, func(_ context.Context, req sandboxproto.Request, _ *sandboxproto.Call) (any, error) {
			if d.refusal != nil {
				return nil, d.refusal
			}
			d.marked <- req.ForkedFrom
			return sandboxproto.ForkedResult{}, nil
		})
	}()
	return host, nil
}

func TestMarkSandboxForkedAsksAgain(t *testing.T) {
	m := newTestManager(&fakeInputRunner{}, &fakeVMM{})
	req := SandboxWakeRequest{Instance: "sbx-fork", ForkedFrom: "sbx-source"}
	d := &forkMarkDialer{fails: 2, marked: make(chan string, 1)}
	m.markSandboxForked(t.Context(), d, req)
	select {
	case from := <-d.marked:
		if from != "sbx-source" || d.dials != 3 {
			t.Fatalf("marked from %q after %d dials", from, d.dials)
		}
	default:
		t.Fatalf("not marked after %d dials", d.dials)
	}
	// A guest-init from before the marker is asked once.
	old := &forkMarkDialer{refusal: &sandboxproto.GuestError{Code: sandboxproto.CodeInvalidRequest, Message: `unknown op "forked"`}}
	m.markSandboxForked(t.Context(), old, req)
	if old.dials != 1 {
		t.Fatalf("an old guest was asked %d times", old.dials)
	}
}
