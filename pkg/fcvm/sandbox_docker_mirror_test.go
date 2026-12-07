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

func TestDockerSessionIsOfferedTheCacheOnlyWhenServed(t *testing.T) {
	for _, served := range []bool{false, true} {
		vmm := &dockerGuestVMM{fakeVMM: &fakeVMM{}}
		m := newTestManager(&fakeInputRunner{}, vmm)
		m.sandboxDockerMirror = served
		req := browserWake("sbx-mirror")
		req.Docker = true
		if _, err := m.WakeSandbox(t.Context(), req); err != nil {
			t.Fatalf("WakeSandbox: %v", err)
		}
		m.mu.Lock()
		lease := m.live["sbx-mirror"].Lease
		m.mu.Unlock()
		_ = m.Destroy(context.Background(), "sbx-mirror")
		if !lease.sandboxDocker {
			t.Fatal("a Docker session's lease is not marked for the cache port")
		}
		vmm.mu.Lock()
		mirror := vmm.mirror
		vmm.mu.Unlock()
		if len(mirror) != 1 || mirror[0] != served {
			t.Fatalf("served=%v: docker_start registry_mirror %v", served, mirror)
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

	if kind, err := serveSandboxDockerMirror(ln, Lease{Instance: "app"}, nil); kind != "refused" || err == nil {
		t.Fatalf("a lease without Docker: %q %v", kind, err)
	}
	host, guest := net.Pipe()
	result := make(chan error, 1)
	go func() {
		_, err := serveSandboxDockerMirror(ln, Lease{Instance: "sbx", sandboxDocker: true}, host)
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
