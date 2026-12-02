package fcvm

import (
	"net/netip"
	"testing"

	"github.com/onebox-faas/faas/pkg/netns"
)

func TestJobServiceDiscoveryIP(t *testing.T) {
	nc := netns.Config{HostBridgeIP: netip.MustParseAddr("10.200.0.1")}
	if got := jobServiceDiscoveryIP(nc, false); got != "10.200.0.1" {
		t.Fatalf("job resolver = %q; want the tenant bridge", got)
	}
	if got := jobServiceDiscoveryIP(nc, true); got != "" {
		t.Fatalf("qualification resolver = %q; want none (pinned DNS)", got)
	}
	if got := jobServiceDiscoveryIP(netns.Config{}, false); got != "" {
		t.Fatalf("resolver without a bridge = %q; want none", got)
	}
}
