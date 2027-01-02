package main

import (
	"errors"
	"io"
	"log/slog"
	"net"
	"sync/atomic"
	"time"
)

// OutboundRelayEndpoint is the app-facing base URL for managed outbound
// integrations (ADR-989). Requests use /i/{integration-id}/{provider path};
// guest-init forwards the connection bytes to the host without reading them,
// except in an agent run with checkpoints (outbound_relay_model.go).
const OutboundRelayEndpoint = "http://" + outboundRelayListenAddr

const (
	outboundRelayListenAddr = "127.0.0.1:2774"
	// outboundRelayMaxConns matches vmmd's per-instance guest stream cap, so
	// guest-init sheds load before the host listener has to.
	outboundRelayMaxConns = 64
	// outboundRelayClosedGrace is how long a connection the app stopped
	// sending on stays open without a byte from the host (ADR-989 am. 2).
	outboundRelayClosedGrace = 10 * time.Second
)

// relayHostConn is one host stream.
type relayHostConn interface {
	io.ReadWriteCloser
	CloseWrite() error
}

// StampOutboundRelayEnv exposes the relay URL after customer values, like
// the other platform-owned loopback endpoints.
func StampOutboundRelayEnv(env []string) []string {
	return append(env, "GREGALE_OUTBOUND_URL="+OutboundRelayEndpoint)
}

// serveOutboundRelay accepts app connections until ln closes. Each one gets
// its own host stream; past the cap new connections close at once.
func serveOutboundRelay(ln net.Listener, dial func() (relayHostConn, error), log *slog.Logger) {
	sem := make(chan struct{}, outboundRelayMaxConns)
	for {
		conn, err := ln.Accept()
		if err != nil {
			if errors.Is(err, net.ErrClosed) {
				return
			}
			log.Warn("outbound relay accept failed", "err", err)
			time.Sleep(50 * time.Millisecond)
			continue
		}
		select {
		case sem <- struct{}{}:
			go func() {
				defer func() { <-sem }()
				if m := relayModelCalls.Load(); m != nil {
					m.serve(conn)
					return
				}
				relayOutboundConn(conn, dial, outboundRelayClosedGrace)
			}()
		default:
			_ = conn.Close()
		}
	}
}

// relayOutboundConn copies both directions. A failed direction closes both
// ends so the other copy cannot block forever. Firecracker tells the host
// nothing about a half-close, and an app that closed looks the same here as
// one that only finished sending: the latter still gets its answer, and
// after closedGrace without a byte from the host the connection ends.
func relayOutboundConn(app net.Conn, dial func() (relayHostConn, error), closedGrace time.Duration) {
	defer func() { _ = app.Close() }()
	host, err := dial()
	if err != nil {
		return
	}
	defer func() { _ = host.Close() }()
	answer := &countingReader{src: host}
	answered := make(chan struct{})
	go func() {
		defer close(answered)
		if _, err := io.Copy(app, answer); err != nil {
			_ = app.Close()
			_ = host.Close()
			return
		}
		if half, ok := app.(interface{ CloseWrite() error }); ok {
			_ = half.CloseWrite()
		}
	}()
	if _, err := io.Copy(host, app); err == nil {
		_ = host.CloseWrite()
		waitWhileAnswering(answered, answer, closedGrace)
	}
	_ = app.Close()
	_ = host.Close()
	<-answered
}

// waitWhileAnswering returns once answered is closed or answer yields no
// byte for quiet.
func waitWhileAnswering(answered <-chan struct{}, answer *countingReader, quiet time.Duration) {
	tick := time.NewTicker(quiet)
	defer tick.Stop()
	for seen := answer.n.Load(); ; {
		select {
		case <-answered:
			return
		case <-tick.C:
			now := answer.n.Load()
			if now == seen {
				return
			}
			seen = now
		}
	}
}

// countingReader counts the bytes read from src.
type countingReader struct {
	src io.Reader
	n   atomic.Int64
}

func (r *countingReader) Read(p []byte) (int, error) {
	n, err := r.src.Read(p)
	r.n.Add(int64(n))
	return n, err
}
