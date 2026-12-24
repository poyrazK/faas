// adr: 20261220090000 §1–§2 — a session asks for static egress per session:
// shared (the published pool) on paid plans once an operator put a node in
// it, dedicated only with its switch, on paid plans and with an address of
// the account's own; never with mode none or a customer egress proxy. The
// published list names the pool and the account's dedicated addresses.
package sandboxes_test

import (
	"context"
	"net/http"
	"net/netip"
	"slices"
	"strings"
	"testing"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/state"
)

type fakeStaticEgress struct{ addrs []state.StaticEgressAddress }

func (f *fakeStaticEgress) SandboxStaticEgressAddresses(_ context.Context, accountID string) ([]state.StaticEgressAddress, error) {
	var out []state.StaticEgressAddress
	for _, a := range f.addrs {
		if a.Kind == state.StaticEgressKindSandboxPool || a.AccountID == accountID {
			out = append(out, a)
		}
	}
	return out, nil
}

func poolOnly() *fakeStaticEgress {
	return &fakeStaticEgress{addrs: []state.StaticEgressAddress{
		{IP: netip.MustParseAddr("15.235.50.108"), NodeID: "n1", Kind: state.StaticEgressKindSandboxPool},
		{IP: netip.MustParseAddr("15.235.50.109"), NodeID: "n2", Kind: state.StaticEgressKindSandboxPool},
	}}
}

func TestStaticEgressShared(t *testing.T) {
	f := newFixture(t)
	f.h.WebNetwork = true
	body := `{"preset":"codex","network":{"mode":"web","static_egress":"shared"}}`
	if code, p, _ := createWith(t, f, pro(), body); code != http.StatusUnprocessableEntity || p.Code != api.CodeSandboxUnsupported {
		t.Fatalf("without an inventory = %d %+v", code, p)
	}
	f.h.StaticEgress = &fakeStaticEgress{}
	if code, p, _ := createWith(t, f, pro(), body); code != http.StatusUnprocessableEntity || !strings.Contains(p.Detail, "pool") {
		t.Fatalf("with an empty pool = %d %+v", code, p)
	}
	f.h.StaticEgress = poolOnly()
	if code, p, _ := createWith(t, f, free(), body); code != http.StatusForbidden || p.Code != api.CodeAgentLimit {
		t.Fatalf("Free = %d %+v", code, p)
	}
	if code, p, _ := createWith(t, f, pro(), body); code >= 300 {
		t.Fatalf("Pro = %d %+v", code, p)
	}
	if f.store.admitted.StaticEgress != api.SandboxStaticEgressSharedMode {
		t.Fatalf("admitted static egress = %q", f.store.admitted.StaticEgress)
	}
	if code, p, _ := createWith(t, f, pro(), `{"preset":"codex","network":{"mode":"registries","static_egress":"shared"}}`); code >= 300 {
		t.Fatalf("registries = %d %+v", code, p)
	}
	for name, body := range map[string]string{
		"mode none": `{"preset":"codex","network":{"mode":"none","static_egress":"shared"}}`,
		"unknown":   `{"preset":"codex","network":{"mode":"web","static_egress":"mine"}}`,
	} {
		if code, _, _ := createWith(t, f, pro(), body); code != http.StatusBadRequest {
			t.Errorf("%s = %d, want 400", name, code)
		}
	}
}

func TestStaticEgressDedicated(t *testing.T) {
	f := newFixture(t)
	f.h.WebNetwork = true
	inv := poolOnly()
	f.h.StaticEgress = inv
	body := `{"preset":"codex","network":{"mode":"web","static_egress":"dedicated"}}`
	if code, p, _ := createWith(t, f, pro(), body); code != http.StatusUnprocessableEntity || !strings.Contains(p.Detail, "not offered") {
		t.Fatalf("switch off = %d %+v", code, p)
	}
	f.h.DedicatedEgress = true
	if code, p, _ := createWith(t, f, pro(), body); code != http.StatusUnprocessableEntity || !strings.Contains(p.Detail, "no dedicated") {
		t.Fatalf("no address = %d %+v", code, p)
	}
	inv.addrs = append(inv.addrs, state.StaticEgressAddress{IP: netip.MustParseAddr("198.51.100.9"), NodeID: "n1",
		AccountID: account, Kind: state.StaticEgressKindSandboxDedicated})
	if code, p, _ := createWith(t, f, free(), body); code != http.StatusForbidden {
		t.Fatalf("Free = %d %+v", code, p)
	}
	if code, p, _ := createWith(t, f, pro(), body); code >= 300 || f.store.admitted.StaticEgress != api.SandboxStaticEgressDedicatedMode {
		t.Fatalf("Pro with an address = %d %+v, admitted %q", code, p, f.store.admitted.StaticEgress)
	}
}

func TestStaticEgressRefusedWithAnEgressProxy(t *testing.T) {
	f, _ := proxyFixture(t)
	f.h.StaticEgress = poolOnly()
	if code := f.call(t, f.h.CreateEgressProxy, pro(), http.MethodPost, "/v1/sandbox-egress-proxies",
		`{"name":"office","url":"http://proxy.example.com:3128","accept_aup":true}`, "", nil); code != http.StatusCreated {
		t.Fatalf("create proxy = %d", code)
	}
	code, p, _ := createWith(t, f, pro(), `{"preset":"codex","network":{"mode":"web","egress_proxy":"office","static_egress":"shared"}}`)
	if code != http.StatusBadRequest || !strings.Contains(p.Detail, "egress_proxy") {
		t.Fatalf("proxy with static egress = %d %+v", code, p)
	}
}

func TestGetEgressAddresses(t *testing.T) {
	f := newFixture(t)
	var out api.SandboxEgressAddresses
	if code := f.call(t, f.h.GetEgressAddresses, pro(), http.MethodGet, "/v1/sandbox-egress-addresses", "", "", &out); code != http.StatusOK ||
		len(out.Shared) != 0 || len(out.Dedicated) != 0 {
		t.Fatalf("without an inventory = %d %+v", code, out)
	}
	inv := poolOnly()
	inv.addrs = append(inv.addrs, state.StaticEgressAddress{IP: netip.MustParseAddr("198.51.100.9"), NodeID: "n1",
		AccountID: account, Kind: state.StaticEgressKindSandboxDedicated})
	f.h.StaticEgress = inv
	if code := f.call(t, f.h.GetEgressAddresses, pro(), http.MethodGet, "/v1/sandbox-egress-addresses", "", "", &out); code != http.StatusOK ||
		!slices.Equal(out.Shared, []string{"15.235.50.108", "15.235.50.109"}) || len(out.Dedicated) != 0 {
		t.Fatalf("dedicated switch off = %d %+v", code, out)
	}
	f.h.DedicatedEgress = true
	if code := f.call(t, f.h.GetEgressAddresses, pro(), http.MethodGet, "/v1/sandbox-egress-addresses", "", "", &out); code != http.StatusOK ||
		!slices.Equal(out.Dedicated, []string{"198.51.100.9"}) {
		t.Fatalf("dedicated switch on = %d %+v", code, out)
	}
	if out.Shared6 != nil {
		t.Fatalf("a pool without IPv6 published %v", out.Shared6)
	}
	// adr: 20261220090000 §4 — IPv6 pool addresses are published apart.
	inv.addrs = append(inv.addrs, state.StaticEgressAddress{IP: netip.MustParseAddr("2001:db8:1::"), NodeID: "n1", Kind: state.StaticEgressKindSandboxPool})
	if code := f.call(t, f.h.GetEgressAddresses, pro(), http.MethodGet, "/v1/sandbox-egress-addresses", "", "", &out); code != http.StatusOK ||
		!slices.Equal(out.Shared6, []string{"2001:db8:1::"}) || !slices.Equal(out.Shared, []string{"15.235.50.108", "15.235.50.109"}) {
		t.Fatalf("pool with IPv6 = %d %+v", code, out)
	}
}

// An IPv6 pool address alone offers no shared session: schedd places on the
// nodes of the IPv4 list.
func TestStaticEgressSharedNeedsAnIPv4PoolAddress(t *testing.T) {
	f := newFixture(t)
	f.h.WebNetwork = true
	f.h.StaticEgress = &fakeStaticEgress{addrs: []state.StaticEgressAddress{
		{IP: netip.MustParseAddr("2001:db8:1::"), NodeID: "n1", Kind: state.StaticEgressKindSandboxPool}}}
	if code, p, _ := createWith(t, f, pro(), `{"preset":"codex","network":{"mode":"web","static_egress":"shared"}}`); code != http.StatusUnprocessableEntity ||
		p.Code != api.CodeSandboxUnsupported {
		t.Fatalf("IPv6-only pool = %d %+v", code, p)
	}
}
