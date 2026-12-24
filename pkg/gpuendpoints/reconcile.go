package gpuendpoints

import (
	"context"
	"errors"
	"fmt"
	"sync"
	"time"

	"github.com/google/uuid"
	"golang.org/x/sync/errgroup"
)

const (
	leaseDuration = 2 * time.Minute
	// passTimeout ends provider calls well before the lease does, so the
	// result can still be written.
	passTimeout     = 90 * time.Second
	providerTimeout = 30 * time.Second
	commitTimeout   = 5 * time.Second
	sweepBatch      = 64
	// One slow provider call must not delay another endpoint's spend check.
	sweepWorkers = 16

	pollInterval  = 10 * time.Second
	usageInterval = time.Minute
	retryCeiling  = 10 * time.Minute
	// usageStaleAfter is how far behind provider usage may fall before
	// Gregale stops an endpoint it can no longer price.
	usageStaleAfter = 15 * time.Minute
	// createSettle is how long an unacknowledged create may take to appear at
	// the provider. A delete that finds nothing earlier is not final.
	createSettle    = 15 * time.Minute
	maxUsageWindows = 48
	// verifyInterval is how often a ready endpoint is applied again, which
	// notices a resource that vanished or drifted at the provider.
	verifyInterval = 10 * time.Minute
	// leavingGrace keeps a leaving account's endpoints, stopped, until a day
	// before the account itself is erased, so restoring it restores them.
	leavingGrace = 29 * 24 * time.Hour
)

// exposure is the most an endpoint can cost, at the customer's rate, before
// the next pass can stop it when its usage is behind by lag.
func exposure(workers int, lag time.Duration, customerRate int64) int64 {
	return Charge(int64(workers)*(lag+usageInterval).Milliseconds(), customerRate)
}

// checkCap refuses a cap so small that normal usage delay alone would hold
// the endpoint suspended.
func checkCap(spec Spec, providerRate int64) error {
	least := exposure(spec.MaxWorkers, usageStaleAfter, CustomerRate(providerRate))
	if spec.MonthlySpendCapMillicents <= least {
		return fmt.Errorf("%w: the monthly spend cap must be above %d millicents for %d workers of %s", ErrInvalid, least, spec.MaxWorkers, spec.GPUClass)
	}
	return nil
}

// Sweep runs one pass over every due endpoint and returns how many it
// handled. One failing endpoint does not stop the others.
func (s *Service) Sweep(ctx context.Context) (int, error) {
	ids, err := s.store.due(ctx, sweepBatch, s.now())
	if err != nil {
		return 0, err
	}
	var (
		workers  errgroup.Group
		mu       sync.Mutex
		handled  int
		failures []error
	)
	workers.SetLimit(sweepWorkers)
	for _, id := range ids {
		workers.Go(func() error {
			err := s.reconcile(ctx, id)
			mu.Lock()
			defer mu.Unlock()
			if errors.Is(err, ErrLeaseLost) {
				return nil
			}
			handled++
			if err != nil {
				failures = append(failures, fmt.Errorf("endpoint %s: %w", id, err))
			}
			return nil
		})
	}
	_ = workers.Wait()
	return handled, errors.Join(failures...)
}

// Run sweeps until ctx ends.
func (s *Service) Run(ctx context.Context, interval time.Duration) {
	ticker := time.NewTicker(interval)
	defer ticker.Stop()
	for {
		if _, err := s.Sweep(ctx); err != nil && ctx.Err() == nil {
			s.logger.WarnContext(ctx, "gpu endpoint sweep", "error", err)
		}
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
		}
	}
}

// pass is one leased visit to one endpoint.
type pass struct {
	*Service
	lease    lease
	endpoint Endpoint
	provider Provider
	account  standing
}

func (s *Service) reconcile(ctx context.Context, id uuid.UUID) error {
	now := s.now()
	endpoint, held, err := s.store.claim(ctx, id, now, now.Add(leaseDuration))
	if err != nil {
		return err
	}
	p := &pass{Service: s, lease: held, endpoint: endpoint}
	work, cancel := context.WithTimeout(ctx, passTimeout)
	defer cancel()
	result, finished, passErr := p.run(work)
	if finished || errors.Is(passErr, ErrLeaseLost) {
		return passErr
	}
	// The result must be stored even when the caller is shutting down.
	commit, cancelCommit := context.WithTimeout(context.WithoutCancel(ctx), commitTimeout)
	defer cancelCommit()
	return errors.Join(passErr, s.store.commit(commit, held, result, s.now()))
}

// run returns what to commit. finished means the lease is already released.
func (p *pass) run(ctx context.Context) (result passResult, finished bool, err error) {
	backend, err := p.registry.Resolve(p.endpoint.BackendID, p.endpoint.BackendFingerprint)
	if err != nil {
		return p.failed("backend_unavailable"), false, err
	}
	p.provider = backend.Provider
	if p.endpoint.State == StateDeleting {
		return p.delete(ctx)
	}
	if p.account, err = p.store.accountStanding(ctx, p.endpoint.AccountID); err != nil {
		return p.failed("store_unavailable"), false, err
	}
	if !p.account.leavingAt.IsZero() && p.now().Sub(p.account.leavingAt) >= leavingGrace {
		if _, err := p.store.RequestDelete(ctx, p.endpoint.AccountID, p.endpoint.ID, p.now()); err != nil {
			return p.failed("store_unavailable"), false, err
		}
		p.endpoint.State = StateDeleting
		return p.delete(ctx)
	}
	usageErr := p.meter(ctx)
	if errors.Is(usageErr, ErrLeaseLost) {
		return passResult{}, true, usageErr
	}
	result, err = p.apply(ctx)
	if result.errorCode == "" && usageErr != nil {
		result.errorCode = "usage_unavailable"
	}
	return result, false, errors.Join(err, usageErr)
}

// meter records provider usage and decides whether the endpoint may run. It
// comes before apply, so no pass starts workers on spend it has not checked.
func (p *pass) meter(ctx context.Context) error {
	if p.endpoint.ProvisionStartedAt.IsZero() {
		return nil
	}
	now := p.now()
	usageErr := p.collect(ctx, now)
	if errors.Is(usageErr, ErrLeaseLost) {
		return usageErr
	}
	spent, err := p.SpendThisMonth(ctx, p.endpoint)
	if err != nil {
		return errors.Join(usageErr, err)
	}
	reason := suspension(p.endpoint, p.account, spent, CustomerRate(p.endpoint.ProviderRate), now)
	if reason == p.endpoint.Suspended {
		return usageErr
	}
	endpoint, err := p.store.setSuspended(ctx, p.lease, reason, now)
	if err != nil {
		return errors.Join(usageErr, err)
	}
	p.endpoint = endpoint
	return usageErr
}

// mayRun reports whether the account may use compute at all.
func (a standing) mayRun() bool {
	return a.leavingAt.IsZero() && (a.status == "active" || a.status == "past_due")
}

func suspension(endpoint Endpoint, account standing, spent, customerRate int64, now time.Time) SuspendReason {
	if !account.mayRun() {
		return SuspendedAccount
	}
	// A cap stays reached for its month. Otherwise the shrinking exposure of
	// a stopped endpoint would start it again. Raising the cap clears it.
	if endpoint.Suspended == SuspendedSpendCap && monthStart(endpoint.SuspendedAt).Equal(monthStart(now)) {
		return SuspendedSpendCap
	}
	lag := now.Sub(endpoint.UsageThrough)
	if spent+exposure(endpoint.Spec.MaxWorkers, min(lag, usageStaleAfter), customerRate) >= endpoint.Spec.MonthlySpendCapMillicents {
		return SuspendedSpendCap
	}
	if lag > usageStaleAfter {
		return SuspendedUsageStale
	}
	return NotSuspended
}

// collect records usage hour by hour up to end. It stops at the first hour the
// provider has not finished.
func (p *pass) collect(ctx context.Context, end time.Time) error {
	// A withdrawn price closes the class to new endpoints. Existing ones keep
	// the last price, or their usage could not be billed or their delete end.
	rate := p.endpoint.ProviderRate
	if current := p.policy().rate(p.endpoint.BackendID, p.endpoint.Spec.GPUClass); current > 0 && current != rate {
		if err := p.store.setProviderRate(ctx, p.lease, current, p.now()); err != nil {
			return err
		}
		rate, p.endpoint.ProviderRate = current, current
	}
	hour := p.endpoint.UsageThrough.Truncate(time.Hour)
	for window := 0; window < maxUsageWindows && hour.Before(end); window++ {
		windowEnd := hour.Add(time.Hour)
		if windowEnd.After(end) {
			windowEnd = end
		}
		usage, err := p.usage(ctx, hour, windowEnd)
		if err != nil {
			return err
		}
		through := usage.CompleteThrough.UTC().Truncate(time.Microsecond)
		if through.After(windowEnd) {
			through = windowEnd
		}
		record := UsageRecord{EndpointID: p.endpoint.ID, Hour: hour, GPUMilliseconds: usage.GPUMilliseconds, ProviderRate: rate, CustomerRate: CustomerRate(rate)}
		if err := p.store.recordUsage(ctx, p.lease, record, p.endpoint.Spec.MonthlySpendCapMillicents, through, p.now()); err != nil {
			return err
		}
		if through.After(p.endpoint.UsageThrough) {
			p.endpoint.UsageThrough = through
		}
		if through.Before(windowEnd) {
			return nil
		}
		hour = hour.Add(time.Hour)
	}
	return nil
}

func (p *pass) usage(ctx context.Context, start, end time.Time) (Usage, error) {
	ctx, cancel := context.WithTimeout(ctx, providerTimeout)
	defer cancel()
	usage, err := p.provider.Usage(ctx, UsageRequest{EndpointID: p.endpoint.ID, ResourceID: p.endpoint.ProviderResourceID, Start: start, End: end})
	if err != nil {
		return Usage{}, fmt.Errorf("gpu endpoints: read usage: %w", err)
	}
	if usage.GPUMilliseconds < 0 || usage.GPUMilliseconds > MaxWorkersCeiling*end.Sub(start).Milliseconds() {
		return Usage{}, fmt.Errorf("%w: provider reported impossible usage", ErrUnavailable)
	}
	return usage, nil
}

// apply brings the provider to the desired generation.
func (p *pass) apply(ctx context.Context) (passResult, error) {
	endpoint := p.endpoint
	switch endpoint.State {
	case StateReady:
		if p.now().Sub(endpoint.VerifiedAt) < verifyInterval {
			return p.settled(StateReady, endpoint.ObservedGeneration, ""), nil
		}
	case StateFailed:
		return p.settled(StateFailed, endpoint.ObservedGeneration, endpoint.LastErrorCode), nil
	}
	if endpoint.ProvisionStartedAt.IsZero() {
		if !p.policy().Enabled || !p.account.mayRun() {
			return p.failed("closed"), nil
		}
		if err := p.store.markProvisionStarted(ctx, p.lease, p.now()); err != nil {
			return p.failed("store_unavailable"), err
		}
		p.endpoint.ProvisionStartedAt = p.now()
	}
	secrets, err := p.open(ctx, endpoint)
	if err != nil {
		return p.failed("secrets_unavailable"), err
	}
	call, cancel := context.WithTimeout(ctx, providerTimeout)
	defer cancel()
	seen, err := p.provider.Apply(call, ApplyRequest{
		EndpointID: endpoint.ID, ResourceID: endpoint.ProviderResourceID, Generation: endpoint.DesiredGeneration,
		Spec: endpoint.Spec, Secrets: secrets, Suspended: endpoint.Suspended != NotSuspended,
	})
	if errors.Is(err, ErrGone) && endpoint.ProviderResourceID != "" {
		// Forget the lost resource; the next pass makes a new one.
		p.logger.WarnContext(ctx, "gpu endpoint resource vanished at the provider", "endpoint", endpoint.ID, "resource", endpoint.ProviderResourceID)
		p.endpoint.ProviderResourceID = ""
		result := p.settled(StateProvisioning, endpoint.ObservedGeneration, "provider_resource_gone")
		result.nextAttemptAt = p.now()
		return result, nil
	}
	if errors.Is(err, ErrRejected) {
		return p.settled(StateFailed, endpoint.ObservedGeneration, "provider_rejected"), nil
	}
	if err != nil {
		return p.failed("provider_unavailable"), fmt.Errorf("gpu endpoints: apply: %w", err)
	}
	if seen.ResourceID == "" || endpoint.ProviderResourceID != "" && seen.ResourceID != endpoint.ProviderResourceID {
		return p.failed("provider_identity_changed"), fmt.Errorf("%w: provider answered for another resource", ErrConflict)
	}
	p.endpoint.ProviderResourceID = seen.ResourceID
	if seen.Status == ProviderReady && seen.Generation >= endpoint.DesiredGeneration {
		result := p.settled(StateReady, endpoint.DesiredGeneration, "")
		result.verifiedAt = p.now()
		return result, nil
	}
	result := p.settled(endpoint.State, min(seen.Generation, endpoint.DesiredGeneration), "")
	result.nextAttemptAt = p.now().Add(pollInterval)
	return result, nil
}

// delete stops compute, then keeps the record until its last usage is in.
func (p *pass) delete(ctx context.Context) (passResult, bool, error) {
	if p.endpoint.ProvisionStartedAt.IsZero() {
		return passResult{}, true, p.store.finishDelete(ctx, p.lease, p.now())
	}
	if p.endpoint.ComputeStoppedAt.IsZero() {
		wait, err := p.stopCompute(ctx)
		if err != nil {
			return p.failed("provider_unavailable"), false, err
		}
		if wait > 0 {
			result := p.settled(StateDeleting, p.endpoint.ObservedGeneration, "")
			result.nextAttemptAt = p.now().Add(wait)
			return result, false, nil
		}
	}
	if err := p.collect(ctx, p.endpoint.ComputeStoppedAt); err != nil {
		return p.failed("usage_unavailable"), errors.Is(err, ErrLeaseLost), err
	}
	if p.endpoint.UsageThrough.Before(p.endpoint.ComputeStoppedAt) {
		return p.settled(StateDeleting, p.endpoint.ObservedGeneration, ""), false, nil
	}
	return passResult{}, true, p.store.finishDelete(ctx, p.lease, p.now())
}

// stopCompute returns how long to wait before asking again, or zero once the
// provider holds nothing that can run.
func (p *pass) stopCompute(ctx context.Context) (time.Duration, error) {
	call, cancel := context.WithTimeout(ctx, providerTimeout)
	defer cancel()
	result, err := p.provider.Delete(call, DeleteRequest{EndpointID: p.endpoint.ID, ResourceID: p.endpoint.ProviderResourceID})
	if err != nil {
		return 0, fmt.Errorf("gpu endpoints: delete: %w", err)
	}
	now := p.now()
	settled := now.Sub(p.endpoint.ProvisionStartedAt) >= createSettle
	if !result.Gone || p.endpoint.ProviderResourceID == "" && !settled {
		return pollInterval, nil
	}
	if err := p.store.markComputeStopped(ctx, p.lease, now); err != nil {
		return 0, err
	}
	p.endpoint.ComputeStoppedAt = now
	return 0, nil
}

// settled is a pass without a retryable error. The endpoint is visited again
// for usage while the provider holds a resource.
func (p *pass) settled(state State, observed int64, code string) passResult {
	result := passResult{desiredGeneration: p.endpoint.DesiredGeneration, observedGeneration: observed, resourceID: p.endpoint.ProviderResourceID, state: state, errorCode: code}
	if !p.endpoint.ProvisionStartedAt.IsZero() || state == StateDeleting {
		result.nextAttemptAt = p.now().Add(usageInterval)
	}
	return result
}

// failed keeps the state and retries with backoff. An endpoint that may be
// running is retried at least once per usage interval, so its cap still holds.
func (p *pass) failed(code string) passResult {
	delay := retryCeiling
	if p.endpoint.Attempts < 6 {
		delay = pollInterval << p.endpoint.Attempts
	}
	if !p.endpoint.ProvisionStartedAt.IsZero() {
		delay = min(delay, usageInterval)
	}
	result := p.settled(p.endpoint.State, p.endpoint.ObservedGeneration, code)
	result.nextAttemptAt = p.now().Add(delay)
	return result
}

// StateCount is how many endpoints share a state. Unstopped are deletes the
// provider has repeatedly failed, so their GPUs may still run.
type StateCount struct {
	State                State
	Suspended            SuspendReason
	Endpoints, Unstopped int64
}

// Counts reports every endpoint that is not deleted.
func (s *Service) Counts(ctx context.Context) ([]StateCount, error) {
	rows, err := s.store.queries.CountByState(ctx, s.store.pool)
	if err != nil {
		return nil, fmt.Errorf("gpu endpoints: count: %w", err)
	}
	counts := make([]StateCount, len(rows))
	for i, row := range rows {
		counts[i] = StateCount{State: State(row.State), Suspended: SuspendReason(row.Suspended), Endpoints: row.Endpoints, Unstopped: row.Unstopped}
	}
	return counts, nil
}
