// adr: 371 — egress flow log drain at teardown (addendum 2).
package fcvm

import (
	"context"
	"errors"
	"net/netip"
	"sync"
	"testing"
)

type drainCall struct {
	instance string
	meta     LiveEgressInstance
	// guestDead and teardowns record what the drain saw: the VMM had been
	// destroyed, and how many network teardown commands had run.
	guestDead bool
	teardowns int
}

type drainRecorder struct {
	mu    sync.Mutex
	calls []drainCall
}

func (d *drainRecorder) hook(v *fakeVMM, r *fakeRunner) EgressDrainFunc {
	return func(_ context.Context, instance string, meta LiveEgressInstance) {
		v.mu.Lock()
		dead := len(v.destroyedWithExport) > 0
		v.mu.Unlock()
		r.mu.Lock()
		torn := r.teardownCount
		r.mu.Unlock()
		d.mu.Lock()
		defer d.mu.Unlock()
		d.calls = append(d.calls, drainCall{instance: instance, meta: meta, guestDead: dead, teardowns: torn})
	}
}

// Destroy drains a tenant instance's egress once, with the guest dead and its
// namespace still up, carrying the app and account the live entry held (it is
// already out of m.live by then in most teardown paths).
func TestDestroyDrainsEgressBeforeNetnsTeardown(t *testing.T) {
	v, r := &fakeVMM{}, &fakeRunner{}
	m := newTestManager(r, v)
	rec := &drainRecorder{}
	m.SetEgressDrain(rec.hook(v, r))
	request := admissionWake("drain-1")
	request.AccountID = "acct-1"
	if _, err := m.Wake(t.Context(), request); err != nil {
		t.Fatal(err)
	}
	r.mu.Lock()
	beforeDestroy := r.teardownCount // wake clears stale network state first
	r.mu.Unlock()
	if err := m.Destroy(t.Context(), request.Instance); err != nil {
		t.Fatal(err)
	}
	if len(rec.calls) != 1 {
		t.Fatalf("drain calls = %+v, want exactly one", rec.calls)
	}
	got := rec.calls[0]
	if got.instance != request.Instance || got.meta.AppID != request.AppID || got.meta.AccountID != "acct-1" || got.meta.Netns == "" {
		t.Fatalf("drain call = %+v", got)
	}
	if !got.guestDead || got.teardowns != beforeDestroy {
		t.Fatalf("drain saw guest dead = %v and %d teardown commands (%d before destroy); want true and no new ones",
			got.guestDead, got.teardowns, beforeDestroy)
	}
	if r.teardownCount == beforeDestroy {
		t.Fatal("namespace was never torn down")
	}
}

// A teardown that cannot attribute the instance (the lease and network config
// alone, as failed boots and recovered leases have) drains nothing.
func TestEgressDrainSkipsUnattributedTeardown(t *testing.T) {
	v, r := &fakeVMM{}, &fakeRunner{}
	m := newTestManager(r, v)
	rec := &drainRecorder{}
	m.SetEgressDrain(rec.hook(v, r))
	request := admissionWake("drain-orphan")
	request.AccountID = "acct-1"
	if _, err := m.Wake(t.Context(), request); err != nil {
		t.Fatal(err)
	}
	inst := m.teardownIdentity(request.Instance)
	if err := m.cleanup(t.Context(), inst.Lease, inst.Net, nil); err != nil {
		t.Fatal(err)
	}
	if len(rec.calls) != 0 {
		t.Fatalf("an unattributed teardown drained: %+v", rec.calls)
	}
}

// A teardown whose kill is not confirmed leaves the guest running, so it
// drains nothing; the retry that succeeds drains once.
func TestEgressDrainWaitsForConfirmedKill(t *testing.T) {
	v, r := &fakeVMM{killErr: errors.New("unconfirmed kill")}, &fakeRunner{}
	m := newTestManager(r, v)
	rec := &drainRecorder{}
	m.SetEgressDrain(rec.hook(v, r))
	request := admissionWake("drain-retry")
	request.AccountID = "acct-1"
	if _, err := m.Wake(t.Context(), request); err != nil {
		t.Fatal(err)
	}
	if err := m.Destroy(t.Context(), request.Instance); err == nil {
		t.Fatal("destroy succeeded despite the unconfirmed kill")
	}
	if len(rec.calls) != 0 {
		t.Fatalf("drained before the guest was confirmed dead: %+v", rec.calls)
	}
	v.mu.Lock()
	v.killErr = nil
	v.mu.Unlock()
	if err := m.Destroy(t.Context(), request.Instance); err != nil {
		t.Fatal(err)
	}
	if len(rec.calls) != 1 || rec.calls[0].meta.AccountID != "acct-1" {
		t.Fatalf("drain calls after the retry = %+v, want one attributed call", rec.calls)
	}
}

// A pinned app's final rows carry the same static egress address its polled
// rows do (ADR-20261128090000).
func TestEgressDrainIdentityKeepsStaticEgressSource(t *testing.T) {
	m := newTestManager(&fakeRunner{}, &fakeVMM{})
	pinned := netip.MustParseAddr("192.0.2.42")
	m.perAppStaticIP = map[string]*netip.Addr{"app-1": &pinned}
	inst := &Instance{AppID: "app-1", AccountID: "acct-1", Lease: Lease{HostIP: netip.MustParseAddr("10.100.0.2")}}
	if got := m.egressIdentityOf(inst); got.StaticEgressIP != pinned || got.AppID != "app-1" || got.AccountID != "acct-1" {
		t.Fatalf("identity = %+v, want the pinned source", got)
	}
	inst.StaticEgressExcluded = true
	if got := m.egressIdentityOf(inst); got.StaticEgressIP.IsValid() {
		t.Fatalf("excluded instance got source %v", got.StaticEgressIP)
	}
}
