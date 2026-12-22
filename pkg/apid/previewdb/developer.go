package previewdb

import (
	"context"
	"errors"
	"fmt"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/managedpostgres"
	"github.com/onebox-faas/faas/pkg/state"
)

// Developer copies (ADR-20261222125255): `gregale dev --postgres-from` gives a
// developer session a copy of a managed database, under the source's previews
// setting. The session app owns it and it has the app's name, as the session's
// empty database would.

// EnsureDeveloper returns app's copy of sourceID, making it when there is
// none. A copy that is still provisioning is returned provisioning.
func (m Manager) EnsureDeveloper(ctx context.Context, plan api.Plan, app state.App, sourceID string) (managedpostgres.Database, error) {
	id, ok := DeveloperEnvironment(app)
	if !ok {
		return managedpostgres.Database{}, managedpostgres.ErrInvalid
	}
	limit := api.ManagedPostgresDeveloperCopiesMax(plan)
	if limit <= 0 {
		return managedpostgres.Database{}, managedpostgres.ErrQuotaExceeded
	}
	database, err := m.Databases.EnsurePreviewDatabase(ctx, managedpostgres.PreviewDatabaseRequest{
		AccountID: app.AccountID, Owner: managedpostgres.PreviewOwner{SourceDatabaseID: sourceID, EnvironmentID: id},
		DeveloperName: app.Slug, StorageLimitBytes: StorageLimitBytes(plan), Limit: limit, AllowMasked: m.AllowMasked,
	})
	if err != nil {
		return managedpostgres.Database{}, fmt.Errorf("previewdb: copy database for developer session: %w", err)
	}
	if database.State == managedpostgres.StateDeleting {
		return managedpostgres.Database{}, fmt.Errorf("previewdb: the developer session's copy is being deleted: %w", managedpostgres.ErrConflict)
	}
	return database, nil
}

// BindDeveloper binds a developer session's app to its copy and reports
// whether it made the binding. One still provisioning, or held by its
// reconciler, is returned without an error: the CLI waits for it.
func (m Manager) BindDeveloper(ctx context.Context, request managedpostgres.CreateBindingRequest) (managedpostgres.Binding, bool, error) {
	request.PreviewSetup = true
	binding, created, err := m.Bindings.CreateWithResult(ctx, request)
	if stillBinding(err, binding, request.DatabaseID, request.AppID) {
		return binding, created, nil
	}
	return binding, created, err
}

// OwnsDeveloperCopy reports whether database is app's developer copy.
func OwnsDeveloperCopy(app state.App, database managedpostgres.Database) bool {
	id, ok := DeveloperEnvironment(app)
	return ok && database.Preview.Developer() && database.Preview.EnvironmentID == id
}

// PurgeDeveloper purges a developer copy and its bindings at once. A copy
// already gone is not an error.
func (m Manager) PurgeDeveloper(ctx context.Context, accountID, databaseID string) error {
	if _, err := m.Purge(ctx, accountID, databaseID); err != nil && !errors.Is(err, managedpostgres.ErrNotFound) {
		return fmt.Errorf("previewdb: purge developer copy: %w", err)
	}
	return nil
}
