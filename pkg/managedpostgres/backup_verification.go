package managedpostgres

import (
	"context"
	"errors"
	"io"

	"github.com/google/uuid"
	"github.com/onebox-faas/faas/pkg/pgarchive"
)

// ErrBackupVerificationTargetTooSmall means the provider's largest target
// cannot satisfy the archive import's free-space requirement.
var ErrBackupVerificationTargetTooSmall = errors.New("backup verification target storage limit is too small")

// EnsureBackupVerificationTarget uses the same hidden database reservation as
// migration rehearsals. The caller derives the target ID from its durable run.
func (s *Service) EnsureBackupVerificationTarget(ctx context.Context, account, sourceID, targetID string, manifest pgarchive.Manifest) (bool, error) {
	id, err := uuid.Parse(targetID)
	if err != nil || id.Version() != 5 || id.String() != targetID || sourceID == targetID || !manifest.Valid() {
		return false, ErrInvalid
	}
	target, err := s.backupVerificationTarget(ctx, account, targetID)
	switch {
	case err == nil:
		if target.Spec.PostgresMajor != manifest.Major {
			return false, ErrConflict
		}
		if target.State != StateReady {
			target, err = s.Reconcile(ctx, account, targetID)
		}
	case errors.Is(err, ErrNotFound):
		source, err := s.ExportSource(ctx, account, sourceID)
		if err != nil {
			return false, err
		}
		backend, err := s.registry.Resolve(source.BackendID, source.BackendFingerprint)
		if err != nil {
			return false, err
		}
		if _, ok := backend.Provider.(archiveImporter); !ok {
			return false, ErrUnsupported
		}
		// The guest needs twice the input size plus headroom for WAL and
		// its free-space floor. Round to whole GiB for native provisioning.
		const gib = 1 << 30
		size := max(manifest.DatabaseBytes, manifest.SizeBytes)
		storageBytes := (2*size + size/4 + 2*gib - 1) / gib * gib
		if limit := backend.Capabilities.MaxStorageBytes; limit > 0 && storageBytes > limit {
			// The import needs twice the source and leaves a free-space floor.
			// Use the maximum volume when only the provisioning headroom exceeds it.
			storageBytes = limit / gib * gib
			if 2*size+max(storageBytes/20, 128<<20) > storageBytes {
				return false, ErrBackupVerificationTargetTooSmall
			}
		}
		spec := Spec{Region: source.Spec.Region, PostgresMajor: manifest.Major, Class: ClassDevelopment,
			Availability: AvailabilitySingleZone, ScaleToZero: true, StorageLimitBytes: storageBytes}
		target, err := s.create(ctx, CreateRequest{AccountID: account, Name: migrationRehearsalDatabaseName(targetID), Spec: spec}, targetID, backend)
		return err == nil && target.State == StateReady, err
	}
	return err == nil && target.State == StateReady, err
}

func (s *Service) backupVerificationTarget(ctx context.Context, account, id string) (Database, error) {
	d, err := s.store.Get(ctx, account, id)
	if err == nil && (!isMigrationRehearsalDatabase(d) || d.OrgID != Organization(ctx)) {
		err = ErrConflict
	}
	return d, err
}

type archiveImporter interface {
	ImportArchive(context.Context, string, string, pgarchive.Manifest, io.Reader) (ImportStatus, error)
}

func (s *Service) RestoreBackupVerificationTarget(ctx context.Context, account, target, operation string, manifest pgarchive.Manifest, src io.Reader) (ImportStatus, error) {
	d, err := s.backupVerificationTarget(ctx, account, target)
	if err != nil {
		return ImportStatus{}, err
	}
	if d.State != StateReady || d.ProviderResourceID == "" || d.ObservedGeneration != d.DesiredGeneration ||
		!validResizeRequestID(operation) || !manifest.Valid() || src == nil || d.Spec.PostgresMajor != manifest.Major {
		return ImportStatus{}, ErrConflict
	}
	backend, err := s.registry.Resolve(d.BackendID, d.BackendFingerprint)
	if err != nil {
		return ImportStatus{}, err
	}
	importer, ok := backend.Provider.(archiveImporter)
	if !ok {
		return ImportStatus{}, ErrUnsupported
	}
	return importer.ImportArchive(ctx, d.ProviderResourceID, operation, manifest, src)
}

func (s *Service) BackupVerificationImportStatus(ctx context.Context, account, target string) (ImportStatus, error) {
	d, err := s.backupVerificationTarget(ctx, account, target)
	if err != nil {
		return ImportStatus{}, err
	}
	if d.State != StateReady || d.ProviderResourceID == "" {
		return ImportStatus{}, ErrNotReady
	}
	backend, err := s.registry.Resolve(d.BackendID, d.BackendFingerprint)
	if err != nil {
		return ImportStatus{}, err
	}
	importer, ok := backend.Provider.(CustomerImporter)
	if !ok {
		return ImportStatus{}, ErrUnsupported
	}
	return importer.ImportStatus(ctx, d.ProviderResourceID)
}

func (s *Service) DeleteBackupVerificationTarget(ctx context.Context, account, target string) (bool, error) {
	d, err := s.backupVerificationTarget(ctx, account, target)
	if errors.Is(err, ErrNotFound) {
		return true, nil
	}
	if err != nil {
		return false, err
	}
	deleted, err := s.delete(ctx, d)
	return err == nil && deleted.State == StateDeleted, err
}
