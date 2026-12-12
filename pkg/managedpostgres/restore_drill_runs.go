package managedpostgres

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgerrcode"
	"github.com/jackc/pgx/v5"
	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/managedpostgres/pgerrors"
)

const restoreDrillCopyTTL = 2 * time.Hour

type restoreDrillRun struct {
	api.ManagedPostgresRestoreDrillRun
	account, org, policySubject, targetID string
	backend, fingerprint, sourceResource  string
	leaseToken                            string
}

type restoreDrillStore interface {
	insertRestoreDrill(context.Context, restoreDrillRun, int) (bool, error)
	readRestoreDrillQueueUsed(context.Context, string) (int64, error)
	getRestoreDrill(context.Context, Database, string) (restoreDrillRun, error)
	claimRestoreDrill(context.Context) (restoreDrillRun, error)
	saveRestoreDrill(context.Context, restoreDrillRun, bool) error
	listRestoreDrills(context.Context, Database, int, string) (api.ManagedPostgresRestoreDrillList, error)
	restoreDrillSummary(context.Context, Database) (attempt, success *api.ManagedPostgresRestoreDrillRun, err error)
	readBranchAllowanceUsed(context.Context, Database) (int64, error)
}

func restoreDrillCopyName(id string) string {
	return "restore-drill-" + strings.ReplaceAll(id, "-", "")
}

func isRestoreDrillDatabase(d Database) bool {
	id, err := uuid.Parse(d.ID)
	return err == nil && id.Version() == 5 && d.Name == restoreDrillCopyName(d.ID) && d.RestoreSourceDatabaseID != ""
}

func (r restoreDrillRun) matchesSource(d Database) bool {
	return d.ID == r.SourceDatabaseID && d.AccountID == r.account && d.OrgID == r.org &&
		d.BackendID == r.backend && d.BackendFingerprint == r.fingerprint && databaseDataResource(d) == r.sourceResource
}

func (r restoreDrillRun) ownsCopy(d Database) bool {
	return d.ID == r.targetID && d.Name == restoreDrillCopyName(r.targetID) && d.AccountID == r.account && d.OrgID == r.org &&
		d.RestoreSourceDatabaseID == r.SourceDatabaseID && d.RestoreSourceResourceID == r.sourceResource &&
		d.BackendID == r.backend && d.BackendFingerprint == r.fingerprint &&
		d.RestorePointInTime.Equal(r.PointInTime) && branchExpiryMatches(d, restoreDrillCopyTTL)
}

// StartRestoreDrill reserves a run before provisioning. Admission is skipped
// for a replay so callers can retry after a lost acknowledgement.
func (s *Service) StartRestoreDrill(ctx context.Context, accountID, sourceID string, req api.StartManagedPostgresRestoreDrillRequest, admit func(Database) error) (api.ManagedPostgresRestoreDrillRun, bool, error) {
	var zero api.ManagedPostgresRestoreDrillRun
	store, ok := s.store.(restoreDrillStore)
	if !ok {
		return zero, false, ErrUnsupported
	}
	id, err := uuid.Parse(req.RunID)
	if err != nil || id == uuid.Nil || id.String() != req.RunID || req.PointInTime.IsZero() || !api.ValidManagedPostgresRestoreDrillTable(req.ExpectTable) {
		return zero, false, fmt.Errorf("%w: supply a run UUID, an RFC3339 point in time and an optional schema.table name", ErrInvalid)
	}
	source, err := customerDatabase(ctx, s.store, accountID, sourceID)
	if err != nil {
		return zero, false, err
	}
	point := req.PointInTime.UTC().Truncate(time.Microsecond)
	existing, err := store.getRestoreDrill(ctx, source, req.RunID)
	if err == nil {
		return replayRestoreDrill(existing, point, req.ExpectTable)
	}
	if !errors.Is(err, ErrNotFound) {
		return zero, false, err
	}
	if source.State != StateReady || source.ProviderResourceID == "" {
		return zero, false, ErrNotReady
	}
	if !source.Preview.IsZero() {
		return zero, false, ErrPreviewDatabase
	}
	limit, err := s.restoreDrillAdmission(ctx, source)
	if err != nil {
		return zero, false, err
	}
	if err := s.validateRestoreDrillPoint(ctx, source, point); err != nil {
		return zero, false, err
	}
	if admit != nil {
		if err := admit(source); err != nil {
			return zero, false, err
		}
	}
	run := newRestoreDrillRun(source, PolicySubject(ctx, source.AccountID), req, point)
	created, err := store.insertRestoreDrill(ctx, run, limit)
	if err != nil {
		return zero, false, err
	}
	existing, err = store.getRestoreDrill(ctx, source, req.RunID)
	if err != nil {
		if errors.Is(err, ErrNotFound) {
			err = ErrConflict
		}
		return zero, created, err
	}
	if !created {
		return replayRestoreDrill(existing, point, req.ExpectTable)
	}
	return existing.ManagedPostgresRestoreDrillRun, true, nil
}

func newRestoreDrillRun(source Database, subject string, req api.StartManagedPostgresRestoreDrillRequest, point time.Time) restoreDrillRun {
	return restoreDrillRun{
		ManagedPostgresRestoreDrillRun: api.ManagedPostgresRestoreDrillRun{RunID: req.RunID, SourceDatabaseID: source.ID, PointInTime: point, ExpectTable: req.ExpectTable},
		account:                        source.AccountID, org: source.OrgID, policySubject: subject,
		targetID: uuid.NewSHA1(uuid.NameSpaceOID, []byte("gregale-postgres-restore-drill:"+source.ID+":"+req.RunID)).String(),
		backend:  source.BackendID, fingerprint: source.BackendFingerprint, sourceResource: databaseDataResource(source),
	}
}

// restoreDrillAdmission checks policy and capability without contacting the provider.
func (s *Service) restoreDrillAdmission(ctx context.Context, source Database) (int, error) {
	backend, err := s.registry.Resolve(source.BackendID, source.BackendFingerprint)
	if err != nil {
		return 0, err
	}
	if _, ok := backend.Provider.(ReadOnlyQuerier); !ok || backend.Capabilities.SupportsCredentialAccess(CredentialReadOnly) != nil {
		return 0, ErrUnsupported
	}
	definition := RestoreSourceDefinition{Spec: source.Spec, BackendID: source.BackendID, BackendFingerprint: source.BackendFingerprint,
		ProviderResourceID: source.ProviderResourceID, DataResourceID: source.DataResourceID}
	if _, err := s.AdmitRestoreReservation(ctx, source.AccountID, definition); err != nil {
		return 0, err
	}
	return s.branchAllowance(ctx, source.AccountID)
}

func (s *Service) validateRestoreDrillPoint(ctx context.Context, source Database, point time.Time) error {
	earliest, latest, ok := source.RestoreRange(s.now())
	if !ok || point.Before(earliest) || !point.Before(latest) {
		return fmt.Errorf("%w: choose a point inside the source database's restore window", ErrInvalid)
	}
	backend, err := s.registry.Resolve(source.BackendID, source.BackendFingerprint)
	if err != nil {
		return err
	}
	if _, reported := backend.Provider.(HistoryRetentionProvider); !reported {
		// These backends validate history when restoring from their configured window.
		return nil
	}
	readiness := s.ReadRestoreReadiness(ctx, source)
	if readiness.Status == "unavailable" {
		return fmt.Errorf("%w: %s", ErrInvalid, readiness.Detail)
	}
	earliest, latest, ok = restoreReadinessBounds(readiness)
	if !ok && readiness.Code == "restore_history_bounds_unverified" {
		// An explicit drill can verify a point within the provider's policy.
		// The policy alone provides no evidence of historical availability.
		earliest, latest, ok = restorePolicyBounds(source, readiness, s.now())
	}
	if !ok {
		return ErrUnavailable
	}
	if point.Before(earliest) || !point.Before(latest) {
		return fmt.Errorf("%w: choose a point inside the provider's reported restore window", ErrInvalid)
	}
	return nil
}

func replayRestoreDrill(run restoreDrillRun, point time.Time, table string) (api.ManagedPostgresRestoreDrillRun, bool, error) {
	if !run.PointInTime.Equal(point) || run.ExpectTable != table {
		return api.ManagedPostgresRestoreDrillRun{}, false, fmt.Errorf("%w: this run ID already has a different restore point or table check", ErrConflict)
	}
	return run.ManagedPostgresRestoreDrillRun, false, nil
}

func (s *Service) GetRestoreDrill(ctx context.Context, accountID, sourceID, runID string) (api.ManagedPostgresRestoreDrillRun, error) {
	store, ok := s.store.(restoreDrillStore)
	if !ok {
		return api.ManagedPostgresRestoreDrillRun{}, ErrUnsupported
	}
	source, err := customerDatabase(ctx, s.store, accountID, sourceID)
	if err != nil {
		return api.ManagedPostgresRestoreDrillRun{}, err
	}
	run, err := store.getRestoreDrill(ctx, source, runID)
	return run.ManagedPostgresRestoreDrillRun, err
}

// ListRestoreDrills reads the source database's retained attempt history.
func (s *Service) ListRestoreDrills(ctx context.Context, accountID, sourceID string, limit int, cursor string) (api.ManagedPostgresRestoreDrillList, error) {
	var page api.ManagedPostgresRestoreDrillList
	store, ok := s.store.(restoreDrillStore)
	if !ok {
		return page, ErrUnsupported
	}
	if limit == 0 {
		limit = api.ManagedPostgresRestoreDrillDefaultLimit
	}
	if limit < 1 || limit > api.ManagedPostgresRestoreDrillMaxLimit {
		return page, fmt.Errorf("%w: limit must be from 1 to %d", ErrInvalid, api.ManagedPostgresRestoreDrillMaxLimit)
	}
	source, err := customerDatabase(ctx, s.store, accountID, sourceID)
	if err != nil {
		return page, err
	}
	page, err = store.listRestoreDrills(ctx, source, limit, cursor)
	if cursor != "" && (errors.Is(err, ErrNotFound) || errors.Is(err, ErrInvalid)) {
		return page, fmt.Errorf("%w: cursor must be a next_cursor from this database's restore drill history", ErrInvalid)
	}
	return page, err
}

// ReadRestoreDrillSummary reads the latest attempt and successful SQL check
// for the source's current data identity using the same catalog snapshot.
func (s *Service) ReadRestoreDrillSummary(ctx context.Context, source Database) (attempt, success *api.ManagedPostgresRestoreDrillRun) {
	attempt, success, err := s.readRestoreDrillSummary(ctx, source)
	if err != nil {
		return nil, nil
	}
	return attempt, success
}

func (s *Service) readRestoreDrillSummary(ctx context.Context, source Database) (attempt, success *api.ManagedPostgresRestoreDrillRun, err error) {
	store, ok := s.store.(restoreDrillStore)
	if !ok {
		return nil, nil, ErrUnsupported
	}
	if !inOwnershipScope(ctx, source, source.AccountID) {
		return nil, nil, ErrNotFound
	}
	readCtx, cancel := context.WithTimeout(ctx, defaultStoreTimeout)
	defer cancel()
	return store.restoreDrillSummary(readCtx, source)
}

func (s *Service) sweepRestoreDrills(ctx context.Context, limit int) error {
	store, ok := s.store.(restoreDrillStore)
	if !ok {
		return nil
	}
	for range limit {
		storeCtx, cancel := context.WithTimeout(ctx, defaultStoreTimeout)
		run, err := store.claimRestoreDrill(storeCtx)
		cancel()
		if errors.Is(err, ErrNotFound) {
			return nil
		}
		if err != nil {
			return err
		}
		stepCtx, stopStep := context.WithTimeout(WithOwnership(ctx, run.org, run.policySubject), 90*time.Second)
		retry, err := s.advanceRestoreDrill(stepCtx, &run)
		stopStep()
		if err != nil {
			return err // The lease expires and another sweep retries.
		}
		saveCtx, stopSave := context.WithTimeout(ctx, defaultStoreTimeout)
		err = store.saveRestoreDrill(saveCtx, run, retry)
		stopSave()
		if err != nil {
			return err
		}
	}
	return nil
}

func (s *Service) advanceRestoreDrill(ctx context.Context, run *restoreDrillRun) (bool, error) {
	if run.Step != "cleanup" && !s.now().Before(run.ExpiresAt) {
		run.Status, run.Code, run.Step = "failed", "restore_drill_timed_out", "cleanup"
		return false, nil
	}
	copy, err := s.store.Get(ctx, run.account, run.targetID)
	if err != nil && !errors.Is(err, ErrNotFound) {
		return false, err
	}
	found := err == nil
	if found && !run.ownsCopy(copy) {
		run.Status, run.Code, run.Step = "failed", "restore_drill_copy_conflict", "complete"
		return false, nil
	}
	switch run.Step {
	case "restore":
		return s.restoreDrillCopy(ctx, run, copy, found)
	case "check":
		return s.checkRestoreDrillCopy(ctx, run, copy, found)
	case "cleanup":
		if found && copy.State != StateDeleted {
			// Preserve the lifecycle backoff when retrying a pending purge.
			if copy.State == StateDeleting && copy.RetryAt.After(s.now()) {
				return true, nil
			}
			deleted, err := s.delete(ctx, copy)
			if err != nil || deleted.State != StateDeleted {
				return true, nil //nolint:nilerr // Keep cleanup scheduled with the lifecycle backoff.
			}
		}
		now := s.now().UTC()
		run.CleanedAt, run.Step = &now, "complete"
	}
	return false, nil
}

func (s *Service) restoreDrillCopy(ctx context.Context, run *restoreDrillRun, copy Database, found bool) (bool, error) {
	if !found {
		restored, _, err := s.restoreWithResult(ctx, RestoreDatabaseRequest{
			AccountID: run.account, SourceDatabaseID: run.SourceDatabaseID, Name: restoreDrillCopyName(run.targetID),
			PointInTime: run.PointInTime, TTL: restoreDrillCopyTTL,
		}, run)
		switch {
		case errors.Is(err, ErrBranchLimit):
			run.Status, run.Code, run.Step = "failed", "managed_postgres_branch_limit", "cleanup"
			return false, nil
		case errors.Is(err, errRestoreDrillSourceChanged), errors.Is(err, ErrNotFound):
			run.Status, run.Code, run.Step = "failed", "restore_drill_source_changed", "cleanup"
			return false, nil
		case errors.Is(err, errRestoreDrillCopyConflict):
			run.Status, run.Code, run.Step = "failed", "restore_drill_copy_conflict", "cleanup"
			return false, nil
		case errors.Is(err, ErrInvalid), errors.Is(err, ErrUnsupported), errors.Is(err, ErrQuotaExceeded),
			errors.Is(err, ErrProvisioningClosed):
			run.Status, run.Code, run.Step = "failed", "restore_drill_restore_failed", "cleanup"
			return false, nil
		case err != nil:
			return true, nil //nolint:nilerr // Retry transient provisioning failures under this run.
		}
		copy = restored
	}
	switch copy.State {
	case StateReady:
		run.Step = "check"
	case StateFailed, StateDeleting, StateDeleted:
		run.Status, run.Code, run.Step = "failed", "restore_drill_restore_failed", "cleanup"
	case StateProvisioning:
		// A provider can accept a restore before the copy becomes ready.
		// Continue polling it here while this run owns the copy.
		if found && !copy.RetryAt.After(s.now()) {
			ready, err := s.Reconcile(ctx, copy.AccountID, copy.ID)
			if err == nil && ready.State == StateReady {
				run.Step = "check"
				return false, nil
			}
		}
		return true, nil
	default:
		return true, nil
	}
	return false, nil
}

func (s *Service) checkRestoreDrillCopy(ctx context.Context, run *restoreDrillRun, copy Database, found bool) (bool, error) {
	if !found || copy.State != StateReady {
		run.Status, run.Code, run.Step = "failed", "restore_drill_copy_unavailable", "cleanup"
		return false, nil
	}
	statement := "SELECT 1"
	if run.ExpectTable != "" {
		if !api.ValidManagedPostgresRestoreDrillTable(run.ExpectTable) {
			return false, ErrInvalid
		}
		table := pgx.Identifier(strings.Split(run.ExpectTable, "."))
		statement = "SELECT 1 FROM " + table.Sanitize() + " LIMIT 1"
	}
	// Keep only the success or failure. The provider query login enforces a
	// read-only transaction; neither rows nor provider errors leave this step.
	_, err := s.QueryReadOnly(ctx, copy, statement, 1)
	if ctx.Err() != nil {
		return false, ctx.Err()
	}
	if retryableRestoreDrillQuery(err) {
		return true, nil
	}
	run.Step = "cleanup"
	if err != nil {
		run.Status, run.Code = "failed", "restore_drill_sql_check_failed"
		return false, nil //nolint:nilerr // Record a safe failure code and continue to cleanup.
	}
	now := s.now().UTC()
	run.Status, run.Code, run.CheckedAt = "passed", "restore_drill_sql_check_passed", &now
	return false, nil
}

func retryableRestoreDrillQuery(err error) bool {
	var queryErr *QueryError
	switch {
	case errors.Is(err, pgerrors.ErrAuthenticationFailed):
		return false
	case errors.Is(err, ErrUnavailable), errors.Is(err, ErrQueryBusy),
		errors.Is(err, context.DeadlineExceeded), errors.Is(err, context.Canceled):
		return true
	case errors.As(err, &queryErr):
		switch queryErr.SQLState {
		case pgerrcode.LockNotAvailable, pgerrcode.QueryCanceled, pgerrcode.AdminShutdown,
			pgerrcode.CrashShutdown, pgerrcode.CannotConnectNow:
			return true
		}
	}
	return false
}

// ErrRestoreDrillQueueFull means the owner already has as many
// outstanding runs as short-lived branch slots.
var ErrRestoreDrillQueueFull = errors.New("wait for an outstanding restore drill to finish before starting another")

var (
	errRestoreDrillSourceChanged = errors.New("restore drill source identity changed")
	errRestoreDrillCopyConflict  = errors.New("restore drill copy identity conflicts")
)
