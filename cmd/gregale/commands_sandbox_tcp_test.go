package main_test

// adr: 20261027090013 item 17 — `gregale sandbox session port-forward`
// splices each local connection to a TCP tunnel with the session's token,
// adopting a fresh token from the tunnel's answer, and half-closes the
// tunnel when the local side ends. A session still resuming after the
// gateway's wait (503 sandbox_not_ready) is dialed again after Retry-After.

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"sync"
	"testing"
	"time"

	"github.com/gorilla/websocket"

	"github.com/onebox-faas/faas/cmd/gregale"
	"github.com/onebox-faas/faas/pkg/api"
)

func TestSandboxPortForward(t *testing.T) {
	var mu sync.Mutex
	var auths []string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/v1/sandboxes/" + sessionID:
			exp := time.Now().Add(10 * time.Minute)
			_ = json.NewEncoder(w).Encode(api.Sandbox{ID: sessionID, State: "ready", Token: "sbx-old", TokenExpiresAt: &exp})
		case "/v1/sandboxes/" + sessionID + "/tcp/7":
			mu.Lock()
			auths = append(auths, r.Header.Get("Authorization"))
			mu.Unlock()
			h := http.Header{api.SandboxTokenHeader: []string{"sbx-new"}, api.SandboxTokenExpiresHeader: []string{time.Now().Add(10 * time.Minute).UTC().Format(time.RFC3339)}}
			up := websocket.Upgrader{Subprotocols: []string{api.SandboxTCPSubprotocol}}
			ws, err := up.Upgrade(w, r, h)
			if err != nil {
				return
			}
			defer func() { _ = ws.Close() }()
			// Echo until the client half-closes, then close normally.
			for {
				_, msg, err := ws.ReadMessage()
				if err != nil {
					return
				}
				if len(msg) == 0 {
					_ = ws.WriteControl(websocket.CloseMessage, websocket.FormatCloseMessage(websocket.CloseNormalClosure, ""), time.Now().Add(time.Second))
					return
				}
				_ = ws.WriteMessage(websocket.BinaryMessage, msg)
			}
		default:
			http.NotFound(w, r)
		}
	}))
	t.Cleanup(srv.Close)
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithCancel(context.Background())
	served := make(chan error, 1)
	go func() { served <- main.SandboxPortForward(ctx, srv.URL, "fp_test_x", sessionID, 7, ln) }()

	for i, want := range []string{"Bearer sbx-old", "Bearer sbx-new"} {
		conn, err := net.Dial("tcp", ln.Addr().String())
		if err != nil {
			t.Fatal(err)
		}
		_ = conn.SetDeadline(time.Now().Add(5 * time.Second))
		if _, err := conn.Write([]byte("hello")); err != nil {
			t.Fatal(err)
		}
		buf := make([]byte, 5)
		if _, err := io.ReadFull(conn, buf); err != nil || string(buf) != "hello" {
			t.Fatalf("connection %d echo = %q %v", i, buf, err)
		}
		_ = conn.(*net.TCPConn).CloseWrite()
		if rest, err := io.ReadAll(conn); err != nil || len(rest) != 0 {
			t.Fatalf("connection %d after half-close = %q %v", i, rest, err)
		}
		_ = conn.Close()
		mu.Lock()
		got := auths[i]
		mu.Unlock()
		if got != want {
			t.Fatalf("connection %d authorization = %q, want %q", i, got, want)
		}
	}
	cancel()
	if err := <-served; !errors.Is(err, context.Canceled) {
		t.Fatalf("serve = %v", err)
	}
}

func TestSandboxPortForwardWaitsOutAResume(t *testing.T) {
	var mu sync.Mutex
	dials := 0
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/v1/sandboxes/" + sessionID:
			exp := time.Now().Add(10 * time.Minute)
			_ = json.NewEncoder(w).Encode(api.Sandbox{ID: sessionID, State: "paused", Token: "sbx-paused", TokenExpiresAt: &exp})
		case "/v1/sandboxes/" + sessionID + "/tcp/7":
			mu.Lock()
			dials++
			n := dials
			mu.Unlock()
			if n < 3 {
				w.Header().Set("Retry-After", "0")
				api.WriteProblem(w, api.NewProblem(http.StatusServiceUnavailable, api.CodeSandboxNotReady, "Sandbox not ready", "resuming"))
				return
			}
			up := websocket.Upgrader{Subprotocols: []string{api.SandboxTCPSubprotocol}}
			ws, err := up.Upgrade(w, r, nil)
			if err != nil {
				return
			}
			defer func() { _ = ws.Close() }()
			_, msg, err := ws.ReadMessage()
			if err == nil {
				_ = ws.WriteMessage(websocket.BinaryMessage, msg)
			}
			_, _, _ = ws.ReadMessage()
		default:
			http.NotFound(w, r)
		}
	}))
	t.Cleanup(srv.Close)
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithCancel(context.Background())
	served := make(chan error, 1)
	go func() { served <- main.SandboxPortForward(ctx, srv.URL, "fp_test_x", sessionID, 7, ln) }()
	conn, err := net.Dial("tcp", ln.Addr().String())
	if err != nil {
		t.Fatal(err)
	}
	_ = conn.SetDeadline(time.Now().Add(5 * time.Second))
	if _, err := conn.Write([]byte("hi")); err != nil {
		t.Fatal(err)
	}
	buf := make([]byte, 2)
	if _, err := io.ReadFull(conn, buf); err != nil || string(buf) != "hi" {
		t.Fatalf("echo after the resume = %q %v", buf, err)
	}
	_ = conn.Close()
	mu.Lock()
	got := dials
	mu.Unlock()
	if got != 3 {
		t.Fatalf("dials = %d, want two refusals and the tunnel", got)
	}
	cancel()
	<-served
}
