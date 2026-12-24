package gpuendpoints

import (
	"context"
	"errors"
	"fmt"
	"sync"
	"testing"
	"time"

	"github.com/google/uuid"
)

func TestEndpointLifecycle(t *testing.T) {
	f := newFixture(t)
	created := f.create("chat", testSpec())
	if created.State != StateProvisioning {
		t.Fatalf("new endpoint is %s", created.State)
	}
	if _, err := f.service.Target(context.Background(), f.account, created.ID); !errors.Is(err, ErrUnavailable) {
		t.Fatalf("target before ready: %v", err)
	}
	f.provider.pending = true
	f.sweep()
	f.want(created.ID, StateProvisioning, NotSuspended)
	f.provider.pending = false
	f.run(pollInterval, pollInterval)
	ready := f.want(created.ID, StateReady, NotSuspended)
	if again := f.create("chat", testSpec()); again.ID != created.ID {
		t.Fatal("repeating a create made a second endpoint")
	}
	target, err := f.service.Target(context.Background(), f.account, created.ID)
	if err != nil || target.URL == "" {
		t.Fatalf("target: %v", err)
	}
	if text := fmt.Sprintf("%v %+v %#v", target, target, target); text != "[REDACTED] [REDACTED] gpuendpoints.Target{[REDACTED]}" {
		t.Fatalf("target prints its credential: %s", text)
	}

	spec := testSpec()
	spec.MaxWorkers = 3
	if _, err := f.service.Update(context.Background(), f.account, created.ID, spec, ready.DesiredGeneration); err != nil {
		t.Fatal(err)
	}
	if _, err := f.service.Update(context.Background(), f.account, created.ID, spec, ready.DesiredGeneration); !errors.Is(err, ErrConflict) {
		t.Fatalf("update from a stale generation: %v", err)
	}
	f.sweep()
	if got := f.want(created.ID, StateReady, NotSuspended); got.Spec.MaxWorkers != 3 || got.ObservedGeneration != 2 {
		t.Fatalf("update not applied: %+v", got)
	}
}

func TestDeleteWaitsForTheLastUsage(t *testing.T) {
	f := newFixture(t)
	f.provider.usageLag = 3 * time.Minute
	endpoint := f.create("chat", testSpec())
	f.sweep()
	f.provider.load(t, endpoint.ID, 1)
	f.run(5*time.Minute, time.Minute)
	f.setPolicy(func(p *Policy) { p.Enabled = false }) // deletion works while off
	if _, err := f.service.Delete(context.Background(), f.account, endpoint.ID); err != nil {
		t.Fatal(err)
	}
	f.sweep()
	if f.provider.workers(endpoint.ID) != 0 {
		t.Fatal("delete left a worker running")
	}
	f.want(endpoint.ID, StateDeleting, NotSuspended)
	f.run(4*time.Minute, time.Minute)
	if _, err := f.service.Get(context.Background(), f.account, endpoint.ID); !errors.Is(err, ErrNotFound) {
		t.Fatalf("endpoint still there: %v", err)
	}
	if got, want := f.spent(endpoint), Charge((5*time.Minute).Milliseconds(), CustomerRate(providerRate)); got != want {
		t.Fatalf("final bill %d, want %d", got, want)
	}
}

func TestSpendCapStopsWorkersBeforeItIsPassed(t *testing.T) {
	f := newFixture(t)
	f.provider.usageLag = 2 * time.Minute
	spec := testSpec()
	endpoint := f.create("chat", spec)
	f.sweep()
	f.provider.load(t, endpoint.ID, spec.MaxWorkers)
	for range 10 * 60 {
		f.run(time.Minute, time.Minute)
		if f.provider.workers(endpoint.ID) == 0 {
			break
		}
	}
	f.run(5*time.Minute, time.Minute) // let the delayed usage arrive
	f.want(endpoint.ID, StateReady, SuspendedSpendCap)
	spent := f.spent(endpoint)
	if spent > spec.MonthlySpendCapMillicents || spent < spec.MonthlySpendCapMillicents*9/10 {
		t.Fatalf("spent %d of a %d cap", spent, spec.MonthlySpendCapMillicents)
	}
	if _, err := f.service.Target(context.Background(), f.account, endpoint.ID); !errors.Is(err, ErrUnavailable) {
		t.Fatalf("suspended endpoint still has a target: %v", err)
	}

	raised := spec
	raised.MonthlySpendCapMillicents *= 2
	if _, err := f.service.Update(context.Background(), f.account, endpoint.ID, raised, f.get(endpoint.ID).DesiredGeneration); err != nil {
		t.Fatal(err)
	}
	f.sweep()
	f.want(endpoint.ID, StateReady, NotSuspended)
}

func TestSpendCapSuspensionEndsWithTheMonth(t *testing.T) {
	f := newFixture(t)
	endpoint := f.create("chat", testSpec())
	f.sweep()
	f.provider.load(t, endpoint.ID, 2)
	f.run(6*time.Hour, time.Minute)
	f.want(endpoint.ID, StateReady, SuspendedSpendCap)
	f.run(21*24*time.Hour, time.Hour)
	f.want(endpoint.ID, StateReady, SuspendedSpendCap)
	f.run(24*time.Hour, time.Hour) // into February
	f.want(endpoint.ID, StateReady, NotSuspended)
}

func TestUnknownUsageStopsWorkers(t *testing.T) {
	f := newFixture(t)
	endpoint := f.create("chat", testSpec())
	f.sweep()
	f.provider.load(t, endpoint.ID, 1)
	f.provider.usageErr = errors.New("usage API is down")
	for elapsed := time.Duration(0); elapsed <= usageStaleAfter; elapsed += time.Minute {
		f.clock.advance(time.Minute)
		if _, err := f.service.Sweep(context.Background()); err == nil {
			t.Fatal("sweep hid the usage failure")
		}
	}
	if f.provider.workers(endpoint.ID) != 0 {
		t.Fatal("workers run without a known cost")
	}
	f.want(endpoint.ID, StateReady, SuspendedUsageStale)
	f.provider.usageErr = nil
	f.run(time.Minute, time.Minute)
	f.want(endpoint.ID, StateReady, NotSuspended)
}

// A create whose answer is lost may still have made a paid resource.
func TestLostCreateAnswerNeverLeaksAResource(t *testing.T) {
	f := newFixture(t)
	endpoint := f.create("chat", testSpec())
	f.provider.loseAnswer = true
	if _, err := f.service.Sweep(context.Background()); err == nil {
		t.Fatal("sweep hid the lost answer")
	}
	if _, err := f.service.Delete(context.Background(), f.account, endpoint.ID); err != nil {
		t.Fatal(err)
	}
	f.sweep()
	f.want(endpoint.ID, StateDeleting, NotSuspended)
	f.run(createSettle+time.Minute, time.Minute)
	if _, err := f.service.Get(context.Background(), f.account, endpoint.ID); !errors.Is(err, ErrNotFound) {
		t.Fatalf("endpoint still there: %v", err)
	}
	if !f.provider.resources[endpoint.ID].gone {
		t.Fatal("the unacknowledged resource leaked")
	}
}

func TestCustomerChangeDuringAPassWins(t *testing.T) {
	f := newFixture(t)
	endpoint := f.create("chat", testSpec())
	spec := testSpec()
	spec.MaxWorkers = 4
	f.provider.duringApply = func() {
		if _, err := f.service.Update(context.Background(), f.account, endpoint.ID, spec, 1); err != nil {
			t.Errorf("update during a pass: %v", err)
		}
	}
	f.sweep()
	if got := f.want(endpoint.ID, StateUpdating, NotSuspended); got.ProviderResourceID == "" {
		t.Fatal("the pass lost the provider resource")
	}
	f.provider.duringApply = func() {
		if _, err := f.service.Delete(context.Background(), f.account, endpoint.ID); err != nil {
			t.Errorf("delete during a pass: %v", err)
		}
	}
	f.sweep()
	f.want(endpoint.ID, StateDeleting, NotSuspended)
	f.sweep()
	if !f.provider.resources[endpoint.ID].gone {
		t.Fatal("delete during a pass was dropped")
	}
}

func TestRejectedEndpointWaitsForAChange(t *testing.T) {
	f := newFixture(t)
	endpoint := f.create("chat", testSpec())
	f.provider.applyErr = fmt.Errorf("%w: image architecture", ErrRejected)
	f.sweep()
	if got := f.want(endpoint.ID, StateFailed, NotSuspended); got.LastErrorCode != "provider_rejected" {
		t.Fatalf("error code %q", got.LastErrorCode)
	}
	f.run(time.Hour, 10*time.Minute)
	if len(f.provider.applies) != 1 {
		t.Fatalf("a rejected endpoint was applied %d times", len(f.provider.applies))
	}
	f.provider.applyErr = nil
	spec := testSpec()
	spec.Port = 9000
	if _, err := f.service.Update(context.Background(), f.account, endpoint.ID, spec, 1); err != nil {
		t.Fatal(err)
	}
	f.sweep()
	f.want(endpoint.ID, StateReady, NotSuspended)
}

func TestExpiredLeaseCannotWrite(t *testing.T) {
	f := newFixture(t)
	ctx := context.Background()
	endpoint := f.create("chat", testSpec())
	store, id, now := f.service.store, uuid.MustParse(endpoint.ID), f.service.now()
	_, stale, err := store.claim(ctx, id, now, now.Add(leaseDuration))
	if err != nil {
		t.Fatal(err)
	}
	if _, _, err := store.claim(ctx, id, now, now.Add(leaseDuration)); !errors.Is(err, ErrLeaseLost) {
		t.Fatalf("second claim of a live lease: %v", err)
	}
	later := now.Add(leaseDuration)
	if _, _, err := store.claim(ctx, id, later, later.Add(leaseDuration)); err != nil {
		t.Fatalf("claim after expiry: %v", err)
	}
	result := passResult{desiredGeneration: 1, observedGeneration: 1, resourceID: "stale", state: StateReady}
	record := UsageRecord{EndpointID: endpoint.ID, Hour: now.Truncate(time.Hour), GPUMilliseconds: 1, ProviderRate: 1, CustomerRate: 2}
	_, suspendErr := store.setSuspended(ctx, stale, SuspendedSpendCap, later)
	for name, err := range map[string]error{
		"commit": store.commit(ctx, stale, result, later), "usage": store.recordUsage(ctx, stale, record, later, later),
		"suspend": suspendErr, "start": store.markProvisionStarted(ctx, stale, later), "finish": store.finishDelete(ctx, stale, later),
	} {
		if !errors.Is(err, ErrLeaseLost) {
			t.Errorf("%s with a stale lease: %v", name, err)
		}
	}
	if spent := f.spent(endpoint); spent != 0 {
		t.Fatalf("a stale lease recorded %d of usage", spent)
	}
}

func TestAccountLimitHoldsUnderConcurrentCreates(t *testing.T) {
	f := newFixture(t)
	var wait sync.WaitGroup
	errs := make([]error, 8)
	for i := range errs {
		wait.Go(func() {
			_, errs[i] = f.service.Create(context.Background(), f.account, fmt.Sprintf("chat-%d", i), testSpec())
		})
	}
	wait.Wait()
	created := 0
	for _, err := range errs {
		if err == nil {
			created++
		} else if !errors.Is(err, ErrQuotaExceeded) {
			t.Errorf("create: %v", err)
		}
	}
	if created != 3 {
		t.Fatalf("created %d endpoints with a limit of 3", created)
	}
}

func TestPriceChangeKeepsRecordedHours(t *testing.T) {
	f := newFixture(t)
	endpoint := f.create("chat", testSpec())
	f.sweep()
	f.provider.load(t, endpoint.ID, 1)
	f.run(30*time.Minute, time.Minute)
	f.setPolicy(func(p *Policy) {
		p.ProviderRates = map[string]map[GPUClass]int64{"backend-a": {GPU24GB: 2 * providerRate}}
	})
	f.run(40*time.Minute, time.Minute) // 09:20 to 10:30, new price from 10:00
	want := Charge((40*time.Minute).Milliseconds(), CustomerRate(providerRate)) + Charge((30*time.Minute).Milliseconds(), CustomerRate(2*providerRate))
	if got := f.spent(endpoint); got != want {
		t.Fatalf("spent %d, want %d", got, want)
	}
}

func TestCreateRefusals(t *testing.T) {
	f := newFixture(t)
	small := testSpec()
	small.MonthlySpendCapMillicents = exposure(small.MaxWorkers, usageStaleAfter, CustomerRate(providerRate))
	unpriced := testSpec()
	unpriced.GPUClass = GPU80GB
	elsewhere := testSpec()
	elsewhere.Region = "eu-west"
	for name, test := range map[string]struct {
		spec Spec
		want error
	}{"cap below usage delay": {small, ErrInvalid}, "class without a price": {unpriced, ErrUnsupported}, "region without capacity": {elsewhere, ErrUnsupported}} {
		if _, err := f.service.Create(context.Background(), f.account, "chat", test.spec); !errors.Is(err, test.want) {
			t.Errorf("%s: %v, want %v", name, err, test.want)
		}
	}
	f.setPolicy(func(p *Policy) { p.Enabled = false })
	if _, err := f.service.Create(context.Background(), f.account, "chat", testSpec()); !errors.Is(err, ErrClosed) {
		t.Errorf("create while off: %v", err)
	}
}
