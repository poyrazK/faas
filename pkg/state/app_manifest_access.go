package state

import (
	"context"

	"github.com/jackc/pgx/v5"
)

// AppManifestAccess contains the app access settings managed by gregale.yaml.
type AppManifestAccess struct {
	RequireAuthn   bool
	PublicAuthMode string
	DeclaredAccess string
}

func (a App) ManifestAccess() AppManifestAccess {
	return AppManifestAccess{a.RequireAuthn, a.PublicAuthMode, a.Manifest.DeclaredAccess}
}

type buildManifestAccessKey struct{}

type buildManifestAccess struct {
	desired func(App) AppManifestAccess
	report  func(context.Context, App, AppManifestAccess, AppManifestAccess)
}

// ContextWithBuildManifestAccess applies source access when the build is
// queued. The store reads current access under the app lock and commits the
// app change and build together. A failed submission never changed access.
func ContextWithBuildManifestAccess(ctx context.Context, desired func(App) AppManifestAccess,
	report func(context.Context, App, AppManifestAccess, AppManifestAccess)) context.Context {
	return context.WithValue(ctx, buildManifestAccessKey{}, buildManifestAccess{desired: desired, report: report})
}

type buildManifestAccessChange struct {
	app    App
	before AppManifestAccess
	after  AppManifestAccess
}

func (p buildManifestAccess) change(app App) *buildManifestAccessChange {
	if p.desired == nil || app.ProjectID != "" {
		return nil
	}
	before, after := app.ManifestAccess(), p.desired(app)
	if before == after {
		return nil
	}
	return &buildManifestAccessChange{app: app, before: before, after: after}
}

func (c *buildManifestAccessChange) report(ctx context.Context) {
	if c != nil {
		p, _ := ctx.Value(buildManifestAccessKey{}).(buildManifestAccess)
		if p.report != nil {
			p.report(ctx, c.app, c.before, c.after)
		}
	}
}

func applyBuildManifestAccessTx(ctx context.Context, tx pgx.Tx, deploymentID string) (*buildManifestAccessChange, error) {
	p, _ := ctx.Value(buildManifestAccessKey{}).(buildManifestAccess)
	if p.desired == nil {
		return nil, nil
	}
	var appID string
	if err := tx.QueryRow(ctx, `select app_id::text from deployments where id = $1`, deploymentID).Scan(&appID); err != nil {
		return nil, mapErr(err)
	}
	app, err := readAppForConfigUpdateTx(ctx, tx, appID)
	if err != nil {
		return nil, err
	}
	change := p.change(app)
	if change == nil {
		return nil, nil
	}
	var params UpdateAppParams
	if change.after.RequireAuthn != change.before.RequireAuthn {
		params.RequireAuthn, params.SetRequireAuthn = &change.after.RequireAuthn, true
	}
	if change.after.PublicAuthMode != change.before.PublicAuthMode {
		params.PublicAuth, params.SetPublicAuth = &AppPublicAuthUpdate{Mode: change.after.PublicAuthMode}, true
	}
	if change.after.DeclaredAccess != change.before.DeclaredAccess {
		manifest := app.Manifest
		manifest.DeclaredAccess = change.after.DeclaredAccess
		params.Manifest = &manifest
	}
	updated, err := updateApp(ctx, tx, app.ID, params)
	if err != nil {
		return nil, err
	}
	change.app, change.after = updated, updated.ManifestAccess()
	return change, nil
}

func (m *MemStore) applyBuildManifestAccessLocked(ctx context.Context, appID string) *buildManifestAccessChange {
	p, _ := ctx.Value(buildManifestAccessKey{}).(buildManifestAccess)
	app := m.apps[appID]
	change := p.change(app)
	if change == nil {
		return nil
	}
	app.RequireAuthn = change.after.RequireAuthn
	if change.after.PublicAuthMode != change.before.PublicAuthMode {
		app.PublicAuthMode = change.after.PublicAuthMode
		app.PublicAuthBasicSealed = nil
	}
	app.Manifest.DeclaredAccess = change.after.DeclaredAccess
	m.apps[appID] = app
	change.app = app
	return change
}
