package apidserver

import (
	"context"
	"fmt"
	"time"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/db"
	"github.com/onebox-faas/faas/pkg/gregalemanifest"
	"github.com/onebox-faas/faas/pkg/reconcile"
	"github.com/onebox-faas/faas/pkg/state"
)

// sourceBuildAccess prepares the single app's gregale.yaml access declaration.
// Dark, project and non-production deployments leave the app's access alone.
func (s *server) sourceBuildAccess(acct state.Account, app state.App, m *gregalemanifest.Manifest, rollout state.Deployment) func(context.Context) context.Context {
	dark := rollout.TrafficPercentExplicit && rollout.TrafficPercent == 0 && rollout.CanaryTotalSteps == 0
	if dark || app.ProjectID != "" || !state.IsProductionScope(rollout.Scope) {
		return nil
	}
	access := ""
	if m != nil {
		access = m.Access
	}
	return func(ctx context.Context) context.Context {
		return state.ContextWithBuildManifestAccess(ctx, func(current state.App) state.AppManifestAccess {
			change := reconcile.DeclaredAccessChange(access, current.Manifest.DeclaredAccess, acct.Plan, current.RequireAuthn, current.PublicAuthMode)
			return state.AppManifestAccess{RequireAuthn: change.RequireAuthn, PublicAuthMode: change.PublicAuthMode, DeclaredAccess: change.Declared}
		}, func(ctx context.Context, updated state.App, old, current state.AppManifestAccess) {
			ctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), 5*time.Second)
			defer cancel()
			_ = s.notif.Notify(ctx, db.NotifyAppChanged,
				fmt.Sprintf(`{"kind":"updated","slug":"%s","app_id":"%s","lifecycle_changed":false}`, updated.Slug, updated.ID))
			s.audit.Emit(ctx, "app.access_changed", &acct.ID, map[string]any{
				"app_id": updated.ID, "slug": updated.Slug, "source": "manifest", "declared": access,
				"old_require_authn": old.RequireAuthn, "new_require_authn": current.RequireAuthn,
				"old_public_auth_mode": old.PublicAuthMode, "new_public_auth_mode": current.PublicAuthMode,
			})
		})
	}
}

func (staged sourceRefManifestStaged) buildContext(ctx context.Context) context.Context {
	if staged.buildAccess != nil {
		return staged.buildAccess(ctx)
	}
	return ctx
}
