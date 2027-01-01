package main

// adr: 989 — amendment 1: what an app sees while no gateway answers.

import (
	"bytes"
	"context"
	"errors"
	"io"
	"net"
	"net/http"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func unixConnPair(t *testing.T) (net.Conn, net.Conn) {
	t.Helper()
	ln, err := net.Listen("unix", filepath.Join(shortSocketDir(t), "pair.sock"))
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = ln.Close() }()
	accepted := make(chan net.Conn, 1)
	go func() {
		conn, _ := ln.Accept()
		accepted <- conn
	}()
	client, err := net.Dial("unix", ln.Addr().String())
	if err != nil {
		t.Fatal(err)
	}
	server := <-accepted
	t.Cleanup(func() { _ = client.Close(); _ = server.Close() })
	return client, server
}

// waitUntilRead lets the read-ahead take what the app has sent.
const waitUntilRead = 50 * time.Millisecond

func TestWaitOutboundRelayKeepsTheRequest(t *testing.T) {
	big := strings.Repeat("x", 2*outboundRelayReadAhead)
	for _, tc := range []struct{ name, request string }{
		{"nothing sent yet", ""},
		{"a small request", "POST / HTTP/1.1\r\n\r\n"},
		{"more than the read-ahead", big},
	} {
		t.Run(tc.name, func(t *testing.T) {
			app, guest := unixConnPair(t)
			_, upstream := unixConnPair(t)
			sent, answered := make(chan struct{}), make(chan struct{})
			go func() {
				defer close(sent)
				_, _ = io.WriteString(app, tc.request)
				<-answered
				_, _ = io.WriteString(app, " and more")
				_ = app.(*net.UnixConn).CloseWrite()
			}()
			got, from, err := waitOutboundRelay(t.Context(), func(context.Context) (net.Conn, error) {
				time.Sleep(waitUntilRead)
				return upstream, nil
			}, guest)
			if err != nil || got != upstream {
				t.Fatalf("wait = %v, %v", got, err)
			}
			close(answered)
			read, err := io.ReadAll(from)
			if err != nil || string(read) != tc.request+" and more" {
				t.Fatalf("the gateway got %d bytes, %v; want %d", len(read), err, len(tc.request)+9)
			}
			<-sent
		})
	}
}

func TestWaitOutboundRelayDropsAnAbandonedRequest(t *testing.T) {
	for _, late := range []bool{false, true} {
		app, guest := unixConnPair(t)
		_, upstream := unixConnPair(t)
		_, _ = io.WriteString(app, "POST / HTTP/1.1\r\n\r\n")
		_ = app.Close()
		conn, _, err := waitOutboundRelay(t.Context(), func(ctx context.Context) (net.Conn, error) {
			<-ctx.Done()
			if late { // the gateway answered just as the app left
				return upstream, nil
			}
			return nil, ctx.Err()
		}, guest)
		if conn != nil || !errors.Is(err, errOutboundRelayGuestGone) {
			t.Fatalf("late=%v: wait = %v, %v; want the request dropped", late, conn, err)
		}
		if _, err := upstream.Write([]byte("x")); late && !errors.Is(err, net.ErrClosed) {
			t.Fatalf("the gateway connection stayed open: %v", err)
		}
	}
}

func TestOutboundRelayWaitersLeaveRoom(t *testing.T) {
	var w outboundRelayWaiters
	for range outboundRelayWaitersPerInstance {
		if !w.enter("a") {
			t.Fatal("refused below the limit")
		}
	}
	if w.enter("a") {
		t.Fatal("one instance may take every stream")
	}
	if !w.enter("b") {
		t.Fatal("a busy instance blocks another")
	}
	w.leave("b")
	for range outboundRelayWaitersPerInstance {
		w.leave("a")
	}
	if w.total != 0 || len(w.byInstance) != 0 || !w.enter("a") {
		t.Fatalf("left behind: %d, %v", w.total, w.byInstance)
	}
}

// A client that is still sending a large body reads the 503, not a reset,
// also when part of the request was read ahead.
func TestOutboundRelayUnavailableAnswersALargeRequest(t *testing.T) {
	app, guest := unixConnPair(t)
	answered := make(chan struct{})
	go func() {
		defer close(answered)
		_, from, _ := waitOutboundRelay(t.Context(), func(context.Context) (net.Conn, error) {
			time.Sleep(waitUntilRead)
			return nil, errors.New("down")
		}, guest)
		writeOutboundRelayUnavailable(guest, from, outboundRelayNoAnswer)
		_ = guest.Close()
	}()
	client := &http.Client{Transport: &http.Transport{DialContext: func(context.Context, string, string) (net.Conn, error) { return app, nil }}}
	response, err := client.Post("http://relay/i/llm/v1/messages", "application/json", bytes.NewReader(make([]byte, 4<<20)))
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = response.Body.Close() }()
	body, err := io.ReadAll(response.Body)
	if err != nil || response.StatusCode != http.StatusServiceUnavailable || !strings.Contains(string(body), "safe to retry") {
		t.Fatalf("got %d %q, %v", response.StatusCode, body, err)
	}
	<-answered
}
