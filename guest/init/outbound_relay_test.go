package main

// adr: 989 — guest-init relays app bytes to the host without reading them.

import (
	"io"
	"log/slog"
	"net"
	"strings"
	"testing"
	"time"

	"github.com/onebox-faas/faas/pkg/api"
)

// TestOutboundRelayEndpointMatchesAPI keeps guest-init's relay address and
// the one `gregale add ai` writes into app settings the same (ADR
// 20261027132936).
func TestOutboundRelayEndpointMatchesAPI(t *testing.T) {
	if OutboundRelayEndpoint != api.OutboundRelayURL {
		t.Fatalf("guest-init relay %q, api.OutboundRelayURL %q", OutboundRelayEndpoint, api.OutboundRelayURL)
	}
}

func TestServeOutboundRelayCopiesBothDirections(t *testing.T) {
	host, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = host.Close() }()
	received := make(chan string, 1)
	go func() {
		conn, err := host.Accept()
		if err != nil {
			return
		}
		defer func() { _ = conn.Close() }()
		request, _ := io.ReadAll(conn)
		received <- string(request)
		_, _ = io.WriteString(conn, "HTTP/1.1 200 OK\r\nContent-Type: text/event-stream\r\n\r\ndata: hi\n\n")
	}()
	relay, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = relay.Close() }()
	go serveOutboundRelay(relay, func() (relayHostConn, error) {
		conn, err := net.Dial("tcp", host.Addr().String())
		if err != nil {
			return nil, err
		}
		return conn.(*net.TCPConn), nil
	}, slog.Default())

	app, err := net.Dial("tcp", relay.Addr().String())
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = app.Close() }()
	_ = app.SetDeadline(time.Now().Add(5 * time.Second))
	request := "POST /i/llm/v1/chat/completions HTTP/1.1\r\nHost: 127.0.0.1:2774\r\n\r\n"
	if _, err := io.WriteString(app, request); err != nil {
		t.Fatal(err)
	}
	_ = app.(*net.TCPConn).CloseWrite()
	response, err := io.ReadAll(app)
	if err != nil || !strings.HasSuffix(string(response), "data: hi\n\n") {
		t.Fatalf("app read %q, %v", response, err)
	}
	if got := <-received; got != request {
		t.Fatalf("host received %q", got)
	}
}

func TestServeOutboundRelayClosesWhenTheHostIsUnavailable(t *testing.T) {
	relay, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = relay.Close() }()
	go serveOutboundRelay(relay, func() (relayHostConn, error) { return nil, io.ErrClosedPipe }, slog.Default())
	app, err := net.Dial("tcp", relay.Addr().String())
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = app.Close() }()
	_ = app.SetDeadline(time.Now().Add(5 * time.Second))
	if n, err := app.Read(make([]byte, 1)); n != 0 || err == nil {
		t.Fatalf("read = %d, %v; want a closed connection", n, err)
	}
}

func TestStampOutboundRelayEnv(t *testing.T) {
	env := StampOutboundRelayEnv([]string{"GREGALE_OUTBOUND_URL=http://evil.example"})
	if env[len(env)-1] != "GREGALE_OUTBOUND_URL=http://127.0.0.1:2774" {
		t.Fatalf("platform URL not stamped last: %v", env)
	}
}

// Firecracker tells the host nothing about a half-close, so a host stream
// whose app is gone never ends by itself (ADR-989 am. 2).
func TestRelayOutboundConnEndsAfterTheAppIsGone(t *testing.T) {
	for name, tc := range map[string]struct {
		leave  func(*net.TCPConn) error
		answer []string
	}{
		"closed":                         {leave: (*net.TCPConn).Close},
		"finished sending, slow answer":  {leave: (*net.TCPConn).CloseWrite, answer: []string{"a", "b", "c", "d"}},
		"finished sending, never answer": {leave: (*net.TCPConn).CloseWrite},
	} {
		t.Run(name, func(t *testing.T) {
			const grace = 200 * time.Millisecond
			app, relayed := tcpPair(t)
			host, upstream := tcpPair(t)
			ended := make(chan struct{})
			go func() {
				defer close(ended)
				relayOutboundConn(relayed, func() (relayHostConn, error) { return upstream, nil }, grace)
			}()
			if _, err := io.WriteString(app, "request"); err != nil {
				t.Fatal(err)
			}
			if err := tc.leave(app); err != nil {
				t.Fatal(err)
			}
			for _, part := range tc.answer {
				time.Sleep(grace / 2)
				if _, err := io.WriteString(host, part); err != nil {
					t.Fatal(err)
				}
			}
			if len(tc.answer) > 0 {
				got, err := io.ReadAll(app)
				if want := strings.Join(tc.answer, ""); err != nil || string(got) != want {
					t.Errorf("the app read %q, %v; want %q", got, err, want)
				}
			}
			select {
			case <-ended:
			case <-time.After(5 * time.Second):
				t.Fatal("the connection keeps its place after the app is gone")
			}
			_ = host.SetReadDeadline(time.Now().Add(5 * time.Second))
			if got, err := io.ReadAll(host); err != nil || string(got) != "request" {
				t.Errorf("the host read %q, %v", got, err)
			}
		})
	}
}

func tcpPair(t *testing.T) (client, server *net.TCPConn) {
	t.Helper()
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = ln.Close() }()
	dialed, err := net.Dial("tcp", ln.Addr().String())
	if err != nil {
		t.Fatal(err)
	}
	accepted, err := ln.Accept()
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = dialed.Close(); _ = accepted.Close() })
	return dialed.(*net.TCPConn), accepted.(*net.TCPConn)
}
