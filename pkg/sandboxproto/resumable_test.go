// adr: 20270101161500 — a resumable call delivers every frame once and in
// order over connections that break at any point, ends when its caller
// abandons it, and is given up when nobody continues it.

package sandboxproto_test

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"math/rand"
	"net"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/google/uuid"

	"github.com/onebox-faas/faas/pkg/sandboxproto"
)

// resumableGuest serves handler to every connection dial opens.
type resumableGuest struct {
	calls   sandboxproto.Calls
	handler sandboxproto.Handler

	mu   sync.Mutex
	conn net.Conn
}

func (g *resumableGuest) dial() *sandboxproto.Conn {
	host, guest := net.Pipe()
	g.mu.Lock()
	g.conn = host
	g.mu.Unlock()
	go func() { _ = sandboxproto.ServeCalls(context.Background(), guest, &g.calls, g.handler) }()
	return sandboxproto.NewConn(host)
}

// cut breaks the last connection.
func (g *resumableGuest) cut() {
	g.mu.Lock()
	defer g.mu.Unlock()
	_ = g.conn.Close()
}

// resume continues call id as the gateway does.
func (g *resumableGuest) resume(ctx context.Context, link *sandboxproto.Link, id string) error {
	conn := g.dial() //nolint:contextcheck // the guest outlives its callers' connections.
	if err := conn.WriteJSON(ctx, sandboxproto.FrameRequest, sandboxproto.Request{Op: sandboxproto.OpCallResume, CallID: id, Received: link.Received()}); err != nil {
		return err
	}
	t, body, err := conn.Read(ctx)
	if err != nil {
		return err
	}
	if t != sandboxproto.FrameResumed {
		return errors.New(string(body))
	}
	var resumed sandboxproto.ResumedFrame
	if err := json.Unmarshal(body, &resumed); err != nil {
		return err
	}
	return link.Attach(ctx, conn, resumed.Received, nil)
}

// start begins req as a resumable call, continued each time it breaks.
func (g *resumableGuest) start(t *testing.T, req sandboxproto.Request) (*sandboxproto.Link, *atomic.Int32) {
	t.Helper()
	ctx := context.Background()
	req.CallID = uuid.NewString()
	conn := g.dial()
	if err := conn.WriteJSON(ctx, sandboxproto.FrameRequest, req); err != nil {
		t.Fatal(err)
	}
	var link *sandboxproto.Link
	resumed := new(atomic.Int32)
	ready := make(chan struct{})
	link = sandboxproto.AdoptLink(ctx, conn, nil, 10*time.Second, func() {
		<-ready
		for range 1000 {
			if err := g.resume(ctx, link, req.CallID); err == nil {
				resumed.Add(1)
				return
			}
			time.Sleep(time.Millisecond)
		}
		_ = link.Close()
	})
	close(ready)
	t.Cleanup(func() { _ = link.Close() })
	return link, resumed
}

// echoPort answers each data frame with its own bytes until the data ends.
func echoPort(_ context.Context, _ sandboxproto.Request, call *sandboxproto.Call) (any, error) {
	for f := range call.Inbound() {
		if f.Type == sandboxproto.FrameDataEnd {
			return sandboxproto.TransferResult{}, nil
		}
		if _, err := call.Data().Write(f.Body); err != nil {
			return nil, err
		}
	}
	return nil, errors.New("the caller left")
}

func TestResumableCallSurvivesBrokenConnections(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	g := &resumableGuest{handler: echoPort}
	link, resumed := g.start(t, sandboxproto.Request{Op: sandboxproto.OpPortConnect, Port: 8080})
	// Several windows each way, so acknowledgements matter too.
	sent := make([]byte, 8<<20)
	rand.New(rand.NewSource(1)).Read(sent)
	go func() {
		for i, n := 0, 0; i < len(sent); i += n {
			n = min(len(sent)-i, 1+(i*7919)%sandboxproto.ChunkBytes)
			if link.Write(ctx, sandboxproto.FrameData, sent[i:i+n]) != nil {
				return
			}
		}
		_ = link.Write(ctx, sandboxproto.FrameDataEnd, nil)
	}()
	var got bytes.Buffer
	for cutAt := 100 << 10; ; {
		ft, body, err := link.Read(ctx)
		if err != nil {
			t.Fatalf("after %d bytes and %d resumes: %v", got.Len(), resumed.Load(), err)
		}
		if ft == sandboxproto.FrameResult {
			break
		}
		got.Write(body)
		if got.Len() > cutAt {
			g.cut()
			cutAt += 400 << 10
		}
	}
	if !bytes.Equal(got.Bytes(), sent) {
		t.Fatalf("echoed %d bytes that differ from the %d sent", got.Len(), len(sent))
	}
	if resumed.Load() < 5 {
		t.Fatalf("%d resumes; the test broke too few connections", resumed.Load())
	}
}

func TestResumableCallEndsWhenItsCallerAbandonsIt(t *testing.T) {
	ended := make(chan struct{})
	g := &resumableGuest{handler: func(_ context.Context, _ sandboxproto.Request, call *sandboxproto.Call) (any, error) {
		for range call.Inbound() {
		}
		close(ended)
		return nil, errors.New("the caller left")
	}}
	conn := g.dial()
	ctx := context.Background()
	if err := conn.WriteJSON(ctx, sandboxproto.FrameRequest, sandboxproto.Request{Op: sandboxproto.OpPortConnect, Port: 80, CallID: uuid.NewString()}); err != nil {
		t.Fatal(err)
	}
	if err := conn.Write(ctx, sandboxproto.FrameAbandon, nil); err != nil {
		t.Fatal(err)
	}
	select {
	case <-ended:
	case <-time.After(5 * time.Second):
		t.Fatal("the abandoned call still runs")
	}
}

func TestResumableCallIsGivenUpAndThenUnknown(t *testing.T) {
	ctx := context.Background()
	ended := make(chan struct{})
	g := &resumableGuest{handler: func(_ context.Context, _ sandboxproto.Request, call *sandboxproto.Call) (any, error) {
		for range call.Inbound() {
		}
		close(ended)
		return nil, errors.New("the caller left")
	}}
	g.calls.Lost = 20 * time.Millisecond
	conn, id := g.dial(), uuid.NewString()
	if err := conn.WriteJSON(ctx, sandboxproto.FrameRequest, sandboxproto.Request{Op: sandboxproto.OpPortConnect, Port: 80, CallID: id}); err != nil {
		t.Fatal(err)
	}
	time.Sleep(50 * time.Millisecond)
	select {
	case <-ended:
		t.Fatal("a connected call was given up")
	default:
	}
	_ = conn.Close()
	select {
	case <-ended:
	case <-time.After(5 * time.Second):
		t.Fatal("nobody continued the call and it still runs")
	}
	deadline := time.Now().Add(5 * time.Second)
	for {
		err := sandboxproto.Do(ctx, pipeTo(g), sandboxproto.Request{Op: sandboxproto.OpCallResume, CallID: id}, nil, nil)
		var refused *sandboxproto.GuestError
		if errors.As(err, &refused) && refused.Code == sandboxproto.CodeUnknownCall {
			return
		}
		if time.Now().After(deadline) {
			t.Fatalf("resuming a lost call = %v", err)
		}
		time.Sleep(time.Millisecond)
	}
}

func pipeTo(g *resumableGuest) net.Conn {
	host, guest := net.Pipe()
	go func() { _ = sandboxproto.ServeCalls(context.Background(), guest, &g.calls, g.handler) }()
	return host
}

func TestResumableRequestsAreChecked(t *testing.T) {
	id := uuid.NewString()
	for name, tc := range map[string]struct {
		req sandboxproto.Request
		ok  bool
	}{
		"tunnel":         {sandboxproto.Request{Op: sandboxproto.OpPortConnect, Port: 80, CallID: id}, true},
		"resume":         {sandboxproto.Request{Op: sandboxproto.OpCallResume, CallID: id, Received: 3}, true},
		"no id":          {sandboxproto.Request{Op: sandboxproto.OpCallResume}, false},
		"negative":       {sandboxproto.Request{Op: sandboxproto.OpCallResume, CallID: id, Received: -1}, false},
		"short op":       {sandboxproto.Request{Op: sandboxproto.OpFileStat, Path: "a", CallID: id}, false},
		"stray received": {sandboxproto.Request{Op: sandboxproto.OpPortConnect, Port: 80, Received: 1}, false},
		"bad id":         {sandboxproto.Request{Op: sandboxproto.OpPortConnect, Port: 80, CallID: "x"}, false},
	} {
		if err := tc.req.Validate(); (err == nil) != tc.ok {
			t.Errorf("%s: %v", name, err)
		}
	}
}
