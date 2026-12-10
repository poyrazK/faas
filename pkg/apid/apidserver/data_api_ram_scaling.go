// adr: 20261021180534 — amendment 1: a Data API runtime's default engine
// pool follows its app's RAM, so the per-instance concurrency the CLI
// declared for that default follows a RAM change.
package apidserver

import (
	"context"
	"net/http"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/state"
)

// dataAPIScalingAfterRAM is the scaling policy a Data API app should store
// once its RAM moves to ramMB, or nil to leave it: only a per-instance value
// the CLI declared for the old size's default pool moves, and only when the
// app sets no DATA_API_POOL of its own (a failed read leaves it).
func (s *server) dataAPIScalingAfterRAM(ctx context.Context, app state.App, ramMB int) *state.ScalingPolicy {
	if ramMB == app.RAMMB || app.ScalingPolicy == nil || !api.IsDataAPILifecycle(app.Manifest.BeforeCheckpoint, app.Manifest.AfterRestore) {
		return nil
	}
	want, ok := api.DataAPIPerInstanceAfterRAMChange(app.ScalingPolicy.PerInstanceConcurrency, app.RAMMB, ramMB)
	if !ok {
		return nil
	}
	secrets, err := s.store.ListAppSecrets(ctx, app.AccountID, app.ID)
	if err != nil {
		return nil
	}
	for _, secret := range secrets {
		if secret.Key == "DATA_API_POOL" && (secret.Scope == "" || secret.Scope == api.DefaultEnvScope) {
			return nil
		}
	}
	policy := *app.ScalingPolicy
	policy.PerInstanceConcurrency = want
	return &policy
}

// followDataAPIScalingRAM applies dataAPIScalingAfterRAM after a reviewed
// scaling change to the app's own (default-scope) RAM. The scaling write has
// committed; a failure here only leaves the old value, which the next
// `data-api deploy` moves.
func (s *server) followDataAPIScalingRAM(r *http.Request, app state.App, receipt api.AppScalingReceipt) {
	if receipt.Scope != api.DefaultEnvScope {
		return
	}
	policy := s.dataAPIScalingAfterRAM(r.Context(), app, receipt.Settings.RAMMB)
	if policy == nil {
		return
	}
	if _, err := s.store.UpdateApp(r.Context(), app.ID, state.UpdateAppParams{ScalingPolicy: policy, SetScalingPolicy: true}); err != nil && s.log != nil {
		s.log.Warn("data api: per-instance concurrency after a RAM change", "app", app.ID, "err", err)
	}
}
