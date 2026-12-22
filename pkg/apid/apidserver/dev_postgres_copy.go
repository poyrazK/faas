package apidserver

import (
	"context"
	"errors"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/apid/previewdb"
	"github.com/onebox-faas/faas/pkg/managedpostgres"
	"github.com/onebox-faas/faas/pkg/state"
)

// devDatabaseCopiesCapability gates new developer copies (ADR-20261222125255).
// It must stay off until every apid replica runs a release whose preview
// database sweep knows developer sessions: an older sweep purges their copies.
const devDatabaseCopiesCapability = "dev-database-copies"

// errDevPostgresSourceConflict refuses a copy while the session has an empty
// database or a copy of another source.
var errDevPostgresSourceConflict = errors.New("developer environment has a database of another origin")

// ensureDevPostgresCopy is ensureDevPostgres for a session whose database is,
// or is asked to be, a copy of a managed database. existing is the session's
// current database. Without a requested source the current copy is kept,
// whatever its source's setting is now.
func (s *server) ensureDevPostgresCopy(ctx context.Context, acct state.Account, app state.App, request *api.DevPostgresRequest, existing *managedpostgres.Database) (*api.DevPostgresResponse, error) {
	if state.IsAPISandbox(app) || request.Region != "" && request.SourceDatabaseID != "" {
		return nil, managedpostgres.ErrInvalid
	}
	if existing != nil && !previewdb.OwnsDeveloperCopy(app, *existing) {
		if existing.Preview.IsZero() && isDevPostgresDatabase(*existing) {
			return nil, errDevPostgresSourceConflict
		}
		return nil, managedpostgres.ErrConflict
	}
	if existing != nil {
		if request.SourceDatabaseID != "" && existing.Preview.SourceDatabaseID != request.SourceDatabaseID {
			return nil, errDevPostgresSourceConflict
		}
		if existing.State == managedpostgres.StateDeleting {
			return nil, managedpostgres.ErrConflict
		}
		if request.SourceDatabaseID == "" {
			return s.bindDevPostgres(ctx, app, *existing, false)
		}
	} else if !s.capabilityEnabledFor(devDatabaseCopiesCapability, acct, app) {
		return nil, managedpostgres.ErrDeveloperCopyNotAllowed
	}
	manager := s.previewDatabaseManager()
	manager.AllowMasked = s.capabilityEnabledFor(nativePostgresOperationsCapability, acct, app)
	database, err := manager.EnsureDeveloper(ctx, acct.Plan, app, request.SourceDatabaseID)
	if err != nil {
		return nil, err
	}
	out, err := s.bindDevPostgres(ctx, app, database, existing == nil)
	if err == nil && existing == nil {
		mode := "copy"
		if database.IsMaskedBranch() {
			mode = "masked"
		}
		s.audit.Emit(ctx, "dev.postgres.copied", &acct.ID, map[string]any{
			"app_id": app.ID, "slug": app.Slug, "database_id": database.ID,
			"source_database_id": request.SourceDatabaseID, "mode": mode,
		})
	}
	return out, err
}

// devPostgresCopyProblem maps the refusals only a developer copy has; nil
// leaves err to the general mapping.
func devPostgresCopyProblem(err error) *api.Problem {
	switch {
	case errors.Is(err, errDevPostgresSourceConflict), errors.Is(err, managedpostgres.ErrPreviewReplacementRequired):
		return api.ErrDevPostgresSourceConflict()
	case errors.Is(err, managedpostgres.ErrDeveloperCopyNotAllowed), errors.Is(err, managedpostgres.ErrPreviewsOff):
		return api.ErrDevPostgresCopyNotAllowed()
	default:
		return nil
	}
}
