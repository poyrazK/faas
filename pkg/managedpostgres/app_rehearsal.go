package managedpostgres

import (
	"context"
	"errors"
	"time"

	"github.com/google/uuid"

	"github.com/onebox-faas/faas/pkg/api"
)

// AppRehearsalCopy identifies the hidden restore copy owned by a private
// rehearsal app. Its database ID must equal the app ID for sandbox egress.
type AppRehearsalCopy struct {
	AccountID, AppID, SourceID, SourceHash, EnvironmentKey string
	PointInTime                                            time.Time
}

func (c AppRehearsalCopy) valid() bool {
	id, err := uuid.Parse(c.AppID)
	return err == nil && id.Version() == 5 && id.String() == c.AppID &&
		c.AccountID != "" && c.SourceID != c.AppID && api.ValidDeploymentResponseCheckID(c.SourceID) &&
		api.ValidRestoreIdentityDigest(c.SourceHash) && !c.PointInTime.IsZero() &&
		validEnvironmentKey(c.EnvironmentKey) && customerBindingEnvironmentKeyError(c.EnvironmentKey) == nil
}

func (c AppRehearsalCopy) read(ctx context.Context, store Store) (Database, error) {
	if !c.valid() {
		return Database{}, ErrInvalid
	}
	row, err := store.Get(ctx, c.AccountID, c.AppID)
	if err != nil {
		return Database{}, err
	}
	if !isRestoreDrillDatabase(row) || row.ID != c.AppID || row.AccountID != c.AccountID ||
		row.RestoreSourceDatabaseID != c.SourceID || !row.RestorePointInTime.Equal(c.PointInTime) ||
		!branchExpiryMatches(row, restoreDrillCopyTTL) {
		return Database{}, ErrConflict
	}
	return row, nil
}

func (c AppRehearsalCopy) ownsBinding(b Binding) bool {
	return b.AccountID == c.AccountID && b.DatabaseAccountID == c.AccountID && b.DatabaseID == c.AppID &&
		b.AppID == c.AppID && b.Scope == api.DefaultEnvScope &&
		b.EnvironmentKey == c.EnvironmentKey && b.Access == CredentialReadOnly
}

// SupportsAppRehearsalCopy admits native databases whose private endpoint
// and read-only credentials can be delivered through the sandbox binding.
func (s *Service) SupportsAppRehearsalCopy(source Database) error {
	backend, err := s.registry.Resolve(source.BackendID, source.BackendFingerprint)
	if err != nil {
		return err
	}
	if backend.Driver != "firecracker" {
		return ErrUnsupported
	}
	return backend.SupportsBindingAccess(source.Spec, CredentialReadOnly)
}

func (s *Service) RestoreAppRehearsalCopy(ctx context.Context, copy AppRehearsalCopy) (Database, error) {
	if !copy.valid() {
		return Database{}, ErrInvalid
	}
	source, err := customerDatabase(ctx, s.store, copy.AccountID, copy.SourceID)
	if err != nil {
		return Database{}, err
	}
	if err := s.SupportsAppRehearsalCopy(source); err != nil {
		return Database{}, err
	}
	pin := newRestoreDrillRun(source, PolicySubject(ctx, copy.AccountID), api.StartManagedPostgresRestoreDrillRequest{}, copy.PointInTime)
	pin.targetID, pin.sourceHash = copy.AppID, copy.SourceHash
	if !pin.matchesSource(source) {
		return Database{}, ErrRestoreSwitchPlanChanged
	}
	// Use the same hidden-copy namespace and lifecycle as managed SQL drills.
	row, _, err := s.restoreWithResult(ctx, RestoreDatabaseRequest{
		AccountID: copy.AccountID, SourceDatabaseID: copy.SourceID, Name: restoreDrillCopyName(copy.AppID),
		PointInTime: copy.PointInTime, TTL: restoreDrillCopyTTL,
	}, &pin)
	return row, err
}

// BindAppRehearsalCopy is the private credential path. Its single permitted
// binding uses the restored database and issues a read-only login.
func (s *BindingService) BindAppRehearsalCopy(ctx context.Context, copy AppRehearsalCopy) (Binding, error) {
	row, err := copy.read(ctx, s.databases)
	if err != nil {
		return Binding{}, err
	}
	if row.State != StateReady || !row.ExpiresAt.After(s.now()) {
		return Binding{}, ErrConflict
	}
	binding, _, err := s.createWithResult(ctx, CreateBindingRequest{
		AccountID: copy.AccountID, DatabaseID: copy.AppID, AppID: copy.AppID,
		Scope: api.DefaultEnvScope, EnvironmentKey: copy.EnvironmentKey, Access: CredentialReadOnly,
	}, &copy)
	return binding, err
}

func (s *Service) AppRehearsalCopyPurged(ctx context.Context, copy AppRehearsalCopy) (bool, error) {
	row, err := copy.read(ctx, s.store)
	if errors.Is(err, ErrNotFound) {
		return true, nil
	}
	return row.State == StateDeleted, err
}

// PurgeAppRehearsalCopy waits for the credential to be revoked before
// deleting the copy. The same operation can be retried after a worker exits.
func (s *Service) PurgeAppRehearsalCopy(ctx context.Context, copy AppRehearsalCopy, bindings *BindingService) error {
	row, err := copy.read(ctx, s.store)
	if errors.Is(err, ErrNotFound) || err == nil && row.State == StateDeleted {
		return nil
	}
	if err != nil {
		return err
	}
	if err := bindings.revokeOwnedAppRehearsalBindings(ctx, row, copy.ownsBinding); err != nil {
		return err
	}
	row, err = s.delete(ctx, row)
	if err == nil && row.State != StateDeleted {
		return ErrConflict
	}
	return err
}

func (s *BindingService) revokeOwnedAppRehearsalBindings(ctx context.Context, row Database, owns func(Binding) bool) error {
	bindings, err := s.bindings.ListBindings(ctx, row.AccountID, row.ID)
	if err != nil {
		return err
	}
	if len(bindings) > 1 {
		return ErrConflict
	}
	for _, b := range bindings {
		if !owns(b) {
			return ErrConflict
		}
		if _, err := s.deleteBinding(ctx, row.AccountID, b); err != nil {
			return err
		}
	}
	return nil
}
