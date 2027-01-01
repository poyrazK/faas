// adr: 20261228185458 §4 — vmmd sends a session's traffic on its stream when
// asked, the rest of it before the stream ends, and never unasked.
package vmmdgrpc_test

import (
	"context"
	"errors"
	"slices"
	"sync"
	"testing"
	"time"

	vmmdpb "github.com/onebox-faas/faas/api/proto/onebox/faas/vmmd/v1"
	"github.com/onebox-faas/faas/pkg/agentproxy"
	"github.com/onebox-faas/faas/pkg/vmmdgrpc"
)

// sandboxTrafficVMM hands out queued batches, one a collection.
type sandboxTrafficVMM struct {
	*sandboxRunVMM
	mu      sync.Mutex
	batches []agentproxy.TrafficBatch
	// entered and release hold the first collection, when set.
	entered, release chan struct{}
	once             sync.Once
}

func (v *sandboxTrafficVMM) CollectSandboxTraffic(context.Context, string) (agentproxy.TrafficBatch, error) {
	if v.entered != nil {
		v.once.Do(func() { close(v.entered); <-v.release })
	}
	v.mu.Lock()
	defer v.mu.Unlock()
	if len(v.batches) == 0 {
		return agentproxy.TrafficBatch{}, nil
	}
	b := v.batches[0]
	v.batches = v.batches[1:]
	return b, nil
}

func TestRunSandboxSendsTraffic(t *testing.T) {
	at := time.UnixMilli(1_763_000_040_000)
	vmm := &sandboxTrafficVMM{sandboxRunVMM: newSandboxRunVMM(), batches: []agentproxy.TrafficBatch{
		{Groups: []agentproxy.TrafficGroup{{Minute: at, Host: "example.com", Port: 443, Result: "allowed", Connections: 2, BytesUp: 3, BytesDown: 4, Addresses: []string{"8.8.8.8"}}}},
		{Refusals: []agentproxy.TrafficRefusal{{At: at, Host: "evil.example", Reason: "policy"},
			{At: at, Host: "a\xffb", Port: 443, Reason: "no_hostname"}, {At: at, Host: "8.8.8.8", Port: 3478, Protocol: "udp", Reason: "policy"}}, RefusalsDropped: 1}}}
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	t.Cleanup(cancel)
	stream, err := newSandboxRunClient(t, vmm, true).RunSandbox(ctx)
	if err != nil {
		t.Fatal(err)
	}
	start := sandboxRunStart()
	start.GetStart().TrafficLog = true
	if err := stream.Send(start); err != nil {
		t.Fatal(err)
	}
	traffic := func(ev *vmmdpb.RunSandboxEvent) bool { return ev.GetTraffic() != nil }
	first := recvUntil(t, stream, traffic).GetTraffic()
	if g := first.GetGroups(); len(g) != 1 || g[0].GetHost() != "example.com" || g[0].GetMinuteUnix() != at.Unix() || g[0].GetProtocol() != "tcp" ||
		g[0].GetPort() != 443 || g[0].GetResult() != "allowed" || g[0].GetConnections() != 2 || g[0].GetBytesUp() != 3 || g[0].GetBytesDown() != 4 || len(g[0].GetAddresses()) != 1 {
		t.Fatalf("first report = %v", first)
	}
	if err := stream.Send(&vmmdpb.RunSandboxRequest{Frame: &vmmdpb.RunSandboxRequest_Close{Close: &vmmdpb.RunSandboxClose{}}}); err != nil {
		t.Fatal(err)
	}
	last := recvUntil(t, stream, traffic).GetTraffic()
	if r := last.GetRefusals(); len(r) != 3 || r[0].GetProtocol() != "" || r[1].GetHost() != "" || r[1].GetProtocol() != "tcp" || r[2].GetProtocol() != "udp" || r[0].GetHost() != "evil.example" || r[0].GetReason() != "policy" || r[0].GetAtUnixMs() != at.UnixMilli() ||
		last.GetRefusalsDropped() != 1 {
		t.Fatalf("report on close = %v", last)
	}
}

func TestRunSandboxSendsNoTrafficUnasked(t *testing.T) {
	vmm := &sandboxTrafficVMM{sandboxRunVMM: newSandboxRunVMM(), batches: []agentproxy.TrafficBatch{{RefusalsDropped: 1}}}
	stream := bootSandbox(t, newSandboxRunClient(t, vmm, true))
	if err := stream.Send(&vmmdpb.RunSandboxRequest{Frame: &vmmdpb.RunSandboxRequest_Close{Close: &vmmdpb.RunSandboxClose{}}}); err != nil {
		t.Fatal(err)
	}
	for {
		ev, err := stream.Recv()
		if err != nil {
			return
		}
		if ev.GetTraffic() != nil {
			t.Fatalf("unasked traffic %v", ev)
		}
	}
}

// A stream that breaks while a collection runs leaves it to the next one.
func TestSandboxTrafficOutlivesItsStream(t *testing.T) {
	vmm := &sandboxTrafficVMM{sandboxRunVMM: newSandboxRunVMM(), entered: make(chan struct{}), release: make(chan struct{}),
		batches: []agentproxy.TrafficBatch{{RefusalsDropped: 7}}}
	cli, srv := newReattachServer(t, vmm, time.Minute)
	start := detachableStart()
	start.TrafficLog = true
	_, cancel, _, err := openSandbox(t, cli, start)
	if err != nil {
		t.Fatal(err)
	}
	<-vmm.entered
	cancel()
	waitUntil(t, func() bool { return srv.DetachedSandboxes() == 1 })
	stream, _, _, err := openSandbox(t, cli, reattachStart("sbx-1"))
	if err != nil {
		t.Fatal(err)
	}
	close(vmm.release)
	if got := recvUntil(t, stream, func(ev *vmmdpb.RunSandboxEvent) bool { return ev.GetTraffic() != nil }).GetTraffic(); got.GetRefusalsDropped() != 7 {
		t.Fatalf("the next stream got %v", got)
	}
}

// brokenStream refuses its sends until it is mended.
type brokenStream struct {
	vmmdpb.Vmmd_RunSandboxServer
	broken bool
	sent   []int64
}

func (s *brokenStream) Send(ev *vmmdpb.RunSandboxEvent) error {
	if s.broken {
		return errors.New("broken")
	}
	s.sent = append(s.sent, ev.GetTraffic().GetRefusalsDropped())
	return nil
}

func TestSandboxTrafficKeepsAnUnsentReport(t *testing.T) {
	var traffic vmmdgrpc.SandboxTraffic
	stream := &brokenStream{broken: true}
	if vmmdgrpc.SendSandboxTraffic(&traffic, stream, agentproxy.TrafficBatch{RefusalsDropped: 1}) == nil {
		t.Fatal("a broken stream took the report")
	}
	stream.broken = false
	for n := range int64(3) { // an empty batch, then two reports
		if err := vmmdgrpc.SendSandboxTraffic(&traffic, stream, agentproxy.TrafficBatch{RefusalsDropped: 2 * n}); err != nil {
			t.Fatal(err)
		}
	}
	if !slices.Equal(stream.sent, []int64{1, 2, 4}) {
		t.Fatalf("sent %v", stream.sent)
	}
}
