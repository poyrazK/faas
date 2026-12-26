// adr: 20261218082208
package secretsync

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"sort"
	"time"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/secretimport"
	core "github.com/onebox-faas/faas/pkg/secretsync"
	"github.com/onebox-faas/faas/pkg/state"
)

const (
	// leaseFor bounds one run: a provider read (30 s timeout) plus the
	// writes. An apid that dies mid-run frees the sync after it.
	leaseFor = 5 * time.Minute
	// runFor ends a run before its lease does: a release start moves a sync
	// whose lease expired, and a run must not write the old scope after that.
	runFor = leaseFor - 30*time.Second
	// claimBatch is how many due syncs one tick runs.
	claimBatch = 20
	// backoffCap caps the wait after failures (ADR §6).
	backoffCap = time.Hour
	// disableAfter is how long a revoked token keeps failing before the sync
	// is disabled until a new token is set (ADR §6).
	disableAfter = time.Hour
)

// Runner runs syncs. Owner names this apid's leases.
type Runner struct {
	Host  Host
	Owner string
	Now   func() time.Time
}

func (r Runner) now() time.Time {
	if r.Now != nil {
		return r.Now().UTC()
	}
	return time.Now().UTC()
}

// Outcome is what one run did.
type Outcome struct {
	Status      string
	ErrorCode   string
	Plan        *core.Plan
	ChangedKeys []string
	Err         error // the failure, value-free; nil on success or a pause
	digest      string
}

// RunOptions shape one run. Adopt and Token are for a sync's first run at
// create; DryRun plans without writing or recording.
type RunOptions struct {
	ConfirmRemovals bool
	Adopt           bool
	DryRun          bool
	// Token, when set, is used instead of opening the stored one (a create
	// before the sync is saved).
	Token string
}

// Tick runs due syncs, leasing each one just before its run so none waits
// under a lease that is running out. A failed run is recorded on its sync and
// never stops the others.
func (r Runner) Tick(ctx context.Context) (int, error) {
	for n := range claimBatch {
		if ctx.Err() != nil {
			return n, ctx.Err()
		}
		due, err := r.Host.Store().ClaimDueSecretSyncs(ctx, r.Owner, r.now(), leaseFor, 1)
		if err != nil {
			return n, fmt.Errorf("secret sync: claim due: %w", err)
		}
		if len(due) == 0 {
			return n, nil
		}
		r.Run(ctx, due[0], RunOptions{})
	}
	return claimBatch, nil
}

// Run reads the source, plans and applies one run under a lease the caller
// holds, then records it.
func (r Runner) Run(ctx context.Context, sync state.SecretSync, opts RunOptions) Outcome {
	runCtx, cancel := context.WithTimeout(ctx, runFor)
	defer cancel()
	out := r.run(runCtx, sync, opts)
	r.record(ctx, sync, out)
	return out
}

// Preview plans a run without writing or recording: a create's --dry-run,
// with the token the request carries.
func (r Runner) Preview(ctx context.Context, sync state.SecretSync, opts RunOptions) Outcome {
	opts.DryRun = true
	return r.run(ctx, sync, opts)
}

func (r Runner) run(ctx context.Context, sync state.SecretSync, opts RunOptions) Outcome {
	store := r.Host.Store()
	owner, err := store.AccountByID(ctx, sync.AccountID)
	if err != nil {
		return failed(core.CodeProviderUnavailable, fmt.Errorf("load owner: %w", err))
	}
	target, err := r.target(ctx, owner, sync)
	if err != nil {
		return failed(core.ErrorCode(err), err)
	}
	token := opts.Token
	if token == "" {
		token, err = r.Host.OpenToken(sync.AccountID, sync.TokenSealed)
		if err != nil {
			return failed(core.CodeProviderAuthFailed, errors.New("the stored token could not be opened; set a new one"))
		}
	}
	pairs, err := r.Host.Fetch(ctx, sync.Provider, sync.SourceRef, token)
	if err != nil {
		return failed(core.ErrorCode(err), err)
	}
	owned := []string{}
	if sync.ID != "" {
		if owned, err = store.ListSecretSyncKeys(ctx, sync.ID); err != nil {
			return failed(core.CodeProviderUnavailable, fmt.Errorf("list owned keys: %w", err))
		}
	}
	secrets, err := target.secrets(ctx)
	if err != nil {
		return failed(core.CodeProviderUnavailable, fmt.Errorf("list target secrets: %w", err))
	}
	digest := core.Digest(r.Host.DigestKey(), core.DigestInput{Pairs: pairs, Prefix: sync.KeyPrefix, Only: sync.OnlyKeys, Owned: owned, Target: ownedState(secrets, owned)})
	if !opts.DryRun && digest == sync.AppliedDigest && !opts.ConfirmRemovals && sync.Status != state.SecretSyncPausedLargeRemoval {
		return Outcome{Status: state.SecretSyncActive, ChangedKeys: []string{}}
	}
	limits, ok := api.LimitsFor(owner.Plan)
	if !ok {
		return failed(core.CodeProviderUnavailable, fmt.Errorf("unknown plan %q", owner.Plan))
	}
	plan := r.plan(sync, secrets, pairs, owned, limits, opts)
	out := Outcome{Plan: &plan}
	// An unconfirmed large removal is a pause, not a failure; Blocked
	// reports it too, so it is checked first.
	if plan.LargeRemoval {
		out.Status = state.SecretSyncPausedLargeRemoval
		return out
	}
	if err := plan.Blocked(); err != nil {
		out.Status, out.ErrorCode, out.Err = state.SecretSyncFailing, core.ErrorCode(err), err
		return out
	}
	if over := target.overLimit(ctx, plan, limits); over != nil {
		out.Status, out.ErrorCode, out.Err = state.SecretSyncFailing, core.CodeTargetLimit, over
		return out
	}
	if opts.DryRun {
		out.Status, out.ChangedKeys = state.SecretSyncActive, changedKeys(plan)
		return out
	}
	if err := r.apply(ctx, sync, plan, target); err != nil {
		out.Status, out.ErrorCode, out.Err = state.SecretSyncFailing, core.ErrorCode(err), err
		if out.ErrorCode == "" {
			out.ErrorCode = core.CodeProviderUnavailable
		}
		return out
	}
	out.Status, out.ChangedKeys = state.SecretSyncActive, changedKeys(plan)
	// The digest is recorded only after a write that went through, so a
	// failed apply is retried in full next time.
	out.digest = r.appliedDigest(ctx, target, sync, pairs, r.ownedAfter(owned, plan))
	if sync.RestartOnChange && len(out.ChangedKeys) > 0 {
		if err := target.restart(ctx); err != nil {
			r.Host.Log().Warn("secret sync: restart after change failed", "sync", sync.ID, "err", err)
		}
	}
	return out
}

// appliedDigest is the digest after a write: the target is read again, so
// the recorded state is what the write left. When the read fails the digest
// is left empty and the next run re-plans in full.
func (r Runner) appliedDigest(ctx context.Context, target runTarget, sync state.SecretSync, pairs []secretimport.Pair, owned []string) string {
	secrets, err := target.secrets(ctx)
	if err != nil {
		return ""
	}
	return core.Digest(r.Host.DigestKey(), core.DigestInput{Pairs: pairs, Prefix: sync.KeyPrefix, Only: sync.OnlyKeys, Owned: owned, Target: ownedState(secrets, owned)})
}

// ownedState lists "KEY=fingerprint" for the owned keys the target holds.
func ownedState(secrets []AppSecret, owned []string) []string {
	isOwned := map[string]bool{}
	for _, k := range owned {
		isOwned[k] = true
	}
	out := []string{}
	for _, s := range secrets {
		if isOwned[s.Key] {
			out = append(out, s.Key+"="+s.Fingerprint)
		}
	}
	return out
}

// plan builds the run's plan from the target's secrets.
func (r Runner) plan(sync state.SecretSync, secrets []AppSecret, pairs []secretimport.Pair, owned []string, limits api.Limits, opts RunOptions) core.Plan {
	isOwned := map[string]bool{}
	for _, k := range owned {
		isOwned[k] = true
	}
	target := core.Target{Owned: map[string]string{}, Other: map[string]bool{}}
	for _, s := range secrets {
		if isOwned[s.Key] {
			target.Owned[s.Key] = s.Fingerprint
		} else {
			target.Other[s.Key] = true
		}
	}
	plan := core.BuildPlan(pairs, target, core.Options{
		Prefix: sync.KeyPrefix, Only: sync.OnlyKeys, Adopt: opts.Adopt, ConfirmRemovals: opts.ConfirmRemovals,
		ValueMaxBytes: limits.SecretValueMaxBytes, Fingerprint: r.Host.Fingerprint,
	})
	return plan
}

// apply writes the plan and moves key ownership. Ownership of new keys is
// claimed before the write, so a key another sync owns in the target is
// refused before anything changes; removed keys are released after.
func (r Runner) apply(ctx context.Context, sync state.SecretSync, plan core.Plan, target runTarget) error {
	if !plan.Changed() {
		return nil
	}
	store := r.Host.Store()
	var claim []string
	for _, p := range append(slices.Clone(plan.Create), plan.Adopt...) {
		claim = append(claim, p.Key)
	}
	if len(claim) > 0 {
		if err := store.ClaimSecretSyncKeys(ctx, sync.ID, sync.Target(), claim); err != nil {
			if errors.Is(err, state.ErrConflict) {
				return &core.FetchError{Code: core.CodeSourceInvalid, Err: errors.New("another sync already manages one of the source's keys in this target")}
			}
			return fmt.Errorf("claim keys: %w", err)
		}
	}
	writes := append(append(slices.Clone(plan.Create), plan.Update...), plan.Adopt...)
	err := target.apply(ctx, "sync:"+sync.ID, writes, plan.Remove)
	if err != nil {
		// Keys claimed for creates that were never written are released, so
		// they don't block a later run; existing keys stay owned.
		_ = store.ReleaseSecretSyncKeys(context.WithoutCancel(ctx), sync.ID, keysOf(plan.Create))
		return err
	}
	if len(plan.Remove) > 0 {
		if err := store.ReleaseSecretSyncKeys(ctx, sync.ID, plan.Remove); err != nil {
			return fmt.Errorf("release removed keys: %w", err)
		}
	}
	return nil
}

func (r Runner) ownedAfter(owned []string, plan core.Plan) []string {
	set := map[string]bool{}
	for _, k := range owned {
		set[k] = true
	}
	for _, p := range append(slices.Clone(plan.Create), plan.Adopt...) {
		set[p.Key] = true
	}
	for _, k := range plan.Remove {
		delete(set, k)
	}
	out := make([]string, 0, len(set))
	for k := range set {
		out = append(out, k)
	}
	sort.Strings(out)
	return out
}

// record writes the run's outcome under the lease, with the next run time.
func (r Runner) record(ctx context.Context, sync state.SecretSync, out Outcome) {
	now := r.now()
	interval := r.Host.Interval()
	run := state.SecretSyncRun{SyncID: sync.ID, LeaseOwner: r.Owner, Status: out.Status, ErrorCode: out.ErrorCode,
		ChangedKeys: out.ChangedKeys, At: now, NextRunAt: now.Add(interval), AppliedDigest: out.digest}
	if run.ChangedKeys == nil {
		run.ChangedKeys = []string{}
	}
	switch out.Status {
	case state.SecretSyncActive:
		// An unchanged source carries no digest: the stored one stands.
		run.Succeeded = true
	case state.SecretSyncFailing:
		run.NextRunAt = now.Add(backoff(sync, now, interval))
		if out.ErrorCode == core.CodeProviderAuthFailed && !sync.FailingSince.IsZero() && now.Sub(sync.FailingSince) >= disableAfter {
			run.Status = state.SecretSyncDisabled
		}
	case state.SecretSyncPausedLargeRemoval:
		// Held until confirmed: the loop keeps checking the source, so a
		// provider that recovers clears the pause on its own.
	}
	ctx = context.WithoutCancel(ctx)
	if err := r.Host.Store().RecordSecretSyncRun(ctx, run); err != nil {
		r.Host.Log().Warn("secret sync: record run", "sync", sync.ID, "err", err)
	}
	r.audit(ctx, sync, run, out)
}

func (r Runner) audit(ctx context.Context, sync state.SecretSync, run state.SecretSyncRun, out Outcome) {
	data := map[string]any{"sync_id": sync.ID, "source": sync.SourceRef, "target": sync.Target(), "status": run.Status}
	switch {
	case run.Status == state.SecretSyncActive && len(out.ChangedKeys) > 0:
		data["changed_keys"] = out.ChangedKeys
		r.Host.Audit(ctx, "secret.sync.applied", &sync.AccountID, data)
	case run.Status == state.SecretSyncPausedLargeRemoval && sync.Status != state.SecretSyncPausedLargeRemoval && out.Plan != nil:
		data["remove_count"] = len(out.Plan.Remove)
		r.Host.Audit(ctx, "secret.sync.paused", &sync.AccountID, data)
	case run.Status == state.SecretSyncFailing || run.Status == state.SecretSyncDisabled:
		// One row per change of state, not one per retry.
		if sync.Status != run.Status || sync.LastErrorCode != run.ErrorCode {
			data["error_code"] = run.ErrorCode
			r.Host.Audit(ctx, "secret.sync.failed", &sync.AccountID, data)
		}
	}
}

// backoff doubles the wait with the time already failing, between the
// interval and backoffCap.
func backoff(sync state.SecretSync, now time.Time, interval time.Duration) time.Duration {
	wait := interval
	if !sync.FailingSince.IsZero() {
		wait = max(interval, now.Sub(sync.FailingSince))
	}
	return min(wait, backoffCap)
}

func failed(code string, err error) Outcome {
	if code == "" {
		code = core.CodeProviderUnavailable
	}
	return Outcome{Status: state.SecretSyncFailing, ErrorCode: code, Err: err}
}

func changedKeys(plan core.Plan) []string {
	out := append(append(append(keysOf(plan.Create), keysOf(plan.Update)...), keysOf(plan.Adopt)...), plan.Remove...)
	sort.Strings(out)
	return out
}

func keysOf(pairs []secretimport.Pair) []string {
	out := make([]string, 0, len(pairs))
	for _, p := range pairs {
		out = append(out, p.Key)
	}
	return out
}
