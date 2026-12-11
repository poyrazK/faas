package apidserver

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/onebox-faas/faas/pkg/managedpostgres"
	"github.com/onebox-faas/faas/pkg/state"
)

type projectEnvironmentDatabaseCopy struct {
	source      managedpostgres.Database
	name        string
	pointInTime time.Time
	// ttl, when set, ends the copy on its own (environment branches,
	// ADR-20261106103654 amendment 1). Stage copies have none.
	ttl time.Duration
}

func projectEnvironmentDatabaseCloneName(project state.Project, target, sourceDatabaseID string) string {
	sum := sha256.Sum256([]byte(strings.Join([]string{project.ID, target, sourceDatabaseID}, "\x00")))
	return "env-" + target + "-" + hex.EncodeToString(sum[:6])
}

// Retained for cleanup of copies created before database-level deduplication.
func legacyProjectEnvironmentDatabaseCloneName(project state.Project, target string, app state.App, sourceDatabaseID string) string {
	sum := sha256.Sum256([]byte(strings.Join([]string{project.ID, target, app.ID, sourceDatabaseID}, "\x00")))
	return "env-" + target + "-" + hex.EncodeToString(sum[:6])
}

// One physical copy per source database preserves relationships between apps.
// Every database copy in this preparation uses the same recorded recovery time.
// This alone does not establish a cross-provider application write barrier.
func (s *server) planProjectEnvironmentDatabaseCopies(ctx context.Context, acct state.Account, project state.Project, target string, bindings []projectEnvironmentBindingClone) (map[string]projectEnvironmentDatabaseCopy, error) {
	copies := make(map[string]projectEnvironmentDatabaseCopy)
	for _, binding := range bindings {
		if binding.kind != "managed_postgres" {
			continue
		}
		source := binding.database
		if source.ID == "" || source.AccountID != acct.ID || source.State != managedpostgres.StateReady || source.ProviderResourceID == "" || binding.postgres.DatabaseID != source.ID {
			return nil, managedpostgres.ErrConflict
		}
		if existing, ok := copies[source.ID]; ok && (existing.source.Spec != source.Spec || existing.source.ProviderResourceID != source.ProviderResourceID ||
			existing.source.BackendID != source.BackendID || existing.source.BackendFingerprint != source.BackendFingerprint) {
			return nil, managedpostgres.ErrConflict
		}
		copies[source.ID] = projectEnvironmentDatabaseCopy{source: source, name: projectEnvironmentDatabaseCloneName(project, target, source.ID)}
	}
	if len(copies) == 0 {
		return copies, nil
	}
	if s.managedPostgres == nil {
		return nil, managedpostgres.ErrUnavailable
	}
	databases, err := s.managedPostgres.List(ctx, acct.ID)
	if err != nil {
		return nil, err
	}
	if err := adoptLegacyProjectEnvironmentDatabaseCopies(copies, databases, bindings, project, target); err != nil {
		return nil, err
	}
	point, err := projectEnvironmentDatabaseCopyPoint(copies, databases, time.Now())
	if err != nil {
		return nil, err
	}
	if err := awaitProjectEnvironmentDatabaseCopyPoint(ctx, point); err != nil {
		return nil, err
	}
	for id, copy := range copies {
		copy.pointInTime = point
		copies[id] = copy
	}
	return copies, nil
}

// A failed preparation from an older version may have persisted a restore
// before its binding. Adopt one matching copy, but never silently pick between
// multiple copies that would split the original shared database topology.
func adoptLegacyProjectEnvironmentDatabaseCopies(copies map[string]projectEnvironmentDatabaseCopy, databases []managedpostgres.Database, bindings []projectEnvironmentBindingClone, project state.Project, target string) error {
	names := make(map[string]bool, len(databases))
	for _, database := range databases {
		names[database.Name] = true
	}
	selected := make(map[string]string, len(copies))
	for id, copy := range copies {
		if names[copy.name] {
			selected[id] = copy.name
		}
	}
	for _, binding := range bindings {
		if binding.kind != "managed_postgres" {
			continue
		}
		id := binding.database.ID
		name := legacyProjectEnvironmentDatabaseCloneName(project, target, binding.app, id)
		if !names[name] {
			continue
		}
		if chosen := selected[id]; chosen != "" && chosen != name {
			return fmt.Errorf("existing database copies split the source topology: %w", managedpostgres.ErrConflict)
		}
		selected[id] = name
		copy := copies[id]
		copy.name = name
		copies[id] = copy
	}
	return nil
}

// environmentDatabaseCopyPointSettle is how old a copy's recovery point must
// be before the provider is asked for it, so the point is never ahead of the
// provider's clock.
const environmentDatabaseCopyPointSettle = time.Second

// The copy's recovery point is the moment the clone is prepared, and the copy
// waits until that point has settled. It used to be "one second ago", which
// left out writes committed in the second before the branch command (prod
// journey 2026-12-10: a row written 0.5 s before branching was missing).
func projectEnvironmentDatabaseCopyPoint(copies map[string]projectEnvironmentDatabaseCopy, databases []managedpostgres.Database, now time.Time) (time.Time, error) {
	var point time.Time
	for _, database := range databases {
		for _, copy := range copies {
			if database.Name != copy.name {
				continue
			}
			if database.RestoreSourceDatabaseID != copy.source.ID || database.RestoreSourceResourceID != projectEnvironmentDatabaseCopySourceID(copy.source) || database.Spec != copy.source.Spec ||
				database.BackendID != copy.source.BackendID || database.BackendFingerprint != copy.source.BackendFingerprint || database.RestorePointInTime.IsZero() ||
				database.State == managedpostgres.StateDeleting || database.State == managedpostgres.StateDeleted {
				return time.Time{}, managedpostgres.ErrConflict
			}
			if !point.IsZero() && !point.Equal(database.RestorePointInTime) {
				return time.Time{}, fmt.Errorf("database copies have different recovery times: %w", managedpostgres.ErrConflict)
			}
			point = database.RestorePointInTime
		}
	}
	if point.IsZero() {
		// PostgreSQL timestamps retain microseconds; use the same precision for
		// reservation identity checks before and after persistence.
		point = now.UTC().Truncate(time.Microsecond)
	}
	return point, nil
}

// awaitProjectEnvironmentDatabaseCopyPoint returns once point is at least
// environmentDatabaseCopyPointSettle old. A retry that adopts an older point
// does not wait.
func awaitProjectEnvironmentDatabaseCopyPoint(ctx context.Context, point time.Time) error {
	wait := time.Until(point.Add(environmentDatabaseCopyPointSettle))
	if wait <= 0 {
		return nil
	}
	timer := time.NewTimer(wait)
	defer timer.Stop()
	select {
	case <-ctx.Done():
		return ctx.Err()
	case <-timer.C:
		return nil
	}
}

func (s *server) ensureProjectEnvironmentDatabaseClone(ctx context.Context, acct state.Account, copy projectEnvironmentDatabaseCopy, cleanup *[]func(context.Context) error) (managedpostgres.Database, error) {
	cloned, created, err := s.managedPostgres.RestoreWithResult(ctx, managedpostgres.RestoreDatabaseRequest{
		AccountID: acct.ID, SourceDatabaseID: copy.source.ID, Name: copy.name, PointInTime: copy.pointInTime, TTL: copy.ttl,
		SourceDefinition: &managedpostgres.RestoreSourceDefinition{Spec: copy.source.Spec, BackendID: copy.source.BackendID,
			BackendFingerprint: copy.source.BackendFingerprint, ProviderResourceID: copy.source.ProviderResourceID, DataResourceID: copy.source.DataResourceID},
	})
	compensate := func() {
		cloneID := cloned.ID
		*cleanup = append(*cleanup, func(cleanupCtx context.Context) error {
			_, deleteErr := s.managedPostgres.Delete(cleanupCtx, acct.ID, cloneID)
			return deleteErr
		})
	}
	if err != nil {
		// Restore persists its intent before provider I/O. Keep that row so a
		// retry resumes the recorded recovery time and provider identity.
		err = projectEnvironmentDatabaseCopyRestoreError(cloned, copy, err)
		// A copy this call created that is still restoring is adopted by the
		// next attempt with created=false, so it is compensated now or never.
		if created && cloned.ID != "" && errors.Is(err, errDatabaseCopyInProgress) {
			compensate()
		}
		return managedpostgres.Database{}, err
	}
	if created {
		compensate()
	}
	if !projectEnvironmentDatabaseCopyMatches(cloned, copy) {
		return managedpostgres.Database{}, fmt.Errorf("isolated PostgreSQL copy is not ready: %w", managedpostgres.ErrConflict)
	}
	// The right copy, still being restored: only its state is not ready yet.
	if cloned.State == managedpostgres.StateProvisioning {
		return managedpostgres.Database{}, copyStarted(cloned.CreatedAt, fmt.Errorf("isolated PostgreSQL copy is not ready: %w: %w", errDatabaseCopyInProgress, managedpostgres.ErrConflict))
	}
	if cloned.State != managedpostgres.StateReady {
		return managedpostgres.Database{}, fmt.Errorf("isolated PostgreSQL copy is not ready: %w", managedpostgres.ErrConflict)
	}
	return cloned, nil
}

// awaitProjectEnvironmentDatabaseClone makes the copy for a request that
// commits the environment before it answers (environment create --from). The
// provider restores a copy in seconds, but the first pass usually finds it
// still provisioning; failing then rolled the copy back and answered
// "resource conflict" (prod 2026-12-04, Neon). Re-ensuring adopts the same
// copy, as the asynchronous branch path does every second, until it is ready
// or the request's deadline passes. The deadline is shared by all of a
// request's copies (api.ProjectEnvironmentCloneCopyWait in total), so several
// databases still answer within the edge's origin timeout.
func (s *server) awaitProjectEnvironmentDatabaseClone(ctx context.Context, acct state.Account, copy projectEnvironmentDatabaseCopy, deadline time.Time, cleanup *[]func(context.Context) error) (managedpostgres.Database, error) {
	for {
		database, err := s.ensureProjectEnvironmentDatabaseClone(ctx, acct, copy, cleanup)
		if err == nil || !errors.Is(err, errDatabaseCopyInProgress) || !time.Now().Add(environmentBranchDataInProgressRetry).Before(deadline) {
			return database, err
		}
		timer := time.NewTimer(environmentBranchDataInProgressRetry)
		select {
		case <-ctx.Done():
			timer.Stop()
			return database, err
		case <-timer.C:
		}
	}
}

// errDatabaseCopyInProgress marks a copy the provider is still restoring: a
// retry adopts it. It also matches managedpostgres.ErrConflict.
var errDatabaseCopyInProgress = errors.New("database copy is still being restored")

// projectEnvironmentDatabaseCopyRestoreError classifies a failed restore.
// While the provider is still creating the copy, restore answers with the
// right row, still provisioning, and its reconcile's conflict: that copy is in
// progress, not a failed attempt (prod 2026-11-25: two such conflicts backed
// a branch's data off for 20 s).
func projectEnvironmentDatabaseCopyRestoreError(cloned managedpostgres.Database, copy projectEnvironmentDatabaseCopy, err error) error {
	if errors.Is(err, managedpostgres.ErrConflict) && cloned.State == managedpostgres.StateProvisioning && projectEnvironmentDatabaseCopyMatches(cloned, copy) {
		return copyStarted(cloned.CreatedAt, fmt.Errorf("isolated PostgreSQL copy is not ready: %w: %w", errDatabaseCopyInProgress, err))
	}
	return err
}

// projectEnvironmentDatabaseCopyMatches reports a restore that is this copy:
// a distinct database restored from the source at the copy's point.
func projectEnvironmentDatabaseCopyMatches(cloned managedpostgres.Database, copy projectEnvironmentDatabaseCopy) bool {
	return cloned.ID != "" && cloned.ID != copy.source.ID && cloned.ProviderResourceID != copy.source.ProviderResourceID &&
		cloned.RestoreSourceDatabaseID == copy.source.ID && cloned.RestoreSourceResourceID == projectEnvironmentDatabaseCopySourceID(copy.source) && cloned.Spec == copy.source.Spec &&
		cloned.BackendID == copy.source.BackendID && cloned.BackendFingerprint == copy.source.BackendFingerprint &&
		cloned.RestorePointInTime.Equal(copy.pointInTime)
}

// Ordinary legacy cloning retains its selector; complete clones require a pin.
func projectEnvironmentDatabaseCopySourceID(source managedpostgres.Database) string {
	if source.DataResourceID != "" {
		return source.DataResourceID
	}
	return source.ProviderResourceID
}
