package apidserver

import (
	"context"
	"crypto/sha256"
	"errors"
	"net/http"
	"slices"
	"time"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/apid/appaccess"
	"github.com/onebox-faas/faas/pkg/apid/promotion"
	"github.com/onebox-faas/faas/pkg/state"
)

func (s *server) runBackupScheduleFirstRunWebhooks(ctx context.Context, store state.ProjectBackupScheduleFirstRunWebhookStore) {
	ticker := time.NewTicker(time.Minute)
	defer ticker.Stop()
	for ctx.Err() == nil {
		s.sweepBackupScheduleFirstRunWebhooks(ctx, store)
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
		}
	}
}

func (s *server) sweepBackupScheduleFirstRunWebhooks(ctx context.Context, store state.ProjectBackupScheduleFirstRunWebhookStore) {
	for _, relay := range []func(context.Context, time.Time) error{
		store.RelayProjectBackupScheduleFirstRunWebhook,
		store.RelayProjectBackupScheduleFirstRunOverdueWebhook,
		store.RelayProjectBackupScheduleRecoveryWebhook,
	} {
		for range 16 {
			if ctx.Err() != nil {
				return
			}
			relayCtx, cancel := context.WithTimeout(ctx, 5*time.Second)
			err := relay(relayCtx, time.Now().UTC())
			cancel()
			if errors.Is(err, state.ErrNotFound) {
				break
			}
			if err != nil {
				s.log.Warn("backup schedule webhook could not be queued")
				break
			}
		}
	}
}

func (s *server) resolveProjectWebhook(r *http.Request, acct state.Account,
	target promotion.PostgresRecoveryTarget, ref api.BackupScheduleFirstRunWebhookRef, event string) (state.ProjectBackupScheduleFirstRunWebhookTarget, *api.Problem) {
	var result state.ProjectBackupScheduleFirstRunWebhookTarget
	if p, ok := principalFrom(r); !ok || !principalHasScope(p, api.ScopesDeployWriteSurface) {
		return result, api.NewProblem(http.StatusForbidden, api.CodeForbidden, "Webhook management required", "Use a credential that can manage the destination app's webhooks.")
	}
	missing := api.NewProblem(http.StatusNotFound, api.CodeNotFound, "Backup schedule webhook not found", "Select an app webhook in this project.")
	if event == api.PostgresPromotionQueryRegressionWebhookEvent {
		missing = api.NewProblem(http.StatusNotFound, api.CodeNotFound, "Regression webhook not found", "Select an app webhook on the selected binding's app.")
	}
	hook, err := s.store.AppWebhookByID(r.Context(), ref.WebhookID)
	if errors.Is(err, state.ErrNotFound) || err == nil && hook.Scope != state.AppWebhookScopeApp {
		return result, missing
	}
	if err != nil {
		return result, api.ErrCapacity("The webhook could not be loaded.")
	}
	app, err := s.store.AppByID(r.Context(), hook.AppID)
	if errors.Is(err, state.ErrNotFound) || err == nil && (app.Slug != ref.App || app.ProjectID != target.ProjectID ||
		app.OrgID != target.OrganizationID || app.AccountID != hook.AccountID) {
		return result, missing
	}
	if err != nil {
		return result, api.ErrCapacity("The webhook app could not be loaded.")
	}
	if _, problem := appaccess.AuthorizeRoute(r, s.store, loadOrgAuditFrom(s.audit), actorAccount(r, acct), app,
		"POST /v1/apps/{slug}/webhooks"); problem != nil {
		return result, problem
	}
	if !hook.Enabled || !slices.Contains(hook.EventFilter, event) ||
		hook.DeliveryFormat != state.AppWebhookDeliveryFormatJSON && hook.DeliveryFormat != state.AppWebhookDeliveryFormatCloudEvents {
		return result, projectWebhookUnavailable(event)
	}
	return state.ProjectBackupScheduleFirstRunWebhookTarget{AppID: app.ID, WebhookID: hook.ID, ReceiverSHA256: sha256.Sum256([]byte(hook.TargetURL))}, nil
}

func projectWebhookUnavailable(event string) *api.Problem {
	if event == api.PostgresPromotionQueryRegressionWebhookEvent {
		return api.NewProblem(http.StatusConflict, "regression_webhook_unavailable", "Promotion regression webhook unavailable",
			"Select an enabled JSON or CloudEvents webhook on the selected binding's app subscribed to "+event+".")
	}
	if event == api.PostgresBackupScheduleRecoveryWebhookEvent {
		return api.NewProblem(http.StatusConflict, "recovery_webhook_unavailable", "Recovery webhook unavailable",
			"Select an enabled JSON or CloudEvents webhook subscribed to "+event+".")
	}
	return api.NewProblem(http.StatusConflict, "first_run_webhook_unavailable", "First-run webhook unavailable",
		"Select an enabled JSON or CloudEvents webhook subscribed to "+event+".")
}
