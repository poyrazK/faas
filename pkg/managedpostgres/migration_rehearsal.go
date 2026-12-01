package managedpostgres

import (
	"context"
	"errors"
	"strings"

	"github.com/google/uuid"
)

func migrationRehearsalDatabaseName(id string) string {
	return "migration-rehearsal-" + strings.ReplaceAll(id, "-", "")
}

func isMigrationRehearsalDatabase(d Database) bool {
	id, err := uuid.Parse(d.ID)
	return err == nil && id.Version() == 5 && d.Name == migrationRehearsalDatabaseName(d.ID) &&
		d.RestoreSourceDatabaseID == "" && d.EnvironmentCloneOperationID == "" && d.Preview.IsZero()
}

// CreateMigrationRehearsalDatabase creates a new empty database with the
// source region and major. The caller reserves the database ID in the run
// journal first. It goes through standard provisioning and quota admission.
func (s *Service) CreateMigrationRehearsalDatabase(ctx context.Context, account, sourceID, databaseID string, storageBytes int64) (Database, error) {
	id, err := uuid.Parse(databaseID)
	if err != nil || id.Version() != 5 || id.String() != databaseID || databaseID == sourceID || storageBytes < 1 {
		return Database{}, ErrInvalid
	}
	source, err := customerDatabase(ctx, s.store, account, sourceID)
	if err != nil {
		return Database{}, err
	}
	if source.State != StateReady || !source.Preview.IsZero() {
		return Database{}, ErrNotReady
	}
	empty, err := s.emptyPreview(source, storageBytes)
	if err != nil {
		return Database{}, err
	}
	backend, err := s.registry.Resolve(empty.BackendID, empty.BackendFingerprint)
	if err != nil {
		return Database{}, err
	}
	for _, access := range []CredentialAccess{CredentialMigration, CredentialReadWrite} {
		if err := backend.Capabilities.SupportsCredentialAccess(access); err != nil {
			return Database{}, err
		}
	}
	database, err := s.create(ctx, CreateRequest{AccountID: account, Name: migrationRehearsalDatabaseName(databaseID), Spec: empty.Spec}, databaseID, backend)
	if errors.Is(err, ErrConflict) {
		// A concurrent lifecycle reconciler may have claimed the same target.
		// Only observe an exact reservation, never adopt one by name.
		if existing, lookupErr := s.store.Get(ctx, account, databaseID); lookupErr == nil && isMigrationRehearsalDatabase(existing) &&
			inOwnershipScope(ctx, existing, account) && existing.Spec == empty.Spec && existing.BackendID == backend.ID &&
			existing.BackendFingerprint == backend.Fingerprint && (existing.State == StateProvisioning || existing.State == StateFailed || existing.State == StateReady) {
			return existing, nil
		}
	}
	return database, err
}

// WithMigrationRehearsalCredential passes one credential to the internal SQL
// runner. The provider destroys both run logins with the empty database.
func (s *Service) WithMigrationRehearsalCredential(ctx context.Context, account, databaseID string, access CredentialAccess, use func(CredentialMaterial) error) error {
	if access != CredentialMigration && access != CredentialReadWrite {
		return ErrInvalid
	}
	d, err := s.store.Get(ctx, account, databaseID)
	if err != nil {
		return err
	}
	if !isMigrationRehearsalDatabase(d) || !inOwnershipScope(ctx, d, account) || d.State != StateReady || databaseDataResource(d) == "" {
		return ErrNotReady
	}
	backend, err := s.registry.Resolve(d.BackendID, d.BackendFingerprint)
	if err != nil {
		return err
	}
	identity := "migration-rehearsal-" + databaseID + "-" + string(access)
	providerContext, cancel := context.WithTimeout(ctx, s.providerTimeout)
	credential, err := backend.Provider.IssueCredentials(providerContext, CredentialRequest{
		ProviderResourceID: databaseDataResource(d), IdentityKey: identity, IdempotencyKey: identity, Access: access,
	})
	cancel()
	if err != nil {
		return normalizeProviderError(err)
	}
	defer clearCredentialMaterial(&credential)
	return use(credential)
}

// DeleteMigrationRehearsalDatabase confirms the run's exact database is gone.
// Preserve the run journal even if reservation never reached provider I/O.
func (s *Service) DeleteMigrationRehearsalDatabase(ctx context.Context, account, databaseID string) (bool, error) {
	d, err := s.store.Get(ctx, account, databaseID)
	if errors.Is(err, ErrNotFound) {
		return true, nil
	}
	if err != nil {
		return false, err
	}
	if !isMigrationRehearsalDatabase(d) {
		return false, ErrConflict
	}
	deleted, err := s.delete(ctx, d)
	return err == nil && deleted.State == StateDeleted, err
}
