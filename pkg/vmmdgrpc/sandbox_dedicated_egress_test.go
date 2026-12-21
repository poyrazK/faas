// adr: 20261220090000 §5 — vmmd routes a session's dedicated egress address
// only when its own inventory check names it the account's on this node; a
// malformed or mismatched address, a mode without egress or an egress proxy
// refuses the session.
package vmmdgrpc

import (
	"context"
	"errors"
	"net/netip"
	"testing"

	vmmdpb "github.com/onebox-faas/faas/api/proto/onebox/faas/vmmd/v1"
	"github.com/onebox-faas/faas/pkg/api"
)

func TestSandboxDedicatedEgress(t *testing.T) {
	held := netip.MustParseAddr("203.0.113.40")
	s := &Server{}
	frame := func(ip, mode string) *vmmdpb.RunSandboxStart {
		f := dockerStartFrame("base/runner-agent-amd64.ext4")
		f.Docker, f.NetworkMode, f.DedicatedEgressIp = false, mode, ip
		return f
	}
	run := func(f *vmmdpb.RunSandboxStart) (netip.Addr, string) {
		wake, problem := sandboxStartFromProto(f)
		if problem != nil {
			t.Fatalf("start: %v", problem)
		}
		if problem := s.sandboxDedicatedEgress(t.Context(), f, &wake); problem != nil {
			return netip.Addr{}, problem.Code
		}
		return wake.DedicatedEgress, ""
	}
	if got, code := run(frame("", api.SandboxNetworkWeb)); got.IsValid() || code != "" {
		t.Fatalf("no address: %s %q", got, code)
	}
	if _, code := run(frame(held.String(), api.SandboxNetworkWeb)); code != api.CodeCapacity {
		t.Fatalf("without an inventory check: %q", code)
	}
	s.WithDedicatedEgressCheck(func(_ context.Context, accountID string, ip netip.Addr) error {
		if accountID == "acct" && ip == held {
			return nil
		}
		return errors.New("not this account's address on this node")
	})
	if got, code := run(frame(held.String(), api.SandboxNetworkWeb)); got != held || code != "" {
		t.Fatalf("held address: %s %q", got, code)
	}
	if _, code := run(frame("203.0.113.41", api.SandboxNetworkWeb)); code != api.CodeCapacity {
		t.Fatalf("another address: %q", code)
	}
	for name, f := range map[string]*vmmdpb.RunSandboxStart{
		"malformed": frame("not-an-ip", api.SandboxNetworkWeb),
		"ipv6":      frame("2606:4700::1", api.SandboxNetworkWeb),
		"private":   frame("10.0.0.5", api.SandboxNetworkWeb),
		"mode none": frame(held.String(), api.SandboxNetworkNone),
	} {
		if _, code := run(f); code != api.CodeValidation {
			t.Errorf("%s: %q, want validation", name, code)
		}
	}
	proxied := frame(held.String(), api.SandboxNetworkWeb)
	proxied.EgressProxyId = "proxy-1"
	if _, code := run(proxied); code != api.CodeValidation {
		t.Errorf("with an egress proxy: %q", code)
	}
}
