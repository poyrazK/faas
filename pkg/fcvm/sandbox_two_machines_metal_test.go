//go:build metal && linux

// adr: 20261225075804 §1 — the private call tests with the called session on
// another machine. TestMetalSandboxHost runs there: it boots the session and
// serves vmmd's gRPC API with mutual TLS. The test that names it calls
// through the gateway's own node client cache.
//
// PKI holds ca.pem, node.pem and node-key.pem (CN node-1, the host's IP) and
// caller.pem and caller-key.pem. The port after the node's takes the caller's
// orders, over the same mutual TLS.
//
//	host:   FAAS_TEST_SANDBOX_HOST_LISTEN=10.0.0.1:7443 FAAS_TEST_SANDBOX_HOST_PKI=… -test.run TestMetalSandboxHost
//	caller: FAAS_TEST_SANDBOX_HOST=10.0.0.1:7443 FAAS_TEST_SANDBOX_HOST_PKI=… -test.run 'TestMetalAppCallsSandbox|TestMetalSandboxPrivateCalls'
package fcvm_test

import (
	"bytes"
	"context"
	"crypto/tls"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"
	"google.golang.org/grpc"

	vmmdpb "github.com/onebox-faas/faas/api/proto/onebox/faas/vmmd/v1"
	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/fcvm"
	"github.com/onebox-faas/faas/pkg/gateway"
	"github.com/onebox-faas/faas/pkg/gateway/sandboxstream"
	"github.com/onebox-faas/faas/pkg/gateway/sandboxtcp"
	"github.com/onebox-faas/faas/pkg/overlay"
	"github.com/onebox-faas/faas/pkg/vmmdgrpc"
	"github.com/onebox-faas/faas/pkg/wire"
)

const (
	sandboxHostNode = "node-1"
	promptFailure   = 8 * time.Second
)

// hostedSandbox is a session that a test calls.
type hostedSandbox struct {
	Instance, SandboxID, AccountID string
	Network                        string
	PrivateDomains                 []string
}

// sandboxHost runs the called sessions, on this machine or on the one that
// FAAS_TEST_SANDBOX_HOST names.
type sandboxHost struct {
	nodes  sandboxtcp.Nodes
	do     func(t *testing.T, op string, s hostedSandbox)
	remote string
	named  func(t *testing.T, node string) *gateway.NodeClientCache
}

func newSandboxHost(t *testing.T, m *fcvm.Manager) *sandboxHost {
	t.Helper()
	remote := os.Getenv("FAAS_TEST_SANDBOX_HOST")
	if remote == "" {
		return &sandboxHost{nodes: tcpPublicNodes{serveVmmdOverGRPC(t, m)}, do: (&hostedSandboxes{m: m}).do}
	}
	config, err := wire.LoadClientTLSConfig(sandboxHostPKI("caller.pem"), sandboxHostPKI("caller-key.pem"), sandboxHostPKI("ca.pem"))
	if err != nil {
		t.Fatal(err)
	}
	gateway.SetNodeResolver(func(_ context.Context, id string) (string, bool) { return "tcp://" + remote, id == sandboxHostNode })
	named := func(t *testing.T, node string) *gateway.NodeClientCache {
		t.Helper()
		dial := func(ctx context.Context, target, name string) (*grpc.ClientConn, error) {
			return overlay.DialNode(ctx, overlay.New(target), wire.ExpectPeerCN(config, name))
		}
		cache := gateway.NewNodeClientCache(func(context.Context, string) (*grpc.ClientConn, error) {
			return nil, errors.New("a node dialed without its name")
		}, slog.Default()).WithNodeBinding(func(context.Context, string) (string, bool) { return node, true }, dial)
		t.Cleanup(func() { _ = cache.Close() })
		return cache
	}
	orders := &http.Client{Timeout: 3 * time.Minute, Transport: &http.Transport{TLSClientConfig: ordersTLS(config)}}
	t.Cleanup(orders.CloseIdleConnections)
	return &sandboxHost{nodes: named(t, sandboxHostNode), remote: remote, named: named, do: func(t *testing.T, op string, s hostedSandbox) {
		t.Helper()
		body, _ := json.Marshal(s)
		res, err := orders.Post("https://"+ordersAddr(t, remote)+"/"+op, "application/json", bytes.NewReader(body))
		if err != nil {
			t.Fatalf("%s on the other machine: %v", op, err)
		}
		defer func() { _ = res.Body.Close() }()
		if res.StatusCode != http.StatusNoContent {
			t.Fatalf("%s on the other machine: %s", op, res.Status)
		}
	}}
}

// boot starts s with its echo server until the test ends.
func (h *sandboxHost) boot(t *testing.T, s hostedSandbox) {
	t.Helper()
	t.Cleanup(func() { h.do(t, "destroy", s) }) // a boot that fails halfway too
	h.do(t, "boot", s)
}

// echo opens a connection to s's echo server through nodes and has one byte
// echoed on it.
func echo(ctx context.Context, nodes sandboxtcp.Nodes, s hostedSandbox) (net.Conn, error) {
	client, lease, ok := nodes.ClientFor(ctx, sandboxHostNode)
	if !ok {
		return nil, errors.New("no client")
	}
	conn, err := sandboxstream.Dial(ctx, client, s.Instance, s.SandboxID, tcpEchoPort, func() { _ = lease.Close() })
	if err != nil {
		_ = lease.Close()
		return nil, err
	}
	got := []byte{0}
	if _, err = conn.Write([]byte("x")); err == nil {
		_, err = io.ReadFull(conn, got)
	}
	if err == nil && got[0] != 'x' {
		err = fmt.Errorf("echoed %q", got)
	}
	if err != nil {
		_ = conn.Close()
		return nil, err
	}
	return conn, nil
}

// failures checks what a caller of s sees when s's machine goes away. Only
// another machine can.
func (h *sandboxHost) failures(t *testing.T, s hostedSandbox, refused func(t *testing.T, within time.Duration), works func() bool) {
	if h.remote == "" {
		return
	}
	recovers := func(t *testing.T) {
		t.Helper()
		begun := time.Now()
		for !works() {
			if time.Since(begun) > time.Minute {
				t.Fatal("calls still fail a minute after the machine came back")
			}
			time.Sleep(250 * time.Millisecond)
		}
		t.Logf("calls worked again after %d ms", time.Since(begun).Milliseconds())
	}
	t.Run("another machine's certificate is refused", func(t *testing.T) {
		conn, err := echo(t.Context(), h.named(t, sandboxHostNode), s)
		if err != nil {
			t.Fatalf("with the machine's own name: %v", err)
		}
		_ = conn.Close()
		if conn, err := echo(t.Context(), h.named(t, "node-2"), s); err == nil {
			_ = conn.Close()
			t.Fatal("the call went through")
		}
	})
	t.Run("vmmd is down on the session's machine", func(t *testing.T) {
		h.do(t, "node-down", hostedSandbox{})
		refused(t, promptFailure)
		h.do(t, "node-up", hostedSandbox{})
		recovers(t)
	})
	// cut drops everything to and from the machine until the returned
	// function or the test's end.
	cut := func(t *testing.T) func() {
		t.Helper()
		host, _, _ := net.SplitHostPort(h.remote)
		nft := func(script string) {
			t.Helper()
			cmd := exec.Command("nft", "-f", "-")
			cmd.Stdin = strings.NewReader(script)
			if out, err := cmd.CombinedOutput(); err != nil {
				t.Fatalf("nft: %v %s", err, out)
			}
		}
		nft("table inet faas_test_unreachable {\n" +
			"chain out { type filter hook output priority -300; ip daddr " + host + " drop\n}\n" +
			"chain in { type filter hook prerouting priority -300; ip saddr " + host + " drop\n}\n}\n")
		restored := false
		restore := func() {
			if !restored {
				restored = true
				nft("delete table inet faas_test_unreachable")
			}
		}
		t.Cleanup(restore)
		return restore
	}
	t.Run("a call that only waits ends too", func(t *testing.T) {
		conn, err := echo(t.Context(), h.named(t, sandboxHostNode), s)
		if err != nil {
			t.Fatal(err)
		}
		defer func() { _ = conn.Close() }()
		time.Sleep(time.Second) // everything sent is acknowledged
		restore := cut(t)
		begun, ended := time.Now(), make(chan error, 1)
		go func() {
			_, err := conn.Read(make([]byte, 1))
			ended <- err
		}()
		select {
		case err := <-ended:
			if err == nil {
				t.Fatal("the call got an answer")
			}
			t.Logf("ended in %s: %v", time.Since(begun).Round(time.Millisecond), err)
		case <-time.After(wire.NodeUnackedLimit + 5*time.Second):
			t.Fatal("the call still waits")
		}
		restore()
		recovers(t)
	})
	t.Run("the session's machine is unreachable", func(t *testing.T) {
		restore := cut(t)
		// The first call finds the open connection dead, the next one only
		// has to fail to reconnect.
		refused(t, wire.NodeUnackedLimit+5*time.Second)
		refused(t, wire.NodeConnectTimeout+3*time.Second)
		restore()
		recovers(t)
	})
}

// hostedSandboxes carries out a caller's orders on m.
type hostedSandboxes struct {
	m      *fcvm.Manager
	booted map[string]fcvm.SandboxWakeRequest
}

func (h *hostedSandboxes) do(t *testing.T, op string, s hostedSandbox) {
	t.Helper()
	ctx := context.Background()
	switch req := h.booted[s.Instance]; op {
	case "boot":
		req = fcvm.SandboxWakeRequest{Instance: s.Instance, SandboxID: s.SandboxID, AccountID: s.AccountID, Plan: api.PlanPro,
			Network: s.Network, PrivateDomains: s.PrivateDomains, BaseKey: os.Getenv("FAAS_TEST_AGENT_RUN_BASE"), LayerKey: fcvm.SandboxRootLayerForTest(t),
			VcpuCount: 1, MemSizeMiB: fcvm.MetalSandboxMemMiBForTest(t), CPUMillicores: 1000}
		if _, err := h.m.WakeSandbox(ctx, req); err != nil {
			t.Fatalf("boot %s: %v", s.Instance, err)
		}
		if h.booted == nil {
			h.booted = map[string]fcvm.SandboxWakeRequest{}
		}
		h.booted[s.Instance] = req
		startGuestEcho(t, h.m, s.Instance, s.SandboxID)
	case "pause":
		out, kept, err := h.m.PauseSandbox(ctx, fcvm.SandboxPause{Instance: s.Instance, SandboxID: s.SandboxID, AccountID: s.AccountID, CaptureID: uuid.NewString()})
		if err != nil || kept {
			t.Fatalf("pause: %v (vm kept %v)", err, kept)
		}
		req.Snapshot, req.SessionCapture = out.Snapshot, true
		h.booted[s.Instance] = req
	case "resume":
		if got, err := h.m.WakeSandbox(ctx, req); err != nil || got.Method != fcvm.WakeRestore {
			t.Fatalf("resume: %+v, %v", got, err)
		}
	case "destroy":
		_ = h.m.Destroy(ctx, s.Instance)
		delete(h.booted, s.Instance)
	default:
		t.Fatalf("unknown order %q", op)
	}
}

// TestMetalSandboxHost hosts sessions for a caller on another machine until
// FAAS_TEST_SANDBOX_HOST_FOR (30 minutes unless set) passes or it is told to stop.
func TestMetalSandboxHost(t *testing.T) {
	addr, kernel, base := os.Getenv("FAAS_TEST_SANDBOX_HOST_LISTEN"), os.Getenv("FAAS_TEST_KERNEL"), os.Getenv("FAAS_TEST_AGENT_RUN_BASE")
	if addr == "" || kernel == "" || base == "" {
		t.Skip("set FAAS_TEST_SANDBOX_HOST_LISTEN, FAAS_TEST_KERNEL and FAAS_TEST_AGENT_RUN_BASE")
	}
	life := 30 * time.Minute
	if v := os.Getenv("FAAS_TEST_SANDBOX_HOST_FOR"); v != "" {
		var err error
		if life, err = time.ParseDuration(v); err != nil {
			t.Fatal(err)
		}
	}
	fcvm.WithCgroupRootAtForTest(t, "/sys/fs/cgroup")
	m, _ := pausableManager(t, kernel, base)
	config, err := wire.LoadServerTLSConfig(sandboxHostPKI("node.pem"), sandboxHostPKI("node-key.pem"), sandboxHostPKI("ca.pem"))
	if err != nil {
		t.Fatal(err)
	}
	impl := vmmdgrpc.New(acceptanceSignalAdapter{m}, nil, os.Getenv("FAAS_TEST_FC_VERSION"), slog.Default())
	var server *grpc.Server
	up := func() {
		ln, err := net.Listen("tcp", addr)
		if err != nil {
			t.Fatal(err)
		}
		server = grpc.NewServer(append(wire.ServerCredsOrEmpty(config), vmmdgrpc.StreamWorkers())...)
		vmmdpb.RegisterVmmdServer(server, impl)
		go func(s *grpc.Server) { _ = s.Serve(ln) }(server)
	}
	up()
	t.Cleanup(func() { server.Stop() })

	// Orders run on the test's goroutine, so a failed one ends the test and
	// the caller sees its order fail.
	type order struct {
		op   string
		s    hostedSandbox
		done chan struct{}
	}
	orders, over := make(chan order), make(chan struct{})
	ln, err := tls.Listen("tcp", ordersAddr(t, addr), ordersTLS(config))
	if err != nil {
		t.Fatal(err)
	}
	web := &http.Server{ReadHeaderTimeout: 10 * time.Second, Handler: http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		o := order{op: strings.TrimPrefix(r.URL.Path, "/"), done: make(chan struct{})}
		raw, _ := io.ReadAll(io.LimitReader(r.Body, 64<<10))
		if json.Unmarshal(raw, &o.s) != nil {
			http.Error(w, "bad order", http.StatusBadRequest)
			return
		}
		select {
		case orders <- o:
		case <-over:
			http.Error(w, "the host is over", http.StatusGone)
			return
		}
		select {
		case <-o.done:
			w.WriteHeader(http.StatusNoContent)
		case <-over:
			http.Error(w, "the order failed", http.StatusInternalServerError)
		}
	})}
	go func() { _ = web.Serve(ln) }()
	t.Cleanup(func() {
		close(over)
		ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		_ = web.Shutdown(ctx)
	})
	hosted := &hostedSandboxes{m: m}
	t.Cleanup(func() {
		for instance := range hosted.booted {
			_ = m.Destroy(context.Background(), instance)
		}
	})
	fmt.Println("HOST READY", addr)
	end := time.After(life)
	for {
		select {
		case <-end:
			t.Log("time is up")
			return
		case o := <-orders:
			t.Logf("order: %s %s", o.op, o.s.Instance)
			switch o.op {
			case "stop":
				close(o.done)
				return
			case "node-down":
				server.Stop()
			case "node-up":
				up()
			default:
				hosted.do(t, o.op, o.s)
			}
			close(o.done)
		}
	}
}

func sandboxHostPKI(name string) string {
	return filepath.Join(os.Getenv("FAAS_TEST_SANDBOX_HOST_PKI"), name)
}

// ordersTLS is config for HTTP/1.1, which net/http serves on a plain listener.
func ordersTLS(config *tls.Config) *tls.Config {
	out := config.Clone()
	out.NextProtos = []string{"http/1.1"}
	return out
}

// ordersAddr is the port after the node's.
func ordersAddr(t *testing.T, node string) string {
	t.Helper()
	host, port, err := net.SplitHostPort(node)
	if err != nil {
		t.Fatal(err)
	}
	n, err := strconv.Atoi(port)
	if err != nil {
		t.Fatal(err)
	}
	return net.JoinHostPort(host, strconv.Itoa(n+1))
}
