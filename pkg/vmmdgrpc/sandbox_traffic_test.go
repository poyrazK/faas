// adr: 20261228185458 §4 — vmmd sends a session's traffic on its stream when
// asked, the rest of it before the stream ends, and never unasked.
package vmmdgrpc_test

import (
	"context"
	"sync"
	"testing"
	"time"

	vmmdpb "github.com/onebox-faas/faas/api/proto/onebox/faas/vmmd/v1"
	"github.com/onebox-faas/faas/pkg/agentproxy"
)

// sandboxTrafficVMM hands out queued batches, one a collection.
type sandboxTrafficVMM struct {
	*sandboxRunVMM
	mu      sync.Mutex
	batches []agentproxy.TrafficBatch
}

func (v *sandboxTrafficVMM) CollectSandboxTraffic(context.Context, string) (agentproxy.TrafficBatch, error) {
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
		{Groups: []agentproxy.TrafficGroup{{Minute: at, Host: "example.com", Port: 443, Result: "allowed", Connections: 2, BytesUp: 3, BytesDown: 4}}},
		{Refusals: []agentproxy.TrafficRefusal{{At: at, Host: "evil.example", Reason: "policy"}}, RefusalsDropped: 1}}}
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
		g[0].GetPort() != 443 || g[0].GetResult() != "allowed" || g[0].GetConnections() != 2 || g[0].GetBytesUp() != 3 || g[0].GetBytesDown() != 4 {
		t.Fatalf("first report = %v", first)
	}
	if err := stream.Send(&vmmdpb.RunSandboxRequest{Frame: &vmmdpb.RunSandboxRequest_Close{Close: &vmmdpb.RunSandboxClose{}}}); err != nil {
		t.Fatal(err)
	}
	last := recvUntil(t, stream, traffic).GetTraffic()
	if r := last.GetRefusals(); len(r) != 1 || r[0].GetHost() != "evil.example" || r[0].GetReason() != "policy" || r[0].GetAtUnixMs() != at.UnixMilli() ||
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
