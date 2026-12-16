package apidserver

import (
	"context"
	"errors"
	"fmt"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/db"
	"github.com/onebox-faas/faas/pkg/reconcile"
	"github.com/onebox-faas/faas/pkg/state"
)

// sourceAccessRestore is an app's access before a source deploy applied its
// gregale.yaml access key, so a rolled-back deploy can put it back.
type sourceAccessRestore struct {
	previous state.AppManifestAccess
	applied  state.AppManifestAccess
}

// applyManifestAccess applies a single app's gregale.yaml access key on a
// production source deploy (ADR-20261124090000 amendment 1): "public" opens
// the URL, "key" needs a Gregale API key where the plan has that gate, and ""
// returns an app that used to declare access to the plan default. It writes
// below the manual require_authn plan gate, as a project deploy does. The
// app is reloaded first: earlier manifest staging may have rewritten its
// manifest. Project apps are left alone; their project source manages access.
// It returns what to restore if the deploy is rolled back, or nil when
// nothing changed.
func (s *server) applyManifestAccess(ctx context.Context, acct state.Account, appID, access string) (*sourceAccessRestore, *api.Problem) {
	app, err := s.store.AppByID(ctx, appID)
	if err != nil {
		return nil, api.ErrCapacity("could not read the app to apply the manifest's access key")
	}
	if app.ProjectID != "" {
		return nil, nil
	}
	change := reconcile.DeclaredAccessChange(access, app.Manifest.DeclaredAccess, acct.Plan, app.RequireAuthn, app.PublicAuthMode)
	if !change.Changed() {
		return nil, nil
	}
	previous := app.ManifestAccess()
	desired := state.AppManifestAccess{RequireAuthn: change.RequireAuthn, PublicAuthMode: change.PublicAuthMode, DeclaredAccess: change.Declared}
	applied, err := s.writeAppAccess(ctx, appID, previous, desired)
	if errors.Is(err, state.ErrAppManifestAccessChanged) {
		return nil, api.ErrSourceRefStale("application access changed during source deployment; retry with its current settings")
	}
	if err != nil {
		return nil, api.ErrCapacity("could not apply the manifest's access key")
	}
	s.audit.Emit(ctx, "app.access_changed", &acct.ID, map[string]any{
		"app_id": app.ID, "slug": app.Slug, "source": "manifest", "declared": access,
		"old_require_authn": app.RequireAuthn, "new_require_authn": change.RequireAuthn,
		"old_public_auth_mode": app.PublicAuthMode, "new_public_auth_mode": change.PublicAuthMode,
	})
	return &sourceAccessRestore{previous: previous, applied: applied}, nil
}

// restoreManifestAccess undoes applyManifestAccess for a rolled-back deploy.
func (s *server) restoreManifestAccess(ctx context.Context, appID string, restore *sourceAccessRestore) error {
	if restore == nil {
		return nil
	}
	_, err := s.writeAppAccess(ctx, appID, restore.applied, restore.previous)
	if err != nil && !errors.Is(err, state.ErrAppManifestAccessChanged) {
		return fmt.Errorf("restore app access: %w", err)
	}
	return nil
}

func (s *server) writeAppAccess(ctx context.Context, appID string, expected, desired state.AppManifestAccess) (state.AppManifestAccess, error) {
	app, err := s.store.UpdateApp(ctx, appID, state.UpdateAppParams{
		ManifestAccessUpdate: &state.AppManifestAccessUpdate{Expected: expected, Desired: desired},
	})
	if err != nil {
		return state.AppManifestAccess{}, err
	}
	_ = s.notif.Notify(ctx, db.NotifyAppChanged,
		fmt.Sprintf(`{"kind":"updated","slug":"%s","app_id":"%s","lifecycle_changed":false}`, app.Slug, app.ID))
	return app.ManifestAccess(), nil
}
