package state_test

import (
	"context"
	"errors"
	"net/netip"
	"testing"
	"time"

	"github.com/google/uuid"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/state"
)

func TestStaticEgressAddressesMem(t *testing.T) {
	m := state.NewMemStore()
	testStaticEgressAddresses(t, context.Background(), m, m)
}

func TestStaticEgressAddressesPg(t *testing.T) {
	s, _, ctx := pgStoreWithPool(t)
	testStaticEgressAddresses(t, ctx, s, s)
}

func testStaticEgressAddresses(t *testing.T, ctx context.Context, st state.Store, inv state.StaticEgressAddressStore) {
	t.Helper()
	newNode := func() state.ComputeNode {
		n, err := st.CreateComputeNode(ctx, state.ComputeNode{Name: "se-" + uuid.NewString()[:8], TargetURL: "tcp://127.0.0.1:50051",
			VPCPUs: 1, MemMB: 1024, MaxConcurrency: 10, AdmissionCeilingMB: 512, VCPUBudget: 1, Active: true})
		if err != nil {
			t.Fatalf("CreateComputeNode: %v", err)
		}
		return n
	}
	newAccount := func() state.Account {
		a, err := st.CreateAccount(ctx, "se-"+uuid.NewString()[:8]+"@example.com", api.PlanScale)
		if err != nil {
			t.Fatalf("CreateAccount: %v", err)
		}
		return a
	}
	nodeA, nodeB := newNode(), newNode()
	owner, other := newAccount(), newAccount()
	ip := netip.MustParseAddr("198.51.100.17")

	if ok, _ := st.ProvisionedStaticEgressIPExists(ctx, owner.ID, ip); ok {
		t.Fatal("unprovisioned address reported as provisioned")
	}
	if err := inv.AddStaticEgressAddress(ctx, state.StaticEgressAddress{IP: ip, NodeID: nodeA.ID, AccountID: owner.ID, Note: "ovh"}); err != nil {
		t.Fatalf("Add: %v", err)
	}
	t.Cleanup(func() { _ = inv.RemoveStaticEgressAddress(context.WithoutCancel(ctx), ip) })
	if err := inv.AddStaticEgressAddress(ctx, state.StaticEgressAddress{IP: ip, NodeID: nodeA.ID}); !errors.Is(err, state.ErrConflict) {
		t.Fatalf("duplicate Add err = %v, want ErrConflict", err)
	}
	if ok, err := st.ProvisionedStaticEgressIPExists(ctx, owner.ID, ip); err != nil || !ok {
		t.Fatalf("provisioned = %v, %v; want true", ok, err)
	}
	if ok, _ := st.ProvisionedStaticEgressIPExists(ctx, other.ID, ip); ok {
		t.Fatal("address provisioned for an account it is not assigned to")
	}
	if nodes, err := inv.StaticEgressAddressNodeIDs(ctx, owner.ID, ip); err != nil || len(nodes) != 1 || nodes[0] != nodeA.ID {
		t.Fatalf("node ids = %v, %v; want [%s]", nodes, err, nodeA.ID)
	}
	if grants, err := inv.AssignedStaticEgressAddressesForNode(ctx, nodeA.ID); err != nil || !hasGrant(grants, owner.ID, ip) {
		t.Fatalf("node A grants = %v, %v", grants, err)
	}

	app, err := st.CreateApp(ctx, state.App{AccountID: owner.ID, Slug: "se-" + uuid.NewString()[:8], Type: state.AppTypeApp, Runtime: "node22", RAMMB: 256})
	if err != nil {
		t.Fatalf("CreateApp: %v", err)
	}
	if _, err := st.UpdateApp(ctx, app.ID, state.UpdateAppParams{StaticEgressIP: &ip, SetStaticEgressIP: true}); err != nil {
		t.Fatalf("pin: %v", err)
	}
	got, err := inv.StaticEgressAddressByIP(ctx, ip)
	if err != nil || got.PinnedAppID != app.ID || got.NodeName != nodeA.Name || got.AccountID != owner.ID {
		t.Fatalf("read = %+v, %v", got, err)
	}

	// A node move follows the pin; an account change and a removal do not.
	if err := inv.UpdateStaticEgressAddress(ctx, state.StaticEgressAddress{IP: ip, NodeID: nodeB.ID, AccountID: owner.ID}); err != nil {
		t.Fatalf("move: %v", err)
	}
	if grants, _ := inv.AssignedStaticEgressAddressesForNode(ctx, nodeA.ID); hasGrant(grants, owner.ID, ip) {
		t.Fatal("moved address still granted on its old node")
	}
	if err := inv.UpdateStaticEgressAddress(ctx, state.StaticEgressAddress{IP: ip, NodeID: nodeB.ID, AccountID: other.ID}); !errors.Is(err, state.ErrStaticEgressAddressPinned) {
		t.Fatalf("reassign pinned err = %v", err)
	}
	if err := inv.RemoveStaticEgressAddress(ctx, ip); !errors.Is(err, state.ErrStaticEgressAddressPinned) {
		t.Fatalf("remove pinned err = %v", err)
	}

	// A deleted app's pin no longer holds the address.
	if err := st.DeleteApp(ctx, app.ID); err != nil {
		t.Fatalf("DeleteApp: %v", err)
	}
	if err := inv.UpdateStaticEgressAddress(ctx, state.StaticEgressAddress{IP: ip, NodeID: nodeB.ID, AccountID: other.ID}); err != nil {
		t.Fatalf("reassign after delete: %v", err)
	}
	if deleted, err := st.AppByID(ctx, app.ID); err != nil || deleted.StaticEgressIP != nil {
		t.Fatalf("deleted app keeps pin: %+v, %v", deleted.StaticEgressIP, err)
	}
	if ips, err := inv.StaticEgressAddressesForAccount(ctx, other.ID); err != nil || len(ips) != 1 || ips[0] != ip {
		t.Fatalf("account addresses = %v, %v", ips, err)
	}
	if err := inv.RemoveStaticEgressAddress(ctx, ip); err != nil {
		t.Fatalf("remove: %v", err)
	}
	if _, err := inv.StaticEgressAddressByIP(ctx, ip); !errors.Is(err, state.ErrNotFound) {
		t.Fatalf("read removed err = %v", err)
	}
	if err := inv.RemoveStaticEgressAddress(ctx, ip); !errors.Is(err, state.ErrNotFound) {
		t.Fatalf("remove twice err = %v", err)
	}
}

func hasGrant(grants []state.StaticEgressIPGrant, account string, ip netip.Addr) bool {
	for _, g := range grants {
		if g.AccountID == account && g.IP == ip {
			return true
		}
	}
	return false
}

// adr: 20261220090000 §2 — sandbox addresses: the pool is shared and takes
// no account, a dedicated address belongs to one account, and neither is
// one an app can pin or vmmd's app grants carry.
func TestSandboxStaticEgressAddressesMem(t *testing.T) {
	m := state.NewMemStore()
	testSandboxStaticEgressAddresses(t, context.Background(), m, m, m)
}

func TestSandboxStaticEgressAddressesPg(t *testing.T) {
	s, _, ctx := pgStoreWithPool(t)
	testSandboxStaticEgressAddresses(t, ctx, s, s, s)
}

func testSandboxStaticEgressAddresses(t *testing.T, ctx context.Context, st state.Store, inv state.StaticEgressAddressStore,
	sandboxes state.SandboxStaticEgressStore) {
	t.Helper()
	node, err := st.CreateComputeNode(ctx, state.ComputeNode{Name: "sse-" + uuid.NewString()[:8], TargetURL: "tcp://127.0.0.1:50051",
		VPCPUs: 1, MemMB: 1024, MaxConcurrency: 10, AdmissionCeilingMB: 512, VCPUBudget: 1, Active: true})
	if err != nil {
		t.Fatalf("CreateComputeNode: %v", err)
	}
	owner, err := st.CreateAccount(ctx, "sse-"+uuid.NewString()[:8]+"@example.com", api.PlanPro)
	if err != nil {
		t.Fatal(err)
	}
	other, err := st.CreateAccount(ctx, "sse-"+uuid.NewString()[:8]+"@example.com", api.PlanPro)
	if err != nil {
		t.Fatal(err)
	}
	pool, dedicated := netip.MustParseAddr("198.51.100.41"), netip.MustParseAddr("198.51.100.42")
	if err := inv.AddStaticEgressAddress(ctx, state.StaticEgressAddress{IP: pool, NodeID: node.ID, AccountID: owner.ID,
		Kind: state.StaticEgressKindSandboxPool}); err == nil {
		t.Fatal("a pool address with an account was accepted")
	}
	if err := inv.AddStaticEgressAddress(ctx, state.StaticEgressAddress{IP: dedicated, NodeID: node.ID,
		Kind: state.StaticEgressKindSandboxDedicated}); err == nil {
		t.Fatal("a dedicated address without an account was accepted")
	}
	if err := inv.AddStaticEgressAddress(ctx, state.StaticEgressAddress{IP: pool, NodeID: node.ID, Kind: state.StaticEgressKindSandboxPool}); err != nil {
		t.Fatalf("add pool: %v", err)
	}
	t.Cleanup(func() { _ = inv.RemoveStaticEgressAddress(context.WithoutCancel(ctx), pool) })
	if err := inv.AddStaticEgressAddress(ctx, state.StaticEgressAddress{IP: dedicated, NodeID: node.ID, AccountID: owner.ID,
		Kind: state.StaticEgressKindSandboxDedicated}); err != nil {
		t.Fatalf("add dedicated: %v", err)
	}
	t.Cleanup(func() { _ = inv.RemoveStaticEgressAddress(context.WithoutCancel(ctx), dedicated) })

	got, err := sandboxes.SandboxStaticEgressAddresses(ctx, owner.ID)
	if err != nil || len(got) != 2 || got[0].IP != pool || got[0].Kind != state.StaticEgressKindSandboxPool ||
		got[1].IP != dedicated || got[1].Kind != state.StaticEgressKindSandboxDedicated || got[1].NodeID != node.ID {
		t.Fatalf("owner's sandbox addresses = %+v, %v", got, err)
	}
	if got, err := sandboxes.SandboxStaticEgressAddresses(ctx, other.ID); err != nil || len(got) != 1 || got[0].IP != pool {
		t.Fatalf("other account's sandbox addresses = %+v, %v; want the pool only", got, err)
	}
	if a, err := inv.StaticEgressAddressByIP(ctx, dedicated); err != nil || a.Kind != state.StaticEgressKindSandboxDedicated {
		t.Fatalf("read dedicated = %+v, %v", a, err)
	}
	// adr: 20261220090000 §4 — the pool takes a node's IPv6 address, no
	// other kind does.
	pool6 := netip.MustParseAddr("2001:db8:" + uuid.NewString()[:4] + "::")
	if err := inv.AddStaticEgressAddress(ctx, state.StaticEgressAddress{IP: pool6, NodeID: node.ID, AccountID: owner.ID,
		Kind: state.StaticEgressKindSandboxDedicated}); err == nil {
		t.Fatal("a dedicated IPv6 address was accepted")
	}
	if err := inv.AddStaticEgressAddress(ctx, state.StaticEgressAddress{IP: pool6, NodeID: node.ID, Kind: state.StaticEgressKindSandboxPool}); err != nil {
		t.Fatalf("add IPv6 pool: %v", err)
	}
	t.Cleanup(func() { _ = inv.RemoveStaticEgressAddress(context.WithoutCancel(ctx), pool6) })
	if got, err := sandboxes.SandboxStaticEgressAddresses(ctx, other.ID); err != nil || len(got) != 2 || got[0].IP != pool || got[1].IP != pool6 {
		t.Fatalf("pool with IPv6 = %+v, %v", got, err)
	}
	// Neither is an app address.
	if ok, _ := st.ProvisionedStaticEgressIPExists(ctx, owner.ID, dedicated); ok {
		t.Fatal("an app may pin a dedicated sandbox address")
	}
	if ips, err := inv.StaticEgressAddressesForAccount(ctx, owner.ID); err != nil || len(ips) != 0 {
		t.Fatalf("app addresses = %v, %v; want none", ips, err)
	}
	if grants, err := inv.AssignedStaticEgressAddressesForNode(ctx, node.ID); err != nil || len(grants) != 0 {
		t.Fatalf("vmmd app grants = %v, %v; want none", grants, err)
	}
	if nodes, err := inv.StaticEgressAddressNodeIDs(ctx, owner.ID, dedicated); err != nil || len(nodes) != 0 {
		t.Fatalf("app pin nodes = %v, %v; want none", nodes, err)
	}
}

func TestSandboxDedicatedEgressBillingMem(t *testing.T) {
	m := state.NewMemStore()
	testSandboxDedicatedEgressBilling(t, context.Background(), m, m, m)
}

func TestSandboxDedicatedEgressBillingPg(t *testing.T) {
	s, _, ctx := pgStoreWithPool(t)
	testSandboxDedicatedEgressBilling(t, ctx, s, s, s)
}

// testSandboxDedicatedEgressBilling checks the ADR-20261220090000 §6
// assignment log follows the inventory (a trigger in Postgres) and that a
// closed month is never rewritten.
func testSandboxDedicatedEgressBilling(t *testing.T, ctx context.Context, st state.Store, inv state.StaticEgressAddressStore,
	billing state.SandboxDedicatedEgressBillingStore) {
	t.Helper()
	node, err := st.CreateComputeNode(ctx, state.ComputeNode{Name: "sdb-" + uuid.NewString()[:8], TargetURL: "tcp://127.0.0.1:50051",
		VPCPUs: 1, MemMB: 1024, MaxConcurrency: 10, AdmissionCeilingMB: 512, VCPUBudget: 1, Active: true})
	if err != nil {
		t.Fatalf("CreateComputeNode: %v", err)
	}
	owner, err := st.CreateAccount(ctx, "sdb-"+uuid.NewString()[:8]+"@example.com", api.PlanPro)
	if err != nil {
		t.Fatal(err)
	}
	other, err := st.CreateAccount(ctx, "sdb-"+uuid.NewString()[:8]+"@example.com", api.PlanPro)
	if err != nil {
		t.Fatal(err)
	}
	before := time.Now().UTC().Add(-time.Minute)
	ip, pool := netip.MustParseAddr("198.51.100.51"), netip.MustParseAddr("198.51.100.52")
	if err := inv.AddStaticEgressAddress(ctx, state.StaticEgressAddress{IP: pool, NodeID: node.ID, Kind: state.StaticEgressKindSandboxPool}); err != nil {
		t.Fatalf("add pool: %v", err)
	}
	t.Cleanup(func() { _ = inv.RemoveStaticEgressAddress(context.WithoutCancel(ctx), pool) })
	addr := state.StaticEgressAddress{IP: ip, NodeID: node.ID, AccountID: owner.ID, Kind: state.StaticEgressKindSandboxDedicated}
	if err := inv.AddStaticEgressAddress(ctx, addr); err != nil {
		t.Fatalf("add dedicated: %v", err)
	}
	addr.Note = "renamed" // not a new assignment
	if err := inv.UpdateStaticEgressAddress(ctx, addr); err != nil {
		t.Fatalf("update note: %v", err)
	}
	addr.AccountID = other.ID
	if err := inv.UpdateStaticEgressAddress(ctx, addr); err != nil {
		t.Fatalf("reassign: %v", err)
	}
	if err := inv.RemoveStaticEgressAddress(ctx, ip); err != nil {
		t.Fatalf("remove: %v", err)
	}
	after := time.Now().UTC().Add(time.Minute)
	rows, err := billing.SandboxDedicatedEgressAssignments(ctx, before, after)
	if err != nil {
		t.Fatal(err)
	}
	var mine []state.SandboxDedicatedEgressAssignment
	for _, r := range rows {
		if r.IP == ip && (r.AccountID == owner.ID || r.AccountID == other.ID) {
			mine = append(mine, r)
		}
		if r.IP == pool {
			t.Fatalf("a pool address was logged: %+v", r)
		}
	}
	if len(mine) != 2 || mine[0].ReleasedAt.IsZero() || mine[1].ReleasedAt.IsZero() {
		t.Fatalf("assignments = %+v; want two closed spans", mine)
	}
	if oldest, ok, err := billing.OldestSandboxDedicatedEgressAssignment(ctx); err != nil || !ok || oldest.After(after) {
		t.Fatalf("oldest = %v, %v, %v", oldest, ok, err)
	}

	start := time.Date(2026, 11, 1, 0, 0, 0, 0, time.UTC)
	p := state.SandboxDedicatedEgressBillingPeriod{AccountID: owner.ID, PeriodStart: start, PeriodEnd: start.AddDate(0, 1, 0),
		AddressDays: 3, CentsPerMonth: 500, AmountCents: 50}
	if _, ok, err := billing.SandboxDedicatedEgressBillingPeriod(ctx, owner.ID, start); err != nil || ok {
		t.Fatalf("an unclosed month read back: %v, %v", ok, err)
	}
	got, err := billing.RecordSandboxDedicatedEgressBillingPeriod(ctx, p)
	if err != nil || got.AddressDays != 3 || got.AmountCents != 50 || got.FinalizedAt.IsZero() {
		t.Fatalf("record = %+v, %v", got, err)
	}
	p.AddressDays, p.AmountCents = 30, 500
	if got, err := billing.RecordSandboxDedicatedEgressBillingPeriod(ctx, p); err != nil || got.AddressDays != 3 || got.AmountCents != 50 {
		t.Fatalf("re-record = %+v, %v; want the first record kept", got, err)
	}
	p.PeriodStart = start.Add(time.Hour)
	if _, err := billing.RecordSandboxDedicatedEgressBillingPeriod(ctx, p); err == nil {
		t.Fatal("a period not starting on a month was accepted")
	}
}
