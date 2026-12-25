package gpuendpoints

import (
	"context"
	"errors"
	"fmt"
	"strings"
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
	if _, err := f.service.Update(context.Background(), f.account, created.ID, spec, nil, ready.DesiredGeneration); err != nil {
		t.Fatal(err)
	}
	if _, err := f.service.Update(context.Background(), f.account, created.ID, spec, nil, ready.DesiredGeneration); !errors.Is(err, ErrConflict) {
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
	if _, err := f.service.Update(context.Background(), f.account, endpoint.ID, raised, nil, f.get(endpoint.ID).DesiredGeneration); err != nil {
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
		if _, err := f.service.Update(context.Background(), f.account, endpoint.ID, spec, nil, 1); err != nil {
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
	if _, err := f.service.Update(context.Background(), f.account, endpoint.ID, spec, nil, 1); err != nil {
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
		"commit": store.commit(ctx, stale, result, later), "usage": store.recordUsage(ctx, stale, record, 1, later, later),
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
			_, errs[i] = f.service.Create(context.Background(), f.account, fmt.Sprintf("chat-%d", i), testSpec(), Secrets{})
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
		if _, err := f.service.Create(context.Background(), f.account, "chat", test.spec, Secrets{}); !errors.Is(err, test.want) {
			t.Errorf("%s: %v, want %v", name, err, test.want)
		}
	}
	f.setPolicy(func(p *Policy) { p.Enabled = false })
	if _, err := f.service.Create(context.Background(), f.account, "chat", testSpec(), Secrets{}); !errors.Is(err, ErrClosed) {
		t.Errorf("create while off: %v", err)
	}
}

func TestSecretsReachOnlyTheProvider(t *testing.T) {
	f := newFixture(t)
	ctx := context.Background()
	secrets := Secrets{Env: map[string]string{"HF_TOKEN": "hf-value"}, Registry: &RegistryAuth{Username: "u", Password: "pw-value"}}
	endpoint, err := f.service.Create(ctx, f.account, "chat", testSpec(), secrets)
	if err != nil {
		t.Fatal(err)
	}
	f.sweep()
	f.want(endpoint.ID, StateReady, NotSuspended)
	applied := f.provider.applies[0].Secrets
	if applied.Env["HF_TOKEN"] != "hf-value" || applied.Registry == nil || applied.Registry.Password != "pw-value" {
		t.Fatal("the provider did not get the secrets")
	}
	shown := f.get(endpoint.ID)
	if len(shown.SecretNames) != 1 || shown.SecretNames[0] != "HF_TOKEN" {
		t.Fatalf("names shown: %v", shown.SecretNames)
	}
	for _, text := range []string{fmt.Sprintf("%v %+v %#v", secrets, secrets, secrets), fmt.Sprintf("%+v %#v", f.provider.applies[0], *secrets.Registry)} {
		if strings.Contains(text, "-value") {
			t.Fatalf("a secret prints: %s", text)
		}
	}

	// An update that names no secrets keeps them; an empty set removes them.
	spec := testSpec()
	spec.Port = 9000
	if _, err := f.service.Update(ctx, f.account, endpoint.ID, spec, nil, 1); err != nil {
		t.Fatal(err)
	}
	f.sweep()
	if f.provider.applies[1].Secrets.Env["HF_TOKEN"] != "hf-value" {
		t.Fatal("an update dropped the secrets")
	}
	if _, err := f.service.Update(ctx, f.account, endpoint.ID, spec, &Secrets{}, 2); err != nil {
		t.Fatal(err)
	}
	f.sweep()
	if len(f.provider.applies[2].Secrets.Env) != 0 || len(f.get(endpoint.ID).SecretNames) != 0 {
		t.Fatal("secrets were not removed")
	}
}

func TestSecretsOfAnotherAccountAreRefused(t *testing.T) {
	f := newFixture(t)
	endpoint, err := f.service.Create(context.Background(), f.account, "chat", testSpec(), Secrets{Env: map[string]string{"TOKEN": "x"}})
	if err != nil {
		t.Fatal(err)
	}
	stolen, _ := testSeal(context.Background(), secretPrefix+uuid.NewString(), []byte(`{"env":{"TOKEN":"stolen"}}`))
	if _, err := f.pool.Exec(context.Background(), `UPDATE gpu_endpoints SET secrets_sealed = $1`, stolen); err != nil {
		t.Fatal(err)
	}
	if _, err := f.service.Sweep(context.Background()); !errors.Is(err, ErrInvalid) {
		t.Fatalf("sweep: %v", err)
	}
	if len(f.provider.applies) != 0 || f.get(endpoint.ID).LastErrorCode != "secrets_unavailable" {
		t.Fatal("another account's secrets reached the provider")
	}
}

func TestVanishedResourceIsMadeAgain(t *testing.T) {
	f := newFixture(t)
	endpoint := f.create("chat", testSpec())
	f.sweep()
	f.provider.resources[endpoint.ID].gone = true
	f.run(verifyInterval+2*time.Minute, time.Minute)
	f.want(endpoint.ID, StateReady, NotSuspended)
	if f.provider.resources[endpoint.ID].gone {
		t.Fatal("the endpoint is ready without a resource")
	}
}

func TestLostResourceIsStillBilled(t *testing.T) {
	f := newFixture(t)
	endpoint := f.create("chat", testSpec())
	f.sweep()
	f.provider.load(t, endpoint.ID, 1)
	f.clock.advance(3 * time.Minute)
	lost := f.provider.resources[endpoint.ID]
	f.provider.setWorkers(lost, 0)
	lost.gone = true
	f.run(verifyInterval+2*time.Minute, time.Minute)
	ready := f.want(endpoint.ID, StateReady, NotSuspended)
	if want := Charge((3 * time.Minute).Milliseconds(), CustomerRate(providerRate)); ready.ProviderResourceID == lost.id || f.spent(ready) != want {
		t.Fatalf("resource %s after %s, spent %d, want %d", ready.ProviderResourceID, lost.id, f.spent(ready), want)
	}
}

func TestWithdrawnPriceStillBillsAndDeletes(t *testing.T) {
	f := newFixture(t)
	endpoint := f.create("chat", testSpec())
	f.sweep()
	f.provider.load(t, endpoint.ID, 1)
	f.setPolicy(func(p *Policy) { p.Enabled, p.ProviderRates = false, nil })
	f.run(5*time.Minute, time.Minute)
	if _, err := f.service.Delete(context.Background(), f.account, endpoint.ID); err != nil {
		t.Fatal(err)
	}
	f.run(2*time.Minute, time.Minute)
	if _, err := f.service.Get(context.Background(), f.account, endpoint.ID); !errors.Is(err, ErrNotFound) {
		t.Fatalf("delete is stuck: %v", err)
	}
	if got, want := f.spent(endpoint), Charge((6*time.Minute).Milliseconds(), CustomerRate(providerRate)); got != want {
		t.Fatalf("billed %d, want %d", got, want)
	}
}

func TestAccountStandingStopsAndRemovesEndpoints(t *testing.T) {
	f := newFixture(t)
	ctx := context.Background()
	endpoint := f.create("chat", testSpec())
	f.sweep()
	f.provider.load(t, endpoint.ID, 1)
	set := func(status string, leaving any) {
		t.Helper()
		if _, err := f.pool.Exec(ctx, `UPDATE accounts SET status = $1, deletion_requested_at = $2`, status, leaving); err != nil {
			t.Fatal(err)
		}
	}
	set("suspended", nil)
	f.run(time.Minute, time.Minute)
	f.want(endpoint.ID, StateReady, SuspendedAccount)
	if f.provider.workers(endpoint.ID) != 0 {
		t.Fatal("a suspended account keeps a worker")
	}
	set("active", nil)
	f.run(time.Minute, time.Minute)
	f.want(endpoint.ID, StateReady, NotSuspended)

	set("deleted_pending", f.clock.now())
	f.run(time.Minute, time.Minute)
	f.want(endpoint.ID, StateReady, SuspendedAccount)
	if _, err := f.pool.Exec(ctx, `DELETE FROM accounts`); err == nil {
		t.Fatal("an account was erased while its endpoint existed")
	}
	f.run(leavingGrace+2*time.Hour, time.Hour)
	if !f.provider.resources[endpoint.ID].gone {
		t.Fatal("a leaving account's endpoint was not deleted")
	}
	if _, err := f.pool.Exec(ctx, `DELETE FROM accounts`); err != nil {
		t.Fatalf("erase the account: %v", err)
	}
}

// The provider may stop late. That cost is Gregale's.
func TestMonthIsNeverBilledAboveItsCap(t *testing.T) {
	f := newFixture(t)
	ctx := context.Background()
	spec := testSpec()
	endpoint := f.create("chat", spec)
	f.sweep()
	hour := f.clock.now().Truncate(time.Hour)
	if _, err := f.pool.Exec(ctx, `INSERT INTO gpu_endpoint_usage (endpoint_id, hour, gpu_milliseconds, provider_rate_millicents, customer_rate_millicents)
		VALUES ($1, $2, 360000000, 100000, 105000)
		ON CONFLICT (endpoint_id, hour) DO UPDATE SET gpu_milliseconds = 360000000`, endpoint.ID, hour); err != nil {
		t.Fatal(err)
	}
	lowered := spec
	lowered.MonthlySpendCapMillicents /= 2
	if _, err := f.service.Update(ctx, f.account, endpoint.ID, lowered, nil, 1); err != nil {
		t.Fatal(err)
	}
	charges, err := f.service.BillableMonth(ctx, f.account, f.clock.now())
	if err != nil || len(charges) != 1 {
		t.Fatalf("charges %v: %v", charges, err)
	}
	if charges[0].ChargeMillicents != spec.MonthlySpendCapMillicents || f.spent(endpoint) <= spec.MonthlySpendCapMillicents {
		t.Fatalf("billed %d with a cap of %d", charges[0].ChargeMillicents, spec.MonthlySpendCapMillicents)
	}
}

func TestBillingDeliversEachChargeOnce(t *testing.T) {
	f := newFixture(t)
	ctx := context.Background()
	endpoint := f.create("chat", testSpec())
	f.sweep()
	f.provider.load(t, endpoint.ID, 1)
	f.run(30*time.Minute, time.Minute)

	later := f.clock.now().AddDate(0, 1, 0)
	if err := f.service.Bill(ctx, later, func(context.Context, ChargeStep) error { return errors.New("charged a month before billing began") }); err != nil {
		t.Fatal(err)
	}
	billed := map[string]int64{} // the provider keeps the first event per ID
	lost := true
	publish := func(_ context.Context, step ChargeStep) error {
		if _, seen := billed[step.ID()]; !seen {
			billed[step.ID()] = step.TargetMillicents - step.DeliveredMillicents
		}
		if lost {
			return errors.New("answer lost")
		}
		return nil
	}
	if err := f.service.Bill(ctx, time.Time{}, publish); err == nil {
		t.Fatal("a failed delivery was hidden")
	}
	lost = false
	for range 3 {
		if err := f.service.Bill(ctx, time.Time{}, publish); err != nil {
			t.Fatal(err)
		}
	}
	total := int64(0)
	for _, amount := range billed {
		total += amount
	}
	if owed := f.spent(endpoint); total != owed || len(billed) != 1 {
		t.Fatalf("billed %d in %d events, owed %d", total, len(billed), owed)
	}
}
