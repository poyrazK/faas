package instancebridge

import (
	"bufio"
	"context"
	"errors"
	"net"
	"strings"
	"testing"
	"time"
)

// A request queued behind a slow one gets its whole timeout once it holds
// the connection: a quiesce waiting behind a slow STATS must not time out.
func TestControlTimeoutStartsAfterTheLock(t *testing.T) {
	path, ln := controlListener(t)
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	go func() { _ = ServeControl(ctx, ln, "inst-1", &Counters{}) }()
	client, err := DialControl(ctx, path, "inst-1")
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = client.Close() }()
	client.Timeout = 200 * time.Millisecond
	client.mu.Lock()
	go func() {
		time.Sleep(300 * time.Millisecond) // longer than the timeout
		client.mu.Unlock()
	}()
	if _, err := client.Stats(ctx); err != nil {
		t.Fatalf("request after waiting for the lock: %v", err)
	}
}

// A refused session's ready error says the instance is resuming, inside the
// ERR line a client from before the gate reads as a dial error.
func TestResumingReadyError(t *testing.T) {
	var b strings.Builder
	if err := WriteReady(&b, ErrResuming); err != nil {
		t.Fatal(err)
	}
	if !strings.HasPrefix(b.String(), "ERR ") {
		t.Fatalf("ready line %q, want an ERR line", b.String())
	}
	err := ReadReady(bufio.NewReader(strings.NewReader(b.String())))
	var dial *DialError
	if !errors.As(err, &dial) || !dial.Resuming() {
		t.Fatalf("ReadReady = %v, want a resuming DialError", err)
	}
	if (&DialError{Message: "connection refused"}).Resuming() {
		t.Fatal("a plain dial error reads as resuming")
	}
}

// A slice 1 bridge answers GATE with an error: ErrNoGate.
func TestControlGateFromBridgeWithoutGate(t *testing.T) {
	server, clientConn := net.Pipe()
	defer func() { _ = server.Close() }()
	go func() {
		r := bufio.NewReader(server)
		_, _ = r.ReadString('\n')
		_, _ = server.Write([]byte("HELLO inst-1\n"))
		_, _ = r.ReadString('\n')
		_, _ = server.Write([]byte("ERR unknown request\n"))
		_ = server.Close()
	}()
	client, err := NewControlClient(context.Background(), clientConn, "inst-1")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := client.Gate(context.Background()); !errors.Is(err, ErrNoGate) {
		t.Fatalf("Gate = %v, want ErrNoGate", err)
	}
}
