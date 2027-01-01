package sandboxprivate_test

import (
	"bytes"
	"io"
	"net"
	"testing"

	"github.com/onebox-faas/faas/pkg/sandboxprivate"
)

func header() sandboxprivate.Header {
	return sandboxprivate.Header{SandboxID: "6f3c0e0e-3f0a-4a51-9a63-4a8b4b6f0001", AccountID: "6f3c0e0e-3f0a-4a51-9a63-4a8b4b6f0002",
		NodeID: "node-a", Instance: "sandbox-vm", Name: "billing.internal", Port: 80}
}

func TestHeaderRoundTripLeavesTheBody(t *testing.T) {
	var b bytes.Buffer
	if err := sandboxprivate.WriteHeader(&b, header()); err != nil {
		t.Fatal(err)
	}
	b.WriteString("GET / HTTP/1.1")
	got, err := sandboxprivate.ReadHeader(&b)
	if err != nil || got != header() {
		t.Fatalf("got %+v, %v", got, err)
	}
	if b.String() != "GET / HTTP/1.1" {
		t.Fatalf("left %q", b.String())
	}
}

// adr: 20261230130000 §2
func TestHeaderOfAnAgentRun(t *testing.T) {
	want := header()
	want.SandboxID, want.AgentRunID = "", want.SandboxID
	var b bytes.Buffer
	if err := sandboxprivate.WriteHeader(&b, want); err != nil {
		t.Fatal(err)
	}
	if got, err := sandboxprivate.ReadHeader(&b); err != nil || got != want {
		t.Fatalf("got %+v, %v", got, err)
	}
}

func TestHeaderRefusesAnIncompleteCaller(t *testing.T) {
	for name, change := range map[string]func(*sandboxprivate.Header){
		"session":         func(h *sandboxprivate.Header) { h.SandboxID = "" },
		"session and run": func(h *sandboxprivate.Header) { h.AgentRunID = h.SandboxID },
		"run":             func(h *sandboxprivate.Header) { h.SandboxID, h.AgentRunID = "", "x" },
		"account":         func(h *sandboxprivate.Header) { h.AccountID = "x" },
		"node":            func(h *sandboxprivate.Header) { h.NodeID = "" },
		"instance":        func(h *sandboxprivate.Header) { h.Instance = "" },
		"name":            func(h *sandboxprivate.Header) { h.Name = "example.com" },
		"port":            func(h *sandboxprivate.Header) { h.Port = 0 },
	} {
		h := header()
		change(&h)
		if err := sandboxprivate.WriteHeader(io.Discard, h); err == nil {
			t.Errorf("%s: written", name)
		}
	}
	if _, err := sandboxprivate.ReadHeader(bytes.NewReader([]byte{0xff, 0xff, '{'})); err == nil {
		t.Error("an oversized header was read")
	}
}

func TestSpliceEndsBothSides(t *testing.T) {
	guest, a := net.Pipe()
	b, app := net.Pipe()
	done := make(chan struct{})
	go func() { sandboxprivate.Splice(a, b); close(done) }()
	go func() { _, _ = guest.Write([]byte("ping")) }()
	buf := make([]byte, 4)
	if _, err := io.ReadFull(app, buf); err != nil || string(buf) != "ping" {
		t.Fatalf("got %q, %v", buf, err)
	}
	_ = guest.Close()
	<-done
	if _, err := app.Read(buf); err == nil {
		t.Fatal("the app side stayed open")
	}
}
