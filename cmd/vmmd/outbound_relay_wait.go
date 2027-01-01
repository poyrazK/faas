package main

import (
	"bytes"
	"context"
	"errors"
	"io"
	"net"
	"os"
	"strconv"
	"sync"
	"time"
)

const (
	// An instance has 64 relay streams (pkg/fcvm serveGuestVsockStreams).
	// Half may wait for a gateway, so the rest still get an answer. The node
	// limit bounds what waiting streams buffer to 64 MiB.
	outboundRelayWaitersPerInstance = 32
	outboundRelayWaitersPerNode     = 256
	outboundRelayReadAhead          = 256 << 10

	outboundRelayNoIdentity = "Managed outbound integrations are not available on this node: its workload identity is not configured."
	outboundRelayNoGateway  = "Managed outbound integrations are not available on this node: no outbound gateway is configured."
	outboundRelayNoAnswer   = "The outbound gateway is not answering. The request was not sent, so it is safe to retry."

	outboundRelayUnavailableDeadline = 2 * time.Second
	outboundRelayUnavailableMaxHead  = 16 << 10
)

var errOutboundRelayGuestGone = errors.New("outbound relay: the app closed its connection before a gateway answered")

// outboundRelayWaiters counts the streams waiting for a gateway.
type outboundRelayWaiters struct {
	mu         sync.Mutex
	total      int
	byInstance map[string]int
}

func (w *outboundRelayWaiters) enter(instance string) bool {
	w.mu.Lock()
	defer w.mu.Unlock()
	if w.total >= outboundRelayWaitersPerNode || w.byInstance[instance] >= outboundRelayWaitersPerInstance {
		return false
	}
	if w.byInstance == nil {
		w.byInstance = map[string]int{}
	}
	w.total++
	w.byInstance[instance]++
	return true
}

func (w *outboundRelayWaiters) leave(instance string) {
	w.mu.Lock()
	defer w.mu.Unlock()
	w.total--
	if w.byInstance[instance]--; w.byInstance[instance] == 0 {
		delete(w.byInstance, instance)
	}
}

// waitOutboundRelay waits for a gateway on behalf of guest. It reads ahead
// meanwhile, because only a read shows that the app gave up: a request the
// app has abandoned must not reach a provider once the gateway is back. The
// returned reader yields the guest's bytes from the start. An app whose
// unsent request is larger than the read-ahead is not noticed leaving.
func waitOutboundRelay(ctx context.Context, wait outboundRelayDialer, guest net.Conn) (net.Conn, io.Reader, error) {
	ctx, cancel := context.WithCancel(ctx)
	defer cancel()
	var ahead bytes.Buffer
	gone := false
	done := make(chan struct{})
	go func() {
		defer close(done)
		_, err := io.CopyN(&ahead, guest, outboundRelayReadAhead)
		if err != nil && !errors.Is(err, os.ErrDeadlineExceeded) {
			gone = true
			cancel()
		}
	}()
	upstream, err := wait(ctx)
	_ = guest.SetReadDeadline(time.Unix(1, 0)) // ends the read above
	<-done
	_ = guest.SetReadDeadline(time.Time{})
	if gone {
		if upstream != nil {
			_ = upstream.Close()
		}
		return nil, nil, errOutboundRelayGuestGone
	}
	return upstream, io.MultiReader(&ahead, guest), err
}

// writeOutboundRelayUnavailable answers the app's first HTTP request, read
// from fromGuest, with an RFC 7807 503. Closing over unread bytes would reset
// the connection and discard the response, so it reads the request head first
// and what is left of the body after, both for a bounded time.
func writeOutboundRelayUnavailable(conn net.Conn, fromGuest io.Reader, detail string) {
	_ = conn.SetDeadline(time.Now().Add(outboundRelayUnavailableDeadline))
	head := make([]byte, 0, 1024)
	buf := make([]byte, 1024)
	for len(head) < outboundRelayUnavailableMaxHead && !bytes.Contains(head, []byte("\r\n\r\n")) {
		n, err := fromGuest.Read(buf)
		head = append(head, buf[:n]...)
		if err != nil {
			break
		}
	}
	body := `{"type":"about:blank","title":"Outbound integrations unavailable","status":503,"code":"outbound_relay_unavailable","detail":"` + detail + `"}`
	_ = conn.SetDeadline(time.Now().Add(outboundRelayUnavailableDeadline))
	if _, err := io.WriteString(conn, "HTTP/1.1 503 Service Unavailable\r\nContent-Type: application/problem+json\r\nConnection: close\r\nContent-Length: "+
		strconv.Itoa(len(body))+"\r\n\r\n"+body); err != nil {
		return
	}
	if half, ok := conn.(interface{ CloseWrite() error }); ok {
		_ = half.CloseWrite()
	}
	_, _ = io.Copy(io.Discard, fromGuest)
}
