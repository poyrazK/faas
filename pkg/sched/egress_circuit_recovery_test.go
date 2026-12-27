// adr: 570
package sched_test

import (
	"context"
	"errors"
	"reflect"
	"testing"
	"time"

	"github.com/onebox-faas/faas/pkg/circuit"
	"github.com/onebox-faas/faas/pkg/netns"
	"github.com/onebox-faas/faas/pkg/sched"
)

func circuitHistory(up sched.EgressUpstream, now time.Time) []sched.EgressCircuitCandidate {
	return []sched.EgressCircuitCandidate{
		{Upstream: up, Sampled: now.Add(-90 * time.Second)},
		{Upstream: up, Sampled: now.Add(-60 * time.Second)},
		{Upstream: up, Sampled: now.Add(-30 * time.Second)},
	}
}

func TestEgressLoopReplaysHistoryAndRepushesWithoutNewSamples(t *testing.T) {
	up := testUpstream()
	now := time.Date(2026, 9, 29, 12, 0, 0, 0, time.UTC)
	history := circuitHistory(up, now)
	read := func(context.Context) ([]sched.EgressCircuitCandidate, error) { return history, nil }
	l, b, applier, clock := loopFixture(t, read)
	*clock = now
	if err := l.Tick(t.Context()); err != nil {
		t.Fatal(err)
	}
	if b.State(up) == circuit.StateClosed || len(applier.last()) != 1 {
		t.Fatal("startup did not reconstruct sustained failures")
	}
	before := len(applier.pushes)
	if err := l.Tick(t.Context()); err != nil {
		t.Fatal(err)
	}
	if len(applier.pushes) != before+1 || len(applier.last()) != 1 {
		t.Fatal("unchanged samples did not repair data plane")
	}
}

func TestEgressLoopRetriesFailureWithoutRefoldingProbe(t *testing.T) {
	up := testUpstream()
	now := time.Date(2026, 9, 29, 12, 0, 0, 0, time.UTC)
	history := circuitHistory(up, now)
	l, _, applier, clock := loopFixture(t, func(context.Context) ([]sched.EgressCircuitCandidate, error) { return history, nil })
	*clock = now
	applier.err = errors.New("node unavailable")
	if err := l.Tick(t.Context()); err == nil {
		t.Fatal("failed fanout acknowledged")
	}
	applier.err = nil
	if err := l.Tick(t.Context()); err != nil || len(applier.last()) != 1 {
		t.Fatalf("same sample could not retry enforcement: %v", err)
	}
}

func TestEgressRestartDNSFailurePreservesDurableWholeAppPolicy(t *testing.T) {
	up := testUpstream()
	now := time.Date(2026, 9, 29, 12, 0, 0, 0, time.UTC)
	history := circuitHistory(up, now)
	l, b, applier, clock := loopFixture(t, func(context.Context) ([]sched.EgressCircuitCandidate, error) { return history, nil })
	*clock = now
	(*b.Resolve()) = func(context.Context, string) ([]string, error) { return nil, errors.New("DNS unavailable") }
	if err := l.Tick(t.Context()); err == nil {
		t.Fatal("DNS outage was acknowledged")
	}
	if len(applier.pushes) != 0 {
		t.Fatal("restart with no local targets overwrote durable policy")
	}
	(*b.Resolve()) = staticResolver("203.0.113.9")
	if err := l.Tick(t.Context()); err != nil || len(applier.last()) != 1 {
		t.Fatalf("DNS recovery did not retry unchanged evidence: %v", err)
	}
}

func TestEgressLoopRefreshesAllDNSAnswersAndRetriesOptOut(t *testing.T) {
	up := testUpstream()
	now := time.Date(2026, 9, 29, 12, 0, 0, 0, time.UTC)
	history := circuitHistory(up, now)
	l, b, applier, clock := loopFixture(t, func(context.Context) ([]sched.EgressCircuitCandidate, error) { return history, nil })
	*clock = now
	addresses := []string{"203.0.113.9", "2001:db8::1", "203.0.113.9"}
	(*b.Resolve()) = func(context.Context, string) ([]string, error) { return addresses, nil }
	if err := l.Tick(t.Context()); err != nil || len(applier.last()) != 2 {
		t.Fatalf("all addresses not installed: %v %v", applier.last(), err)
	}
	addresses = []string{"203.0.113.10"}
	if err := l.Tick(t.Context()); err != nil || len(applier.last()) != 1 || applier.last()[0].Addr.String() != addresses[0] {
		t.Fatal("unchanged probe did not refresh changed DNS")
	}
	history = nil
	applier.err = errors.New("node unavailable")
	if err := l.Tick(t.Context()); err == nil {
		t.Fatal("missed opt-out close acknowledged")
	}
	applier.err = nil
	// Production includes durable app IDs even when the final candidate is gone.
	l.WithAppLister(func(context.Context) ([]string, error) { return []string{up.AppID}, nil })
	if err := l.Tick(t.Context()); err != nil || len(applier.last()) != 0 {
		t.Fatal("missed opt-out removal was not retried")
	}
}

func TestEgressLoopReleasesCircuitWhenProbeEvidenceExpires(t *testing.T) {
	up := testUpstream()
	now := time.Date(2026, 9, 29, 12, 0, 0, 0, time.UTC)
	history := circuitHistory(up, now)
	l, b, applier, clock := loopFixture(t, func(context.Context) ([]sched.EgressCircuitCandidate, error) { return history, nil })
	*clock = now
	if err := l.Tick(t.Context()); err != nil {
		t.Fatal(err)
	}
	*clock = now.Add(3 * time.Minute)
	if err := l.Tick(t.Context()); err != nil || len(applier.last()) != 0 || b.State(up) != circuit.StateClosed {
		t.Fatal("expired evidence left an open circuit")
	}
}

func TestEgressBreakerUsesCustomerThresholds(t *testing.T) {
	up := testUpstream()
	min, seconds, threshold := 1, 60, 1.0
	up.MinSamples, up.OpenSeconds, up.FailureThreshold = &min, &seconds, &threshold
	now := time.Date(2026, 9, 29, 12, 0, 0, 0, time.UTC)
	applier := &fakeApplier{}
	b := sched.NewEgressCircuitBreaker(applier, staticResolver("203.0.113.9"), nil).WithClock(func() time.Time { return now })
	if err := b.Observe(t.Context(), up, false); err != nil || b.State(up) != circuit.StateOpen {
		t.Fatal("configured one-sample threshold ignored")
	}
	now = now.Add(40 * time.Second)
	if b.State(up) != circuit.StateOpen {
		t.Fatal("configured 60-second open interval ignored")
	}
}

type durableCircuitStoreFake struct {
	snapshot netns.EgressCircuitSnapshot
	calls    int
}

func (s *durableCircuitStoreFake) PutAppEgressCircuits(_ context.Context, _ string, targets []netns.EgressCircuitTarget) (netns.EgressCircuitSnapshot, error) {
	s.calls++
	s.snapshot = netns.EgressCircuitSnapshot{Revision: 9, Targets: targets}
	return s.snapshot, nil
}

type durableCircuitRouterFake struct {
	store *durableCircuitStoreFake
	seen  netns.EgressCircuitSnapshot
}

func (*durableCircuitRouterFake) UpdateEgressCircuit(context.Context, string, string, []netns.EgressCircuitTarget) error {
	return errors.New("unversioned push")
}
func (r *durableCircuitRouterFake) UpdateEgressCircuitRevision(_ context.Context, _, _ string, snapshot netns.EgressCircuitSnapshot) error {
	if r.store.calls == 0 {
		return errors.New("push preceded durable commit")
	}
	r.seen = snapshot
	return nil
}
func TestEgressApplierCommitsBeforeVersionedFanout(t *testing.T) {
	store := &durableCircuitStoreFake{}
	router := &durableCircuitRouterFake{store: store}
	a := sched.NewRoutedEgressCircuitApplier(router, func(context.Context, string) ([]string, error) { return []string{"new-node"}, nil }).WithDesiredStore(store)
	if err := a.ApplyEgressCircuits(t.Context(), "app", nil); err != nil || !reflect.DeepEqual(router.seen, store.snapshot) {
		t.Fatalf("durable fanout error=%v snapshot=%v", err, router.seen)
	}
}

func openHistory(now time.Time, ok bool, ups ...sched.EgressUpstream) []sched.EgressCircuitCandidate {
	var out []sched.EgressCircuitCandidate
	for _, up := range ups {
		for _, c := range circuitHistory(up, now) {
			c.OK = ok
			out = append(out, c)
		}
	}
	return out
}

func TestEgressLoopReleasesRecoveredUpstreamWhileAnotherNameIsGone(t *testing.T) {
	gone := sched.EgressUpstream{AppID: "app", Hash: "aaaa", Host: "gone.example", Port: 5432}
	back := sched.EgressUpstream{AppID: "app", Hash: "bbbb", Host: "back.example", Port: 5432}
	now := time.Date(2026, 12, 26, 12, 0, 0, 0, time.UTC)
	history := openHistory(now, false, gone, back)
	l, b, applier, clock := loopFixture(t, func(context.Context) ([]sched.EgressCircuitCandidate, error) { return history, nil })
	*clock = now
	nxdomain := false
	(*b.Resolve()) = func(_ context.Context, host string) ([]string, error) {
		if host == back.Host {
			return []string{"203.0.113.2"}, nil
		}
		if nxdomain {
			return nil, errors.New("no such host")
		}
		return []string{"203.0.113.1"}, nil
	}
	if err := l.Tick(t.Context()); err != nil || len(applier.last()) != 2 {
		t.Fatalf("both circuits should be open: %v %v", applier.last(), err)
	}
	nxdomain = true
	for range 4 {
		now = now.Add(30 * time.Second)
		*clock = now
		history = append(history,
			sched.EgressCircuitCandidate{Upstream: gone, Sampled: now},
			sched.EgressCircuitCandidate{Upstream: back, Sampled: now, OK: true})
		_ = l.Tick(t.Context())
	}
	if got := applier.last(); len(got) != 1 || got[0].Addr.String() != "203.0.113.1" {
		t.Fatalf("targets = %v, want only the dead upstream's last known address", got)
	}
}

func TestEgressLoopNeverRejectsAnAddressAHealthyUpstreamUses(t *testing.T) {
	dead := sched.EgressUpstream{AppID: "app", Hash: "aaaa", Host: "dead.example", Port: 5432}
	fine := sched.EgressUpstream{AppID: "app", Hash: "bbbb", Host: "fine.example", Port: 5432}
	now := time.Date(2026, 12, 26, 12, 0, 0, 0, time.UTC)
	history := append(openHistory(now, false, dead), openHistory(now, true, fine)...)
	l, b, applier, clock := loopFixture(t, func(context.Context) ([]sched.EgressCircuitCandidate, error) { return history, nil })
	*clock = now
	(*b.Resolve()) = func(_ context.Context, host string) ([]string, error) {
		if host == dead.Host {
			return []string{"203.0.113.1", "203.0.113.2"}, nil
		}
		return []string{"203.0.113.1"}, nil
	}
	if err := l.Tick(t.Context()); err != nil {
		t.Fatal(err)
	}
	if got := applier.last(); len(got) != 1 || got[0].Addr.String() != "203.0.113.2" {
		t.Fatalf("targets = %v, want only the address the healthy upstream does not use", got)
	}
}

func TestEgressLoopOpensWhenTwoScopesHaveDifferentPolicies(t *testing.T) {
	up := testUpstream()
	four, one := 4, 1
	other := up
	up.MinSamples, other.MinSamples = &four, &one
	now := time.Date(2026, 12, 26, 12, 0, 0, 0, time.UTC)
	history := openHistory(now, false, up, other)
	l, _, applier, clock := loopFixture(t, func(context.Context) ([]sched.EgressCircuitCandidate, error) { return history, nil })
	*clock = now
	if err := l.Tick(t.Context()); err != nil || len(applier.last()) != 0 {
		t.Fatalf("opened on three samples; the stricter scope asked for four: %v %v", applier.last(), err)
	}
	now = now.Add(30 * time.Second)
	*clock = now
	history = append(history, sched.EgressCircuitCandidate{Upstream: other, Sampled: now}, sched.EgressCircuitCandidate{Upstream: up, Sampled: now})
	if err := l.Tick(t.Context()); err != nil || len(applier.last()) != 1 {
		t.Fatalf("circuit did not open on the fourth sample: %v %v", applier.last(), err)
	}
}

func TestEgressLoopOpensWhenMoreSamplesAreAskedForThanTheDefaultWindowHolds(t *testing.T) {
	for _, samples := range []int{1, 3, 4, 5, 10, 60, 200} {
		up := testUpstream()
		up.MinSamples = &samples
		now := time.Date(2026, 12, 26, 12, 0, 0, 0, time.UTC)
		var history []sched.EgressCircuitCandidate
		l, _, applier, clock := loopFixture(t, func(context.Context) ([]sched.EgressCircuitCandidate, error) { return history, nil })
		for n := 1; n <= samples; n++ {
			now = now.Add(30 * time.Second)
			*clock = now
			history = append(history, sched.EgressCircuitCandidate{Upstream: up, Sampled: now})
			if err := l.Tick(t.Context()); err != nil {
				t.Fatal(err)
			}
			if open := len(applier.last()) == 1; open != (n == samples) {
				t.Fatalf("min_samples %d: open = %v after %d failed probes", samples, open, n)
			}
		}
	}
}

func TestEgressLoopBoundsASilentNameServer(t *testing.T) {
	dead := sched.EgressUpstream{AppID: "app-a", Hash: "aaaa", Host: "silent.example", Port: 5432}
	other := sched.EgressUpstream{AppID: "app-b", Hash: "bbbb", Host: "db.example", Port: 5432}
	now := time.Date(2026, 12, 26, 12, 0, 0, 0, time.UTC)
	history := openHistory(now, false, dead, other)
	l, b, applier, clock := loopFixture(t, func(context.Context) ([]sched.EgressCircuitCandidate, error) { return history, nil })
	*clock = now
	(*b.Resolve()) = func(ctx context.Context, host string) ([]string, error) {
		if host == dead.Host {
			<-ctx.Done()
			return nil, ctx.Err()
		}
		return []string{"203.0.113.2"}, nil
	}
	started := time.Now()
	if err := l.Tick(t.Context()); err == nil {
		t.Fatal("a lookup that never answered was reported as success")
	}
	if took := time.Since(started); took > 10*time.Second {
		t.Fatalf("pass took %s", took)
	}
	if len(applier.last()) != 1 {
		t.Fatalf("targets = %v, want the other app enforced", applier.last())
	}
}
