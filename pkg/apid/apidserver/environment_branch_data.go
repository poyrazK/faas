package apidserver

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"sort"
	"time"

	"github.com/google/uuid"
	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/apid/previewdb"
	"github.com/onebox-faas/faas/pkg/db"
	"github.com/onebox-faas/faas/pkg/managedpostgres"
	"github.com/onebox-faas/faas/pkg/objectstorage"
	"github.com/onebox-faas/faas/pkg/state"
)

// ADR-20261031193635 slices 2 and 3: the branch data reconciler. A branch
// whose parent binds managed PostgreSQL or object storage starts with its
// data pending. The reconciler restores each source database as of the
// branch point (a Neon point-in-time branch) and gives each source bucket an
// overlay bucket (environment_branch_objects.go), binds the copies into the
// branch's scope with fresh credentials, marks the data ready and primes the
// branch's workloads, which stay dark until then. It also deletes the copies
// of branches that are gone.

const (
	environmentBranchDataInterval    = 5 * time.Second
	environmentBranchDataLease       = 10 * time.Minute
	environmentBranchDataBatch       = 10
	environmentBranchDataMaxAttempts = 20
	// A transient copy error is kept off the branch's status for its first
	// attempts (5, 10 and 20 s apart): Neon often answers "unavailable" or
	// "conflict" while it makes a point-in-time branch, and the copy then
	// finishes on its own. Limits and permanent failures show at once.
	environmentBranchDataQuietAttempts = 3
	// A copy or binding the provider is still making is checked again
	// without spending an attempt (environmentBranchDataInProgressDelay), for
	// environmentBranchDataInProgressBudget from the branch's creation. A
	// Neon point-in-time branch is usually ready within seconds, and the
	// doubling retry delay of a failed attempt kept such branches pending
	// for 20-30 s.
	environmentBranchDataInProgressRetry  = time.Second
	environmentBranchDataInProgressBudget = 10 * time.Minute
)

// environmentBranchPointLag is how far before its creation a branch reads
// its parent's data: as old as a latest restore's, so the provider can
// restore it at once (owner decision 2026-11-28). A point at the moment of
// creation could not be restored for another 2 s, and every branch with a
// database copy waited for it. The store takes it off its own clock, the one
// the branch's and the databases' creation times come from.
const environmentBranchPointLag = managedpostgres.LatestRestoreLag

// environmentBranchCopyPoint is the point a branch copies source as of, and
// false for a source made after the branch, which has nothing to copy. A
// source made between the branch point and the branch's creation is copied
// as of its own creation, the earliest point it can be restored to
// (Database.RestoreRange); any other as of the branch point. A branch made
// before 2026-11-28 has its point at its creation, so nothing falls between.
func environmentBranchCopyPoint(branch state.ProjectEnvironmentBranch, source managedpostgres.Database) (time.Time, bool) {
	// Restore points are microseconds; round the creation up, because a
	// point before it is refused.
	created := source.CreatedAt.UTC()
	if t := created.Truncate(time.Microsecond); t.Before(created) {
		created = t.Add(time.Microsecond)
	}
	switch {
	case !branch.CreatedAt.IsZero() && source.CreatedAt.After(branch.CreatedAt):
		return time.Time{}, false
	case created.After(branch.BranchPoint):
		return created, true
	default:
		return branch.BranchPoint, true
	}
}

// errEnvironmentBranchDataInProgress marks a copy or binding that is still
// being made, which is not a failed attempt.
var errEnvironmentBranchDataInProgress = errors.New("environment branch data is still being copied")

func (s *server) runEnvironmentBranchDataReconciler(ctx context.Context) {
	store, ok := s.store.(state.ProjectEnvironmentBranchDataStore)
	if !ok {
		return
	}
	wake := s.environmentBranchDataWakeChannel()
	var lastSweep time.Time
	for {
		now := time.Now().UTC()
		// Fast passes for copies in progress skip the orphan sweeps, which
		// keep the ordinary interval.
		sweep := now.Sub(lastSweep) >= environmentBranchDataInterval
		if sweep {
			lastSweep = now
		}
		soon, err := s.reconcileEnvironmentBranchDataPass(ctx, store, now, sweep)
		if err != nil && ctx.Err() == nil && s.log != nil {
			s.log.Warn("environment branch data reconcile failed", "err", err)
		}
		delay := environmentBranchDataInterval
		if soon {
			delay = environmentBranchDataInProgressRetry
		}
		timer := time.NewTimer(delay)
		select {
		case <-ctx.Done():
			timer.Stop()
			return
		case <-timer.C:
		case <-wake:
			timer.Stop()
		}
	}
}

// environmentBranchDataWakeChannel is the reconciler's wake-up: a branch
// created with pending data starts its copy at once instead of on the next
// tick.
func (s *server) environmentBranchDataWakeChannel() chan struct{} {
	s.environmentBranchDataWakeOnce.Do(func() { s.environmentBranchDataWake = make(chan struct{}, 1) })
	return s.environmentBranchDataWake
}

func (s *server) wakeEnvironmentBranchData() {
	select {
	case s.environmentBranchDataWakeChannel() <- struct{}{}:
	default:
	}
}

// reconcileEnvironmentBranchData deletes orphaned copies, then copies the
// data of due branches, one bounded batch of each.
func (s *server) reconcileEnvironmentBranchData(ctx context.Context, store state.ProjectEnvironmentBranchDataStore, now time.Time) error {
	_, err := s.reconcileEnvironmentBranchDataPass(ctx, store, now, true)
	return err
}

// environmentBranchDataInProgressDelay is when a copy still in progress is
// checked again: every second while a quick copy is expected, then less
// often, so a slow restore does not cost a provider round trip a second.
func environmentBranchDataInProgressDelay(age time.Duration) time.Duration {
	switch {
	case age < 30*time.Second:
		return environmentBranchDataInProgressRetry
	case age < 2*time.Minute:
		return 2 * time.Second
	default:
		return environmentBranchDataInterval
	}
}

// reconcileEnvironmentBranchDataPass is one reconcile; soon reports a copy
// still in progress, which the reconciler checks again shortly.
func (s *server) reconcileEnvironmentBranchDataPass(ctx context.Context, store state.ProjectEnvironmentBranchDataStore, now time.Time, sweep bool) (soon bool, _ error) {
	var errs error
	if sweep {
		errs = s.reconcileOrphanedEnvironmentBranchDatabasesAndBuckets(ctx, store, now)
	}
	for range environmentBranchDataBatch {
		lease := uuid.NewString()
		branch, err := store.ClaimProjectEnvironmentBranchData(ctx, lease, now, environmentBranchDataLease)
		if errors.Is(err, state.ErrNotFound) {
			break
		}
		if err != nil {
			return soon, errors.Join(errs, err)
		}
		copyErr := s.copyEnvironmentBranchData(ctx, store, branch, now)
		if copyErr == nil {
			if err := store.CompleteProjectEnvironmentBranchData(ctx, branch.EnvironmentID, lease); err != nil {
				errs = errors.Join(errs, err)
				continue
			}
			s.activateEnvironmentBranch(ctx, store, branch)
			continue
		}
		if age := now.Sub(environmentBranchDataInProgressSince(branch, copyErr)); environmentBranchDataInProgress(copyErr) && age < environmentBranchDataInProgressBudget {
			if err := store.DeferProjectEnvironmentBranchData(ctx, branch.EnvironmentID, lease, now.Add(environmentBranchDataInProgressDelay(age))); err != nil {
				errs = errors.Join(errs, err)
			}
			soon = true
			continue
		}
		attempts := branch.DataAttempts + 1
		failed := environmentBranchDataPermanent(copyErr) || attempts >= environmentBranchDataMaxAttempts
		next := now.Add(environmentBranchDataRetryDelay(attempts))
		if err := store.RetryProjectEnvironmentBranchData(ctx, branch.EnvironmentID, lease, next, environmentBranchDataStatus(copyErr, attempts, failed), failed); err != nil {
			errs = errors.Join(errs, err)
		}
		if s.log != nil {
			s.log.Warn("environment branch data copy did not finish", "environment_id", branch.EnvironmentID,
				"environment", branch.Slug, "attempt", attempts, "failed", failed, "err", copyErr)
		}
	}
	return soon, errs
}

func environmentBranchDataInProgress(err error) bool {
	return errors.Is(err, errEnvironmentBranchDataInProgress) || errors.Is(err, errDatabaseCopyInProgress)
}

// copyStartedError is a copy or binding still being made, with when it was
// made.
type copyStartedError struct {
	at  time.Time
	err error
}

func (e *copyStartedError) Error() string { return e.err.Error() }
func (e *copyStartedError) Unwrap() error { return e.err }

// copyStarted records that err is about a database or binding made at at.
// The latest time wins: a new binding of an older database starts its own
// budget.
func copyStarted(at time.Time, err error) error {
	if err == nil || at.IsZero() {
		return err
	}
	var inner *copyStartedError
	if errors.As(err, &inner) && !inner.at.Before(at) {
		return err
	}
	return &copyStartedError{at: at, err: err}
}

// environmentBranchDataInProgressSince is when the in-progress budget of a
// copy still being made started: when its database was made, or when the
// branch was if that is later. A branch whose copy could not start for a
// while (prod 2026-11-28: stale usage refused an empty PR database for two
// hours) used to spend an attempt, and wait up to 10 minutes, each time it
// found the copy it finally started still provisioning.
func environmentBranchDataInProgressSince(branch state.ProjectEnvironmentBranch, err error) time.Time {
	since := branch.CreatedAt
	var started *copyStartedError
	if errors.As(err, &started) && started.at.After(since) {
		since = started.at
	}
	return since
}

// reconcileOrphanedEnvironmentBranchDatabasesAndBuckets deletes one bounded
// batch of the database copies and buckets of branches that are gone.
func (s *server) reconcileOrphanedEnvironmentBranchDatabasesAndBuckets(ctx context.Context, store state.ProjectEnvironmentBranchDataStore, now time.Time) error {
	errs := s.reconcileOrphanedEnvironmentBranchBuckets(ctx, now)
	for range environmentBranchDataBatch {
		lease := uuid.NewString()
		row, err := store.ClaimOrphanedProjectEnvironmentBranchDatabase(ctx, lease, now, environmentBranchDataLease)
		if errors.Is(err, state.ErrNotFound) {
			break
		}
		if err != nil {
			return errors.Join(errs, err)
		}
		if err := s.deleteEnvironmentBranchDatabase(ctx, row); err != nil {
			errs = errors.Join(errs, fmt.Errorf("delete branch database copy %s: %w", row.CopyName, err))
			continue // the lease lapses and a later pass retries
		}
		if err := store.RemoveProjectEnvironmentBranchDatabase(ctx, row.ID, lease); err != nil {
			errs = errors.Join(errs, err)
		}
	}
	return errs
}

// reconcileOrphanedEnvironmentBranchBuckets empties and deletes one bounded
// batch of the buckets of branches that are gone.
func (s *server) reconcileOrphanedEnvironmentBranchBuckets(ctx context.Context, now time.Time) error {
	store, ok := s.store.(state.ProjectEnvironmentBranchBucketStore)
	if !ok {
		return nil
	}
	var errs error
	for range environmentBranchDataBatch {
		lease := uuid.NewString()
		row, err := store.ClaimOrphanedProjectEnvironmentBranchBucket(ctx, lease, now, environmentBranchDataLease)
		if errors.Is(err, state.ErrNotFound) {
			break
		}
		if err != nil {
			return errors.Join(errs, err)
		}
		if err := s.deleteEnvironmentBranchBucket(ctx, row); err != nil {
			errs = errors.Join(errs, fmt.Errorf("delete branch bucket for source %s: %w", row.SourceBucketID, err))
			continue // the lease lapses and a later pass retries
		}
		if err := store.RemoveProjectEnvironmentBranchBucket(ctx, row.ID, lease); err != nil {
			errs = errors.Join(errs, err)
		}
	}
	return errs
}

func environmentBranchDataRetryDelay(attempt int) time.Duration {
	delay := 5 * time.Second
	for i := 1; i < attempt && delay < 10*time.Minute; i++ {
		delay *= 2
	}
	return min(delay, 10*time.Minute)
}

// Permanent errors fail the branch's data instead of retrying: the plan
// forbids the copy, or the request can never succeed.
func environmentBranchDataPermanent(err error) bool {
	return errors.Is(err, errEnvironmentBranchBucketLimit) || errors.Is(err, managedpostgres.ErrQuotaExceeded) ||
		errors.Is(err, managedpostgres.ErrInvalid) || errors.Is(err, managedpostgres.ErrUnsupported)
}

// environmentBranchDataStatus is the data error a failed attempt leaves on
// the branch: none while a transient error is within its quiet attempts, so
// the owner sees the copy as pending rather than the provider as down.
func environmentBranchDataStatus(err error, attempts int, failed bool) string {
	transient := !environmentBranchDataPermanent(err) && !errors.Is(err, errEnvironmentBranchPreviewDatabaseLimit)
	if transient && !failed && attempts <= environmentBranchDataQuietAttempts {
		return ""
	}
	return environmentBranchDataMessage(err)
}

// environmentBranchDataMessage is what the branch reports to its owner. It
// never carries provider text.
func environmentBranchDataMessage(err error) string {
	switch {
	case errors.Is(err, errEnvironmentBranchBucketLimit):
		return errEnvironmentBranchBucketLimit.Error()
	case errors.Is(err, objectstorage.ErrUnavailable), errors.Is(err, state.ErrObjectUsageStale):
		return "object storage is unavailable; retrying"
	case errors.Is(err, errEnvironmentBranchPreviewDatabaseLimit):
		return errEnvironmentBranchPreviewDatabaseLimit.Error()
	case errors.Is(err, managedpostgres.ErrQuotaExceeded):
		return "the plan has no room for a copy of the parent's database; a branch that lives 7 days or less takes a place in the plan's PostgreSQL branch allowance, a longer one a free database slot, and either needs point-in-time restore"
	case errors.Is(err, managedpostgres.ErrInvalid), errors.Is(err, managedpostgres.ErrUnsupported):
		return "the parent's database cannot be restored to the branch point"
	case errors.Is(err, managedpostgres.ErrUnavailable):
		return "managed PostgreSQL is unavailable; retrying"
	default:
		return "copying the parent's database did not finish; retrying"
	}
}

// environmentBranchDatabaseTTL ends a database copy with its branch. A branch
// that lives at most api.ManagedPostgresAllowanceBranchTTLMax makes a copy
// that sits in the plan's PostgreSQL branch allowance instead of its database
// limit (ADR-20261106103654 amendment 1); a longer one makes an ordinary
// restore that still ends on its own. The TTL is counted from the branch
// point, which every retry shares, so a retry adopts the same copy. The copy
// is restored after the branch is created, so it never ends before the
// branch does; the branch's delete removes it either way.
func environmentBranchDatabaseTTL(branch state.ProjectEnvironmentBranch, point time.Time) time.Duration {
	// Rounded up, so the copy never ends a fraction of a second early.
	ttl := (branch.ExpiresAt.Sub(point) + time.Second - 1).Truncate(time.Second)
	if branch.ExpiresAt.Sub(branch.CreatedAt) <= api.ManagedPostgresAllowanceBranchTTLMax {
		ttl = min(ttl, api.ManagedPostgresAllowanceBranchTTLMax)
	}
	return max(min(ttl, managedpostgres.MaxBranchTTL), managedpostgres.MinBranchTTL)
}

// environmentBranchDatabaseName is the copy's deterministic name: one copy
// per source database per branch environment.
func environmentBranchDatabaseName(branch state.ProjectEnvironmentBranch, sourceDatabaseID string) string {
	sum := sha256.Sum256([]byte(branch.EnvironmentID + "\x00" + sourceDatabaseID))
	return "br-" + branch.Slug + "-" + hex.EncodeToString(sum[:6])
}

// copyEnvironmentBranchData restores each database the parent binds as of
// the branch point, overlays each bucket it binds, and binds the copies into
// the branch's scope once per parent binding. Every step is idempotent, so a
// retry resumes.
func (s *server) copyEnvironmentBranchData(ctx context.Context, store state.ProjectEnvironmentBranchDataStore, branch state.ProjectEnvironmentBranch, now time.Time) error {
	ctx, acct, project, err := s.environmentBranchOwner(ctx, branch)
	if err != nil {
		return err
	}
	apps, snapshot, err := s.captureProjectEnvironmentValues(ctx, acct, project, branch.ParentSlug)
	if err != nil {
		return err
	}
	plans, err := s.planProjectEnvironmentBindingClonesFor(ctx, acct, apps, snapshot.ValueScopes, false, true)
	if err != nil {
		return err
	}
	if err := s.copyEnvironmentBranchDatabases(ctx, store, acct, branch, plans, now); err != nil {
		return err
	}
	return s.overlayEnvironmentBranchBuckets(ctx, acct, branch, plans)
}

// environmentBranchOwner resolves the account a branch's data belongs to the
// way a request does: the project's resource owner, which is the
// organization's account for a company project that owns its resources. A
// company project's managed PostgreSQL work carries the organization's
// ownership, as projectaccess sets it on a request.
func (s *server) environmentBranchOwner(ctx context.Context, branch state.ProjectEnvironmentBranch) (context.Context, state.Account, state.Project, error) {
	project, err := s.store.ProjectByID(ctx, branch.ProjectID)
	if err != nil {
		return ctx, state.Account{}, state.Project{}, err
	}
	ctx, acct, err := s.environmentProjectOwner(ctx, project)
	if err != nil {
		return ctx, state.Account{}, state.Project{}, err
	}
	if acct.ID != branch.AccountID {
		return ctx, state.Account{}, state.Project{}, state.ErrConflict
	}
	return ctx, acct, project, nil
}

// environmentProjectOwner is the account a project's environment work runs
// as, with the organization's managed PostgreSQL ownership on ctx for a
// company project.
func (s *server) environmentProjectOwner(ctx context.Context, project state.Project) (context.Context, state.Account, error) {
	acct, err := state.ProjectResourceAccount(ctx, s.store, project)
	if err != nil {
		return ctx, state.Account{}, err
	}
	if project.OrgID != "" {
		org, err := s.store.OrgByID(ctx, project.OrgID)
		if err != nil {
			return ctx, state.Account{}, err
		}
		if !org.Personal {
			ctx = managedpostgres.WithOwnership(ctx, org.ID, acct.ResourceOwnerID())
		}
	}
	return ctx, acct, nil
}

// copyEnvironmentBranchDatabases restores each database the parent binds as
// of the branch point and binds the copy into the branch's scope.
func (s *server) copyEnvironmentBranchDatabases(ctx context.Context, store state.ProjectEnvironmentBranchDataStore, acct state.Account, branch state.ProjectEnvironmentBranch, plans []projectEnvironmentBindingClone, now time.Time) error {
	sources := map[string]managedpostgres.Database{}
	for _, plan := range plans {
		if plan.kind == "managed_postgres" {
			sources[plan.database.ID] = plan.database
		}
	}
	if len(sources) == 0 {
		return nil
	}
	if s.managedPostgres == nil || s.managedPostgresBindings == nil {
		return managedpostgres.ErrUnavailable
	}
	ids := make([]string, 0, len(sources))
	for id := range sources {
		ids = append(ids, id)
	}
	sort.Strings(ids)
	var copies, empties []string
	points := map[string]time.Time{}
	for _, id := range ids {
		switch environmentBranchDatabaseMode(branch, sources[id]) {
		case managedpostgres.PreviewsCopy:
			point, ok := environmentBranchCopyPoint(branch, sources[id])
			if !ok {
				// Bound to the parent after the branch was made: nothing to
				// copy, and a restore before its creation would fail the
				// branch's data for good.
				if s.log != nil {
					s.log.Info("environment branch skips a database made after it", "environment_id", branch.EnvironmentID, "database_id", id)
				}
				continue
			}
			copies, points[id] = append(copies, id), point
		case managedpostgres.PreviewsEmpty:
			empties = append(empties, id)
		}
	}
	// The provider cannot restore to an instant it has not yet archived: a
	// point a few hundred milliseconds old is refused as invalid, which fails
	// the branch's data for good. Branch create wakes the reconciler at once,
	// so wait until each copy's point is as old as a latest restore's (prod
	// 2026-11-24: a copy 112 ms after the point was refused). Waiting is not
	// a failed attempt.
	for _, id := range copies {
		if wait := points[id].Add(managedpostgres.LatestRestoreLag).Sub(now); wait > 0 {
			return fmt.Errorf("the copy point of database %s is %s too recent to restore: %w", id, wait.Round(time.Millisecond), errEnvironmentBranchDataInProgress)
		}
	}
	for _, id := range copies {
		source := sources[id]
		row, err := store.RecordProjectEnvironmentBranchDatabase(ctx, state.ProjectEnvironmentBranchDatabase{
			AccountID: acct.ID, ProjectID: branch.ProjectID, EnvironmentID: branch.EnvironmentID, EnvironmentSlug: branch.Slug,
			SourceDatabaseID: id, CopyName: environmentBranchDatabaseName(branch, id), PointInTime: points[id],
		})
		if err != nil {
			return err
		}
		// Copies are never compensated here: a failed copy stays recorded and
		// owned by the branch, so a retry adopts it or the orphan sweep removes it.
		var unused []func(context.Context) error
		copied, err := s.ensureProjectEnvironmentDatabaseClone(ctx, acct, projectEnvironmentDatabaseCopy{source: source, name: row.CopyName, pointInTime: row.PointInTime,
			ttl: environmentBranchDatabaseTTL(branch, row.PointInTime)}, &unused)
		if err != nil {
			return err
		}
		if err := store.SetProjectEnvironmentBranchDatabaseCopy(ctx, row.ID, copied.ID); err != nil {
			return err
		}
		if err := s.bindEnvironmentBranchDatabase(ctx, acct, branch, plans, id, copied.ID); err != nil {
			return copyStarted(copied.CreatedAt, err)
		}
	}
	for _, id := range empties {
		database, err := s.ensureEnvironmentBranchPreviewDatabase(ctx, acct, branch, plans, sources[id])
		if errors.Is(err, managedpostgres.ErrPreviewsOff) {
			continue // turned off since the plan was read, or the plan gives none
		}
		if err != nil {
			return copyStarted(database.CreatedAt, environmentBranchPreviewError("set up the pull request's empty PostgreSQL database", err))
		}
		if err := s.bindEnvironmentBranchPreviewDatabase(ctx, acct, branch, plans, id, database.ID); err != nil {
			return copyStarted(database.CreatedAt, err)
		}
	}
	return nil
}

// environmentBranchDatabaseMode is what a branch gets of one of its parent's
// databases. A branch made by hand copies every one. A pull request's branch
// follows the database's previews setting (ADR-20261113121342 amendment
// 2026-11-26): code under review reaches a copy of production data only
// where the owner chose copy, gets a new empty database for empty, and no
// database at all for off.
func environmentBranchDatabaseMode(branch state.ProjectEnvironmentBranch, source managedpostgres.Database) managedpostgres.PreviewMode {
	if branch.PullRequestNumber <= 0 {
		return managedpostgres.PreviewsCopy
	}
	switch source.Previews {
	case managedpostgres.PreviewsCopy, managedpostgres.PreviewsEmpty:
		return source.Previews
	}
	return managedpostgres.PreviewsOff
}

// environmentBranchPreviewOwner is the PR preview environment a pull
// request's branch shares with the project's app previews of that pull
// request (previewdb.Environment), so a PR that falls back to an app preview
// keeps the same empty database.
func environmentBranchPreviewOwner(branch state.ProjectEnvironmentBranch, sourceDatabaseID string) managedpostgres.PreviewOwner {
	return managedpostgres.PreviewOwner{SourceDatabaseID: sourceDatabaseID, EnvironmentID: branch.ProjectID, PRNumber: branch.PullRequestNumber}
}

// ensureEnvironmentBranchPreviewDatabase sets up the empty database a pull
// request's branch gets for source, on the plan of the app that binds it.
// Preview databases stay behind their capability, as for app previews:
// without it, empty reads as off.
func (s *server) ensureEnvironmentBranchPreviewDatabase(ctx context.Context, acct state.Account, branch state.ProjectEnvironmentBranch, plans []projectEnvironmentBindingClone, source managedpostgres.Database) (managedpostgres.Database, error) {
	manager := s.previewDatabaseManager()
	if manager == nil {
		return managedpostgres.Database{}, managedpostgres.ErrUnavailable
	}
	plan := api.Plan(acct.Plan)
	for _, p := range plans {
		if p.kind != "managed_postgres" || p.database.ID != source.ID {
			continue
		}
		if !s.capabilityEnabledFor(previewDatabasesCapability, acct, p.app) {
			return managedpostgres.Database{}, managedpostgres.ErrPreviewsOff
		}
		resource, err := state.AppResourceAccount(ctx, s.store, p.app)
		if err != nil {
			return managedpostgres.Database{}, fmt.Errorf("load the plan of workload %q: %w", p.app.Slug, err)
		}
		plan = resource.Plan
		break
	}
	return manager.EnsureBranch(ctx, plan, acct.ID, environmentBranchPreviewOwner(branch, source.ID))
}

// bindEnvironmentBranchPreviewDatabase binds a pull request branch's empty
// database for sourceID into the branch's scope once per parent binding of
// sourceID, with that binding's environment key and access.
func (s *server) bindEnvironmentBranchPreviewDatabase(ctx context.Context, acct state.Account, branch state.ProjectEnvironmentBranch, plans []projectEnvironmentBindingClone, sourceID, databaseID string) error {
	manager := s.previewDatabaseManager()
	if manager == nil {
		return managedpostgres.ErrUnavailable
	}
	for _, plan := range plans {
		if plan.kind != "managed_postgres" || plan.database.ID != sourceID {
			continue
		}
		binding, err := manager.BindBranch(ctx, managedpostgres.CreateBindingRequest{
			AccountID: acct.ID, DatabaseID: databaseID, AppID: plan.app.ID,
			Scope: branch.Slug, EnvironmentKey: plan.postgres.EnvironmentKey, Access: plan.postgres.Access,
		})
		if err != nil {
			return copyStarted(binding.CreatedAt, environmentBranchPreviewError(fmt.Sprintf("bind the empty database for workload %q", plan.app.Slug), err))
		}
	}
	return nil
}

// environmentBranchPreviewError makes previewdb's answers branch data
// errors: a database or binding still provisioning is in progress, and the
// account's preview database limit waits for a pull request to close instead
// of failing the branch for good.
func environmentBranchPreviewError(op string, err error) error {
	switch {
	case errors.Is(err, previewdb.ErrPending):
		return fmt.Errorf("%s: %w: %w", op, errEnvironmentBranchDataInProgress, managedpostgres.ErrConflict)
	case errors.Is(err, managedpostgres.ErrPreviewDatabaseLimit):
		return fmt.Errorf("%s: %w", op, errEnvironmentBranchPreviewDatabaseLimit)
	}
	return fmt.Errorf("%s: %w", op, err)
}

// errEnvironmentBranchPreviewDatabaseLimit is the preview database limit as a
// retryable branch data error: closing a pull request frees a database.
var errEnvironmentBranchPreviewDatabaseLimit = errors.New("the account's PR preview databases are all in use (its plan's allowance or its share of the platform); close a pull request or tear a preview down")

// bindEnvironmentBranchDatabase binds databaseID, the branch's database for
// sourceID, into the branch's scope once per parent binding of sourceID, with
// that binding's environment key and access.
func (s *server) bindEnvironmentBranchDatabase(ctx context.Context, acct state.Account, branch state.ProjectEnvironmentBranch, plans []projectEnvironmentBindingClone, sourceID, databaseID string) error {
	for _, plan := range plans {
		if plan.kind != "managed_postgres" || plan.database.ID != sourceID {
			continue
		}
		binding, _, err := s.managedPostgresBindings.CreateWithResult(ctx, managedpostgres.CreateBindingRequest{
			AccountID: acct.ID, DatabaseID: databaseID, AppID: plan.app.ID,
			Scope: branch.Slug, EnvironmentKey: plan.postgres.EnvironmentKey, Access: plan.postgres.Access,
		})
		// The binding reconciler holds it, or its next attempt is not due:
		// still provisioning, not a failed attempt.
		if errors.Is(err, managedpostgres.ErrConflict) && binding.DatabaseID == databaseID && binding.AppID == plan.app.ID {
			return copyStarted(binding.CreatedAt, fmt.Errorf("branch database binding for workload %q is not ready: %w: %w", plan.app.Slug, errEnvironmentBranchDataInProgress, err))
		}
		if err != nil {
			return fmt.Errorf("bind branch database for workload %q: %w", plan.app.Slug, err)
		}
		if binding.DatabaseID == databaseID && binding.State == managedpostgres.BindingStateProvisioning {
			return copyStarted(binding.CreatedAt, fmt.Errorf("branch database binding for workload %q is not ready: %w: %w", plan.app.Slug, errEnvironmentBranchDataInProgress, managedpostgres.ErrUnavailable))
		}
		if binding.State != managedpostgres.BindingStateReady || binding.DatabaseID != databaseID {
			return fmt.Errorf("branch database binding for workload %q is not ready: %w", plan.app.Slug, managedpostgres.ErrUnavailable)
		}
	}
	return nil
}

// activateEnvironmentBranch primes the branch's dark deployments now that
// their data exists. A lost notification is recovered by schedd's prime
// recovery, which re-primes deployments left in snapshotting.
func (s *server) activateEnvironmentBranch(ctx context.Context, store state.ProjectEnvironmentBranchDataStore, branch state.ProjectEnvironmentBranch) {
	deployments, err := store.ProjectEnvironmentBranchDeploymentsAwaitingActivation(ctx, branch.EnvironmentID)
	if err != nil {
		if s.log != nil {
			s.log.Warn("environment branch activation could not list deployments; prime recovery will retry", "environment_id", branch.EnvironmentID, "err", err)
		}
		return
	}
	for _, d := range deployments {
		payload, err := json.Marshal(map[string]string{"app_id": d.AppID, "deployment_id": d.ID})
		if err != nil || s.notif == nil {
			continue
		}
		if err := s.notif.Notify(ctx, db.NotifySnapshotPrime, string(payload)); err != nil && s.log != nil {
			s.log.Warn("environment branch activation notification failed; prime recovery will retry", "deployment_id", d.ID, "err", err)
		}
	}
	s.audit.Emit(ctx, "project.environment.branch_data_ready", &branch.AccountID, map[string]any{
		"project_id": branch.ProjectID, "environment_id": branch.EnvironmentID, "environment_slug": branch.Slug,
		"workloads": len(deployments),
	})
}

// deleteEnvironmentBranchDatabase deletes a copy's bindings, then the copy.
// A copy recorded before its restore finished is found by name.
func (s *server) deleteEnvironmentBranchDatabase(ctx context.Context, row state.ProjectEnvironmentBranchDatabase) error {
	if s.managedPostgres == nil || s.managedPostgresBindings == nil {
		return managedpostgres.ErrUnavailable
	}
	copyID := row.CopyDatabaseID
	if copyID == "" {
		databases, err := s.managedPostgres.List(ctx, row.AccountID)
		if err != nil {
			return err
		}
		for _, database := range databases {
			if database.Name == row.CopyName && database.RestoreSourceDatabaseID == row.SourceDatabaseID &&
				database.State != managedpostgres.StateDeleted {
				copyID = database.ID
			}
		}
		if copyID == "" {
			return nil // the restore never started
		}
	}
	if err := s.deleteEnvironmentBranchCopyBindings(ctx, row.AccountID, copyID); err != nil {
		return err
	}
	if _, err := s.managedPostgres.Delete(ctx, row.AccountID, copyID); err != nil && !errors.Is(err, managedpostgres.ErrNotFound) {
		return err
	}
	return nil
}

// deleteEnvironmentBranchCopyBindings deletes every binding of a branch's
// database copy, and with each its credential in the branch's scope.
func (s *server) deleteEnvironmentBranchCopyBindings(ctx context.Context, accountID, copyID string) error {
	bindings, err := s.managedPostgresBindings.List(ctx, accountID, copyID)
	if err != nil && !errors.Is(err, managedpostgres.ErrNotFound) {
		return err
	}
	for _, binding := range bindings {
		if _, err := s.managedPostgresBindings.Delete(ctx, accountID, binding.ID); err != nil && !errors.Is(err, managedpostgres.ErrNotFound) {
			return err
		}
	}
	return nil
}

// releaseEnvironmentBranchPreviewDatabases removes a pull request branch's
// bindings to its empty databases. It leaves the databases: once the branch
// is gone, purgeEnvironmentBranchPreviewDatabases purges them.
func (s *server) releaseEnvironmentBranchPreviewDatabases(ctx context.Context, branch state.ProjectEnvironmentBranch) error {
	if branch.PullRequestNumber <= 0 || s.managedPostgres == nil {
		return nil
	}
	manager := s.previewDatabaseManager()
	if manager == nil {
		return managedpostgres.ErrUnavailable
	}
	return manager.ReleaseBranch(ctx, branch.AccountID, branch.ProjectID, branch.PullRequestNumber, branch.Slug)
}

// purgeEnvironmentBranchPreviewDatabases purges a deleted pull request
// branch's empty databases that nothing else binds (an app preview of the
// same pull request may), so its reset starts from an empty database again.
func (s *server) purgeEnvironmentBranchPreviewDatabases(ctx context.Context, branch state.ProjectEnvironmentBranch) error {
	if branch.PullRequestNumber <= 0 {
		return nil
	}
	manager := s.previewDatabaseManager()
	if manager == nil {
		return nil
	}
	return manager.PurgeUnbound(ctx, branch.AccountID, branch.ProjectID, branch.PullRequestNumber)
}

// freeDeletedEnvironmentBranch frees a deleted branch's scope at once: its
// copies' and buckets' credentials and a pull request branch's bindings to
// its empty databases leave it, and those databases are purged. Without it
// nothing removed the empty databases' bindings while the pull request stayed
// open, so the scope stayed reserved and the pull request could not get its
// branch again (prod 2026-11-29: a reopened PR got an app preview instead).
// The copies and buckets themselves are left to the reconciler. A failure is
// logged: the reconciler still removes the copies, and a pull request's next
// branch clears its scope's empty database bindings first.
func (s *server) freeDeletedEnvironmentBranch(ctx context.Context, branch state.ProjectEnvironmentBranch) {
	if err := s.releaseEnvironmentBranchCredentials(ctx, branch); err != nil && s.log != nil {
		s.log.Warn("deleted environment branch kept credentials in its scope", "environment_id", branch.EnvironmentID, "environment", branch.Slug, "err", err)
	}
	if err := s.purgeEnvironmentBranchPreviewDatabases(ctx, branch); err != nil && s.log != nil {
		s.log.Warn("deleted environment branch kept its empty databases", "environment_id", branch.EnvironmentID, "environment", branch.Slug, "err", err)
	}
}

// releaseEnvironmentBranchCredentialsForReset retries a release the
// provider could not answer in time: a reset refuses itself when the release
// fails, and one Neon credential revoke past its deadline made a reset on
// prod fail although the next try worked. A release is safe to repeat; the
// credentials it already removed are skipped.
func (s *server) releaseEnvironmentBranchCredentialsForReset(ctx context.Context, branch state.ProjectEnvironmentBranch) error {
	for attempt := 1; ; attempt++ {
		err := s.releaseEnvironmentBranchCredentials(ctx, branch)
		retryable := errors.Is(err, managedpostgres.ErrUnavailable) || errors.Is(err, objectstorage.ErrUnavailable)
		if !retryable || attempt == environmentBranchResetReleaseAttempts {
			return err
		}
		select {
		case <-ctx.Done():
			return err
		case <-time.After(time.Duration(attempt) * time.Second):
		}
	}
}

// environmentBranchResetReleaseAttempts bounds
// releaseEnvironmentBranchCredentialsForReset inside the reset request.
const environmentBranchResetReleaseAttempts = 3

// releaseEnvironmentBranchCredentials removes the credentials a branch's
// database copies and buckets hold in its scope, leaving the copies and
// buckets to the reconciler. A reset runs it before deleting the branch:
// the branch is made again under the same slug, and a scope still holding
// the old branch's credentials refuses the new one.
func (s *server) releaseEnvironmentBranchCredentials(ctx context.Context, branch state.ProjectEnvironmentBranch) error {
	if store, ok := s.store.(state.ProjectEnvironmentBranchDataStore); ok {
		copies, err := store.ListProjectEnvironmentBranchDatabases(ctx, branch.EnvironmentID)
		if err != nil {
			return err
		}
		for _, row := range copies {
			if row.CopyDatabaseID == "" {
				continue // bindings are made only once the copy is recorded
			}
			if s.managedPostgresBindings == nil {
				return managedpostgres.ErrUnavailable
			}
			if err := s.deleteEnvironmentBranchCopyBindings(ctx, row.AccountID, row.CopyDatabaseID); err != nil {
				return fmt.Errorf("release database copy %s: %w", row.CopyName, err)
			}
		}
	}
	if err := s.releaseEnvironmentBranchPreviewDatabases(ctx, branch); err != nil {
		return err
	}
	buckets, ok := s.store.(state.ProjectEnvironmentBranchBucketStore)
	if !ok {
		return nil
	}
	rows, err := buckets.ListProjectEnvironmentBranchBuckets(ctx, branch.EnvironmentID)
	if err != nil {
		return err
	}
	for _, row := range rows {
		if row.CopyBucketID == "" {
			continue
		}
		if err := s.revokeEnvironmentBranchBucketCredentials(ctx, row.AccountID, row.CopyBucketID); err != nil {
			return fmt.Errorf("release branch bucket for source %s: %w", row.SourceBucketID, err)
		}
	}
	return nil
}
