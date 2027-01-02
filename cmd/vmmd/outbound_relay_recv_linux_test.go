//go:build linux

package main

// adr: 989 — vmmd splices relay bytes without interpreting them.

import (
	"io"
	"net"
	"strings"
	"testing"
	"time"
)

func TestSpliceOutboundRelayPropagatesBytesAndHalfClose(t *testing.T) {
	guestApp, guestHost := unixConnPair(t)
	outboundd, upstream := unixConnPair(t)
	done := make(chan struct{})
	go func() {
		spliceOutboundRelayReaders(guestHost, upstream, guestHost, upstream)
		close(done)
	}()
	request := "POST /i/llm/v1/messages HTTP/1.1\r\n\r\n"
	if _, err := io.WriteString(guestApp, request); err != nil {
		t.Fatal(err)
	}
	_ = guestApp.(*net.UnixConn).CloseWrite()
	got, err := io.ReadAll(outboundd)
	if err != nil || string(got) != request {
		t.Fatalf("outboundd read %q, %v", got, err)
	}
	if _, err := io.WriteString(outboundd, "HTTP/1.1 200 OK\r\n\r\nstream"); err != nil {
		t.Fatal(err)
	}
	_ = outboundd.Close()
	response, err := io.ReadAll(guestApp)
	if err != nil || string(response) != "HTTP/1.1 200 OK\r\n\r\nstream" {
		t.Fatalf("guest read %q, %v", response, err)
	}
	select {
	case <-done:
	case <-time.After(3 * time.Second):
		t.Fatal("splice did not finish after both directions closed")
	}
}

// The guest's side never ends by itself once the app is gone: Firecracker
// passes no half-close on (ADR-989 am. 2).
func TestSpliceOutboundRelayEndsWhenOutbounddCloses(t *testing.T) {
	guestApp, guestHost := unixConnPair(t)
	outboundd, upstream := unixConnPair(t)
	done := make(chan struct{})
	go func() {
		spliceOutboundRelayReaders(guestHost, upstream, guestHost, upstream)
		close(done)
	}()
	if _, err := io.WriteString(outboundd, "answer"); err != nil {
		t.Fatal(err)
	}
	_ = outboundd.Close()
	_ = guestApp.SetReadDeadline(time.Now().Add(3 * time.Second))
	if got, err := io.ReadAll(guestApp); err != nil || string(got) != "answer" {
		t.Fatalf("guest read %q, %v", got, err)
	}
	select {
	case <-done:
	case <-time.After(3 * time.Second):
		t.Fatal("the splice waits for the guest after outboundd closed")
	}
}

// A node without workload identity answers the app's request with a 503
// problem instead of silently closing the relay connection.
func TestOutboundRelayUnconfiguredAnswers503(t *testing.T) {
	app, host := unixConnPair(t)
	defer func() { _ = app.Close() }()
	done := make(chan struct{})
	go func() {
		defer close(done)
		writeOutboundRelayUnavailable(host, host, outboundRelayNoIdentity)
		_ = host.Close()
	}()
	if _, err := io.WriteString(app, "POST /v1/outbound/x HTTP/1.1\r\nHost: relay\r\nContent-Length: 2\r\n\r\n{}"); err != nil {
		t.Fatal(err)
	}
	_ = app.SetReadDeadline(time.Now().Add(5 * time.Second))
	reply, err := io.ReadAll(app)
	if err != nil {
		t.Fatal(err)
	}
	<-done
	got := string(reply)
	if !strings.HasPrefix(got, "HTTP/1.1 503 ") || !strings.Contains(got, `"code":"outbound_relay_unavailable"`) || !strings.Contains(got, "workload identity") {
		t.Fatalf("reply = %q", got)
	}
}
