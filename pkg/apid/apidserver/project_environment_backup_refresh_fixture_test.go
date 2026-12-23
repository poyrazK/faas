//go:build !no_pg

package apidserver_test

import (
	"bytes"
	"context"
	"fmt"
	"io"
	"log/slog"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/onebox-faas/faas/pkg/agekey"
	"github.com/onebox-faas/faas/pkg/apid/postgresexport"
	"github.com/onebox-faas/faas/pkg/managedpostgres"
	"github.com/onebox-faas/faas/pkg/objectstorage"
	"github.com/onebox-faas/faas/pkg/pgarchive"
	"github.com/onebox-faas/faas/pkg/pgexport"
	"github.com/onebox-faas/faas/pkg/pgextension"
	"github.com/onebox-faas/faas/pkg/storage"
)

type environmentBackupRefreshProvider struct {
	databases      map[string]managedpostgres.Database
	mu             sync.Mutex
	objects        map[string][]byte
	cleanupAllowed atomic.Bool
	captures       atomic.Int32
}

func startEnvironmentBackupRefreshWorkers(t *testing.T, pool *pgxpool.Pool, databases ...managedpostgres.Database) (*postgresexport.Service, *postgresexport.BackupSchedules, *postgresexport.BackupVerifications, *environmentBackupRefreshProvider) {
	t.Helper()
	staging, err := storage.NewLocalStorageBackend(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	identity, err := agekey.GenerateClassicIdentity()
	if err != nil {
		t.Fatal(err)
	}
	provider := &environmentBackupRefreshProvider{databases: make(map[string]managedpostgres.Database, len(databases)), objects: map[string][]byte{}}
	for _, db := range databases {
		provider.databases[db.ID] = db
	}
	exports := postgresexport.New(pool, staging, provider, identity.Recipient, func() []*agekey.Identity { return []*agekey.Identity{identity} })
	schedules := postgresexport.NewBackupSchedules(pool, exports, provider)
	verifications := postgresexport.NewBackupVerifications(schedules, provider, provider)
	ctx, cancel := context.WithCancel(t.Context())
	logger := slog.New(slog.NewTextHandler(io.Discard, nil))
	var workers sync.WaitGroup
	workers.Go(func() { exports.Run(ctx, logger) })
	workers.Go(func() { schedules.Run(ctx, logger) })
	workers.Go(func() { verifications.Run(ctx, logger) })
	t.Cleanup(func() { cancel(); workers.Wait() })
	return exports, schedules, verifications, provider
}

func (f *environmentBackupRefreshProvider) ExportSource(_ context.Context, owner, database string) (managedpostgres.Database, error) {
	db, ok := f.databases[database]
	if !ok || owner != db.AccountID {
		return managedpostgres.Database{}, managedpostgres.ErrNotFound
	}
	return db, nil
}

func (f *environmentBackupRefreshProvider) ExportDatabase(_ context.Context, _, _ string, _ int64, writer io.Writer) (pgexport.Source, error) {
	f.captures.Add(1)
	_, err := io.WriteString(writer, "PGDMP environment backup refresh fixture")
	return pgexport.Source{Major: 16, CapturedAt: time.Now().UTC(), DatabaseBytes: 128, Extensions: []pgextension.Installed{}}, err
}

func (f *environmentBackupRefreshProvider) CheckBackupDestination(context.Context, postgresexport.BackupDestination) error {
	return nil
}

func (f *environmentBackupRefreshProvider) PutBackupObject(_ context.Context, _ postgresexport.BackupDestination, key, _, _ string, _ int64, openBody func() (io.ReadCloser, error)) error {
	body, err := openBody()
	if err != nil {
		return err
	}
	defer body.Close() //nolint:errcheck
	data, err := io.ReadAll(body)
	if err != nil {
		return err
	}
	f.mu.Lock()
	defer f.mu.Unlock()
	if previous, ok := f.objects[key]; ok && !bytes.Equal(data, previous) {
		return managedpostgres.ErrConflict
	}
	f.objects[key] = data
	return nil
}

func (f *environmentBackupRefreshProvider) OpenBackupObject(_ context.Context, _ postgresexport.BackupDestination, key string) (io.ReadCloser, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	data, ok := f.objects[key]
	if !ok {
		return nil, objectstorage.ErrNotFound
	}
	return io.NopCloser(bytes.NewReader(data)), nil
}

func (f *environmentBackupRefreshProvider) EnsureBackupVerificationTarget(context.Context, string, string, string, pgarchive.Manifest) (bool, error) {
	return true, nil
}

func (f *environmentBackupRefreshProvider) BackupVerificationImportStatus(context.Context, string, string) (managedpostgres.ImportStatus, error) {
	return managedpostgres.ImportStatus{}, managedpostgres.ErrNotFound
}

func (f *environmentBackupRefreshProvider) RestoreBackupVerificationTarget(_ context.Context, _, _, operation string, manifest pgarchive.Manifest, body io.Reader) (managedpostgres.ImportStatus, error) {
	if err := manifest.Copy(io.Discard, body); err != nil {
		return managedpostgres.ImportStatus{}, err
	}
	return managedpostgres.ImportStatus{OperationID: operation, State: managedpostgres.ImportDone}, nil
}

func (f *environmentBackupRefreshProvider) CheckBackupVerificationTarget(context.Context, string, string) error {
	return nil
}

func (f *environmentBackupRefreshProvider) DeleteBackupVerificationTarget(context.Context, string, string) (bool, error) {
	return f.cleanupAllowed.Load(), nil
}

func (f *environmentBackupRefreshProvider) archiveCount() int {
	f.mu.Lock()
	defer f.mu.Unlock()
	count := 0
	for key := range f.objects {
		if strings.HasSuffix(key, ".dump") {
			count++
		}
	}
	return count
}

func advanceEnvironmentBackupRefresh(ctx context.Context, t *testing.T, pool *pgxpool.Pool, database string) {
	t.Helper()
	if _, err := pool.Exec(ctx, `UPDATE native_postgres_backup_schedules SET retry_at=clock_timestamp()
		WHERE database_id=$1 AND refresh_run AND lease_token IS NULL`, database); err != nil {
		t.Fatal(fmt.Errorf("make refresh delivery ready: %w", err))
	}
	if _, err := pool.Exec(ctx, `UPDATE native_postgres_backup_verifications SET retry_at=clock_timestamp()
		WHERE database_id=$1 AND finished_at IS NULL AND lease_token IS NULL`, database); err != nil {
		t.Fatal(fmt.Errorf("make refresh verification ready: %w", err))
	}
}
