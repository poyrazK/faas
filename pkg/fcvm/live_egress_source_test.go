package fcvm

// adr: 20261128090000

import (
	"net/netip"
	"testing"
)

// SnapshotLiveEgress names the static egress address an instance's flows
// leave from under the same rule as the host SNAT render: a pinned app's
// instance with an IPv4 per-VM host address, not excluded, quarantined or
// blocked.
func TestSnapshotLiveEgressCarriesStaticEgressSource(t *testing.T) {
	m := newTestManager(&fakeRunner{}, &fakeVMM{})
	pin := netip.MustParseAddr("192.0.2.42")
	host := netip.MustParseAddr("172.16.0.10")
	m.perAppStaticIPMu.Lock()
	m.perAppStaticIP = map[string]*netip.Addr{"pinned": &pin, "blocked": &pin}
	m.perAppStaticBlocked = map[string]bool{"blocked": true}
	m.perAppStaticIPMu.Unlock()
	m.mu.Lock()
	m.live["i-pinned"] = &Instance{AppID: "pinned", Lease: Lease{Instance: "i-pinned", HostIP: host}}
	m.live["i-excluded"] = &Instance{AppID: "pinned", StaticEgressExcluded: true, Lease: Lease{Instance: "i-excluded", HostIP: host}}
	m.live["i-no-host"] = &Instance{AppID: "pinned", Lease: Lease{Instance: "i-no-host"}}
	m.live["i-blocked"] = &Instance{AppID: "blocked", Lease: Lease{Instance: "i-blocked", HostIP: host}}
	m.live["i-shared"] = &Instance{AppID: "shared", Lease: Lease{Instance: "i-shared", HostIP: host}}
	m.mu.Unlock()

	got := m.SnapshotLiveEgress()
	for instance, want := range map[string]netip.Addr{
		"i-pinned": pin, "i-excluded": {}, "i-no-host": {}, "i-blocked": {}, "i-shared": {},
	} {
		if got[instance].StaticEgressIP != want {
			t.Errorf("%s source = %v, want %v", instance, got[instance].StaticEgressIP, want)
		}
	}
}
