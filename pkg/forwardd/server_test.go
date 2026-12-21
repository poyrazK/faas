package forwardd_test

// adr: 20261017 connection survival, §1 forwardd (P2)

import (
	"bufio"
	"context"
	"errors"
	"io"
	"net"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/prometheus/client_golang/prometheus"
	"google.golang.org/grpc"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/credentials/insecure"
	"google.golang.org/grpc/status"
	"google.golang.org/grpc/test/bufconn"

	forwardpb "github.com/onebox-faas/faas/api/proto/onebox/faas/forward/v1"
	vmmdpb "github.com/onebox-faas/faas/api/proto/onebox/faas/vmmd/v1"
	"github.com/onebox-faas/faas/pkg/bridgeregistry"
	"github.com/onebox-faas/faas/pkg/forwardd"
	"github.com/onebox-faas/faas/pkg/instancebridge"
	"github.com/onebox-faas/faas/pkg/wire"
)

const (
	instance = "i1"
	wakeID   = "w1"
	gen      = "i1-100-1"
	bridgeID = 20001
)

type fixture struct {
	client  forwardpb.ForwarderClient
	reg     *prometheus.Registry
	server  *forwardd.Server
	peerUID int
	sock    string
	// registry and entry are the fixture's registry writer and entry.
	registry *bridgeregistry.Writer
	entry    bridgeregistry.Entry
	// bridge answers the bridge socket's HTTP/2 requests.
	bridge atomic.Pointer[http.Handler]
}

// newFixture serves a session bridge for guests on 127.0.0.1, registers it
// for (instance, wakeID) and returns a Forwarder client over bufconn.
func newFixture(t *testing.T) *fixture {
	t.Helper()
	root, err := os.MkdirTemp("", "fwd")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.RemoveAll(root) })
	sockDir := filepath.Join(root, gen)
	if err := os.Mkdir(sockDir, 0o700); err != nil {
		t.Fatal(err)
	}
	sock := filepath.Join(sockDir, "http.sock")
	ln, err := net.Listen("unix", sock)
	if err != nil {
		t.Fatal(err)
	}
	f := &fixture{reg: prometheus.NewRegistry(), peerUID: bridgeID, sock: sock}
	ctx, cancel := context.WithCancel(context.Background())
	var d net.Dialer
	httpLn := instancebridge.Split(ctx, ln, &instancebridge.Sessions{GuestIP: "127.0.0.1", Dial: d.DialContext})
	var protocols http.Protocols
	protocols.SetUnencryptedHTTP2(true)
	srv := &http.Server{ReadHeaderTimeout: time.Second, Protocols: &protocols,
		Handler: http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			if h := f.bridge.Load(); h != nil {
				(*h).ServeHTTP(w, r)
				return
			}
			http.NotFound(w, r)
		})}
	go func() { _ = srv.Serve(httpLn) }()
	t.Cleanup(func() { cancel(); _ = srv.Close() })

	w := bridgeregistry.NewWriter(root, -1)
	f.registry = w
	f.entry = bridgeregistry.Entry{
		Format: bridgeregistry.FormatVersion, Instance: instance, WakeID: wakeID, Generation: gen,
		Socket: sock, HTTPPort: 8080, BridgeUID: bridgeID, Protocol: bridgeregistry.Protocol, Unit: "faas-ibridge-" + gen + ".service",
	}
	if err := w.Put(f.entry); err != nil {
		t.Fatal(err)
	}

	f.server = forwardd.New(root, nil, forwardd.NewMetrics(f.reg))
	f.server.SetPeerUID(func(*net.UnixConn) (int, error) { return f.peerUID, nil })
	lis := bufconn.Listen(1 << 20)
	gsrv := grpc.NewServer()
	forwardpb.RegisterForwarderServer(gsrv, f.server)
	go func() { _ = gsrv.Serve(lis) }()
	t.Cleanup(gsrv.Stop)
	conn, err := grpc.NewClient("passthrough:///bufnet",
		grpc.WithContextDialer(func(context.Context, string) (net.Conn, error) { return lis.Dial() }),
		grpc.WithTransportCredentials(insecure.NewCredentials()))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = conn.Close() })
	f.client = forwardpb.NewForwarderClient(conn)
	return f
}

func tcpGuest(t *testing.T, serve func(net.Conn)) uint32 {
	t.Helper()
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = ln.Close() })
	go func() {
		for {
			c, err := ln.Accept()
			if err != nil {
				return
			}
			go func() { defer c.Close(); serve(c) }()
		}
	}()
	return uint32(ln.Addr().(*net.TCPAddr).Port)
}

func openTCP(t *testing.T, f *fixture, wake string, port uint32) (grpc.BidiStreamingClient[vmmdpb.ForwardTCPRequest, vmmdpb.ForwardTCPResponse], *vmmdpb.ForwardTCPResponseInit) {
	t.Helper()
	stream, err := f.client.ForwardTCPStream(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	if err := stream.Send(&vmmdpb.ForwardTCPRequest{Frame: &vmmdpb.ForwardTCPRequest_Init{Init: &vmmdpb.ForwardTCPRequestInit{
		Instance: instance, WakeId: wake, Port: port,
	}}}); err != nil {
		t.Fatal(err)
	}
	resp, err := stream.Recv()
	if err != nil {
		return stream, &vmmdpb.ForwardTCPResponseInit{Error: err.Error()}
	}
	return stream, resp.GetInit()
}

// A TCP stream reaches the guest through the bridge the registry names.
func TestForwardTCPThroughRegistryBridge(t *testing.T) {
	f := newFixture(t)
	port := tcpGuest(t, func(c net.Conn) {
		body, _ := io.ReadAll(c)
		_, _ = c.Write([]byte("echo:" + string(body)))
	})
	stream, init := openTCP(t, f, wakeID, port)
	if init.GetError() != "" {
		t.Fatalf("init error: %s", init.GetError())
	}
	if err := stream.Send(&vmmdpb.ForwardTCPRequest{Frame: &vmmdpb.ForwardTCPRequest_BodyChunk{BodyChunk: []byte("hi")}}); err != nil {
		t.Fatal(err)
	}
	if err := stream.CloseSend(); err != nil {
		t.Fatal(err)
	}
	var got strings.Builder
	for {
		resp, err := stream.Recv()
		if errors.Is(err, io.EOF) {
			break
		}
		if err != nil {
			t.Fatalf("recv: %v", err)
		}
		got.Write(resp.GetBodyChunk())
	}
	if got.String() != "echo:hi" {
		t.Fatalf("got %q", got.String())
	}
}

// Instance ids are reused across wakes: another wake's stream is NotFound,
// the gateway's stale target, and never reaches this wake's bridge.
func TestForwardTCPOtherWakeIsNotFound(t *testing.T) {
	f := newFixture(t)
	port := tcpGuest(t, func(net.Conn) { t.Error("guest reached for another wake") })
	stream, init := openTCP(t, f, "w-old", port)
	if !strings.Contains(init.GetError(), "no bridge for this wake") {
		t.Fatalf("init error %q", init.GetError())
	}
	if _, err := stream.Recv(); status.Code(err) != codes.NotFound {
		t.Fatalf("status %v, want NotFound", err)
	}
	if got := failures(t, f, "not_found"); got != 1 {
		t.Fatalf("not_found failures %v", got)
	}
}

// A socket whose peer is not the entry's bridge uid is refused before any
// byte is sent.
func TestForwardTCPRefusesWrongBridgePeer(t *testing.T) {
	f := newFixture(t)
	f.peerUID = bridgeID + 1
	port := tcpGuest(t, func(net.Conn) { t.Error("guest reached through a foreign peer") })
	stream, init := openTCP(t, f, wakeID, port)
	if !strings.Contains(init.GetError(), "peer") {
		t.Fatalf("init error %q", init.GetError())
	}
	if _, err := stream.Recv(); status.Code(err) != codes.Unavailable {
		t.Fatalf("status %v, want Unavailable", err)
	}
	if got := failures(t, f, "refused"); got != 1 {
		t.Fatalf("refused failures %v", got)
	}
}

// A UDP stream carries datagrams both ways with their boundaries.
func TestForwardUDPThroughRegistryBridge(t *testing.T) {
	f := newFixture(t)
	pc, err := net.ListenPacket("udp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = pc.Close() })
	go func() {
		buf := make([]byte, 2048)
		for {
			n, addr, err := pc.ReadFrom(buf)
			if err != nil {
				return
			}
			_, _ = pc.WriteTo(append([]byte("echo:"), buf[:n]...), addr)
		}
	}()
	stream, err := f.client.ForwardUDPStream(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	if err := stream.Send(&vmmdpb.ForwardUDPRequest{Frame: &vmmdpb.ForwardUDPRequest_Init{Init: &vmmdpb.ForwardUDPRequestInit{
		Instance: instance, WakeId: wakeID, Port: uint32(pc.LocalAddr().(*net.UDPAddr).Port),
	}}}); err != nil {
		t.Fatal(err)
	}
	if resp, err := stream.Recv(); err != nil || resp.GetInit() == nil || resp.GetInit().GetError() != "" {
		t.Fatalf("init: %v %v", resp, err)
	}
	for _, msg := range []string{"one", "two"} {
		if err := stream.Send(&vmmdpb.ForwardUDPRequest{Frame: &vmmdpb.ForwardUDPRequest_Datagram{Datagram: []byte(msg)}}); err != nil {
			t.Fatal(err)
		}
		resp, err := stream.Recv()
		if err != nil {
			t.Fatal(err)
		}
		if got := string(resp.GetDatagram()); got != "echo:"+msg {
			t.Fatalf("datagram %q", got)
		}
	}
}

// A raw upgrade's head comes back as the init frame, the rest as body.
func TestForwardRawThroughRegistryBridge(t *testing.T) {
	forwardd.AllowRaw(t)
	f := newFixture(t)
	port := tcpGuest(t, func(c net.Conn) {
		_, _ = bufio.NewReader(c).ReadString('\n')
		_, _ = io.WriteString(c, "HTTP/1.1 101 Switching Protocols\r\nUpgrade: websocket\r\n\r\nhello")
	})
	stream, err := f.client.ForwardRawStream(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	if err := stream.Send(&vmmdpb.ForwardRawRequest{Frame: &vmmdpb.ForwardRawRequest_Init{Init: &vmmdpb.ForwardRawRequestInit{
		Instance: instance, WakeId: wakeID, Port: port,
	}}}); err != nil {
		t.Fatal(err)
	}
	_ = stream.Send(&vmmdpb.ForwardRawRequest{Frame: &vmmdpb.ForwardRawRequest_BodyChunk{BodyChunk: []byte("GET /ws HTTP/1.1\r\nUpgrade: websocket\r\n\r\n")}})
	_ = stream.CloseSend()
	first, err := stream.Recv()
	if err != nil || first.GetInit().GetStatus() != 101 || first.GetInit().GetError() != "" {
		t.Fatalf("init = %v, %v", first, err)
	}
	var got []byte
	for {
		frame, err := stream.Recv()
		if errors.Is(err, io.EOF) {
			break
		}
		if err != nil {
			t.Fatalf("recv: %v", err)
		}
		got = append(got, frame.GetBodyChunk()...)
	}
	if string(got) != "hello" {
		t.Fatalf("body = %q", got)
	}
}

// Sealed edge secret headers open only in vmmd: forwardd refuses the
// stream before any byte reaches the guest.
func TestForwardRawRefusesSealedEdgeHeaders(t *testing.T) {
	f := newFixture(t)
	port := tcpGuest(t, func(net.Conn) { t.Error("guest reached with sealed headers") })
	stream, err := f.client.ForwardRawStream(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	if err := stream.Send(&vmmdpb.ForwardRawRequest{Frame: &vmmdpb.ForwardRawRequest_Init{Init: &vmmdpb.ForwardRawRequestInit{
		Instance: instance, WakeId: wakeID, Port: port, EdgeSecretHeaders: []*vmmdpb.EdgeSecretHeader{{Name: "X-Key"}},
	}}}); err != nil {
		t.Fatal(err)
	}
	if _, err := stream.Recv(); status.Code(err) != codes.FailedPrecondition {
		t.Fatalf("status %v, want FailedPrecondition", err)
	}
}

// Requests without a wake id cannot be bound to an incarnation.
func TestForwardRequiresWakeID(t *testing.T) {
	f := newFixture(t)
	stream, err := f.client.ForwardUDPStream(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	if err := stream.Send(&vmmdpb.ForwardUDPRequest{Frame: &vmmdpb.ForwardUDPRequest_Init{Init: &vmmdpb.ForwardUDPRequestInit{Instance: instance, Port: 53}}}); err != nil {
		t.Fatal(err)
	}
	if _, err := stream.Recv(); status.Code(err) != codes.InvalidArgument {
		t.Fatalf("status %v, want InvalidArgument", err)
	}
}

func failures(t *testing.T, f *fixture, reason string) float64 {
	t.Helper()
	families, err := f.reg.Gather()
	if err != nil {
		t.Fatal(err)
	}
	for _, fam := range families {
		if fam.GetName() != "forwardd_bridge_connect_failures_total" {
			continue
		}
		for _, m := range fam.GetMetric() {
			for _, l := range m.GetLabel() {
				if l.GetName() == "reason" && l.GetValue() == reason {
					return m.GetCounter().GetValue()
				}
			}
		}
	}
	t.Fatalf("no failures metric for %s", reason)
	return 0
}

// rewrite changes the fixture's registry entry.
func (f *fixture) rewrite(t *testing.T, change func(*bridgeregistry.Entry)) {
	t.Helper()
	change(&f.entry)
	if err := f.registry.Put(f.entry); err != nil {
		t.Fatal(err)
	}
}

// Upgraded connections stay on vmmd, which counts them against the HTTP
// cap: forwardd refuses them before the route header.
func TestForwardRawStaysOnVmmd(t *testing.T) {
	f := newFixture(t)
	stream, err := f.client.ForwardRawStream(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	if err := stream.Send(&vmmdpb.ForwardRawRequest{Frame: &vmmdpb.ForwardRawRequest_Init{Init: &vmmdpb.ForwardRawRequestInit{
		Instance: instance, WakeId: wakeID,
	}}}); err != nil {
		t.Fatal(err)
	}
	if _, err := stream.Recv(); status.Code(err) != codes.FailedPrecondition {
		t.Fatalf("raw through forwardd = %v, want FailedPrecondition", err)
	}
	if md, _ := stream.Header(); len(md.Get(forwardd.RouteHeader)) != 0 {
		t.Fatal("route header sent before the refusal")
	}
}

// A public forward to an instance with a public forward target goes
// through vmmd's host-IP path; a private one may use forwardd.
func TestForwardPublicTargetOnlyPrivate(t *testing.T) {
	f := newFixture(t)
	f.rewrite(t, func(e *bridgeregistry.Entry) { e.PublicTarget = true })
	port := tcpGuest(t, func(c net.Conn) { _, _ = io.Copy(c, c) })
	open := func(ctx context.Context) error {
		stream, err := f.client.ForwardTCPStream(ctx)
		if err != nil {
			return err
		}
		if err := stream.Send(&vmmdpb.ForwardTCPRequest{Frame: &vmmdpb.ForwardTCPRequest_Init{Init: &vmmdpb.ForwardTCPRequestInit{
			Instance: instance, WakeId: wakeID, Port: port,
		}}}); err != nil {
			return err
		}
		_, err = stream.Recv()
		_ = stream.CloseSend()
		return err
	}
	if err := open(t.Context()); status.Code(err) != codes.FailedPrecondition {
		t.Fatalf("public forward = %v, want FailedPrecondition", err)
	}
	if err := open(wire.ForwardContext(wire.WithPrivateForward(t.Context()))); err != nil {
		t.Fatalf("private forward: %v", err)
	}
}

// A TCP forward names its guest port, as vmmd requires.
func TestForwardTCPRequiresPort(t *testing.T) {
	f := newFixture(t)
	stream, err := f.client.ForwardTCPStream(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	if err := stream.Send(&vmmdpb.ForwardTCPRequest{Frame: &vmmdpb.ForwardTCPRequest_Init{Init: &vmmdpb.ForwardTCPRequestInit{
		Instance: instance, WakeId: wakeID,
	}}}); err != nil {
		t.Fatal(err)
	}
	if _, err := stream.Recv(); status.Code(err) != codes.InvalidArgument {
		t.Fatalf("port 0 = %v, want InvalidArgument", err)
	}
}
