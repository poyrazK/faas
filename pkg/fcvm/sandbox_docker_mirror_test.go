// adr: 20261207161113 §6 — a Docker session's lease gets the Docker Hub
// cache's vsock port, docker_start offers the cache only when vmmd serves
// one, and the port refuses every other lease.
package fcvm

import (
	"bufio"
	"context"
	"io"
	"net"
	"net/http"
	"strings"
	"testing"
	"time"
)

// A networked Docker session gets the cache when vmmd serves it. A session
// in network mode none is offline: no cache port and no mirror, since the
// cache fetches from the host (ADR-20261207161113 §1).
func TestDockerSessionIsOfferedTheCacheOnlyWhenServed(t *testing.T) {
	for _, tc := range []struct {
		served, offline bool
	}{{false, false}, {true, false}, {true, true}} {
		vmm := &dockerGuestVMM{fakeVMM: &fakeVMM{}}
		m := newTestManager(&fakeInputRunner{}, vmm)
		m.sandboxDockerMirror = tc.served
		req := registriesSandboxWake("sbx-mirror")
		if tc.offline {
			req = browserWake("sbx-mirror")
			req.Browser = false
		}
		req.Docker = true
		if _, err := m.WakeSandbox(t.Context(), req); err != nil {
			t.Fatalf("WakeSandbox: %v", err)
		}
		m.mu.Lock()
		lease := m.live["sbx-mirror"].Lease
		m.mu.Unlock()
		_ = m.Destroy(context.Background(), "sbx-mirror")
		if lease.sandboxDocker == tc.offline {
			t.Fatalf("%+v: lease marked for the cache port = %v", tc, lease.sandboxDocker)
		}
		vmm.mu.Lock()
		mirror := vmm.mirror
		vmm.mu.Unlock()
		want := tc.served && !tc.offline
		if len(mirror) != 1 || mirror[0] != want {
			t.Fatalf("%+v: docker_start registry_mirror %v, want %v", tc, mirror, want)
		}
	}
}

func TestDockerMirrorPortServesOnlyDockerLeases(t *testing.T) {
	ln := newHandoffListener()
	t.Cleanup(func() { _ = ln.Close() })
	srv := &http.Server{Handler: http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, _ = io.WriteString(w, "cache:"+r.URL.Path)
	}), ReadHeaderTimeout: time.Second}
	go func() { _ = srv.Serve(ln) }()
	t.Cleanup(func() { _ = srv.Close() })

	if kind, err := serveSandboxDockerMirror(ln, newMirrorBudget(1, 1), Lease{Instance: "app"}, nil); kind != "refused" || err == nil {
		t.Fatalf("a lease without Docker: %q %v", kind, err)
	}
	host, guest := net.Pipe()
	result := make(chan error, 1)
	go func() {
		_, err := serveSandboxDockerMirror(ln, newMirrorBudget(1, 1), Lease{Instance: "sbx", AccountID: "acct", sandboxDocker: true}, host)
		result <- err
	}()
	if _, err := io.WriteString(guest, "GET /v2/ HTTP/1.1\r\nHost: mirror\r\nConnection: close\r\n\r\n"); err != nil {
		t.Fatal(err)
	}
	resp, err := http.ReadResponse(bufio.NewReader(guest), nil)
	if err != nil {
		t.Fatal(err)
	}
	body, _ := io.ReadAll(resp.Body)
	_ = resp.Body.Close()
	if !strings.Contains(string(body), "cache:/v2/") {
		t.Fatalf("answer %q", body)
	}
	select {
	case err := <-result:
		if err != nil {
			t.Fatalf("serve: %v", err)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("the receiver did not return after the server closed the stream")
	}
}

// One session, and one account across its sessions, cannot hold more of the
// cache's streams than its budget, so a tenant cannot starve its neighbours.
func TestDockerMirrorBudgetIsPerSessionAndPerAccount(t *testing.T) {
	b := newMirrorBudget(2, 3)
	if !b.take("a1", "acct") || !b.take("a1", "acct") {
		t.Fatal("a session cannot take its budget")
	}
	if b.take("a1", "acct") {
		t.Fatal("a session took more than its per-session budget")
	}
	if !b.take("a2", "acct") {
		t.Fatal("a second session of the account cannot take a stream")
	}
	if b.take("a3", "acct") {
		t.Fatal("an account took more than its per-account budget")
	}
	if !b.take("b1", "other") {
		t.Fatal("another account is starved by the first")
	}
	b.give("a1", "acct")
	if !b.take("a3", "acct") {
		t.Fatal("a returned stream is not reusable")
	}

	ln := newHandoffListener()
	t.Cleanup(func() { _ = ln.Close() })
	full := newMirrorBudget(1, 1)
	full.take("sbx", "acct")
	if kind, err := serveSandboxDockerMirror(ln, full, Lease{Instance: "sbx", AccountID: "acct", sandboxDocker: true}, nil); kind != "overload" || err == nil {
		t.Fatalf("a stream over budget: %q %v", kind, err)
	}
}
