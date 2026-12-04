package releaseevents

import (
	"errors"
	"net/http"
	"strconv"

	"github.com/google/uuid"
	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/apid/appaccess"
	"github.com/onebox-faas/faas/pkg/apid/httpkit"
	"github.com/onebox-faas/faas/pkg/auth/middleware"
	"github.com/onebox-faas/faas/pkg/state"
)

const routingRetryRoute = "POST /v1/deployments/{id}/event-routing-incidents/{incident_id}/recovery/retry"

type routingRecoveryScope struct {
	store      state.ReleaseEventRoutingRecoveryStore
	deployment state.Deployment
	incident   string
	subscriber state.App
}

func (h Handler) loadRoutingRecovery(w http.ResponseWriter, r *http.Request, acct state.Account) (routingRecoveryScope, bool) {
	var scope routingRecoveryScope
	store, d, ok := recoveryStore[state.ReleaseEventRoutingRecoveryStore](h, w, r, acct)
	if !ok {
		return scope, false
	}
	incident, err := uuid.Parse(r.PathValue("incident_id"))
	if err != nil {
		httpkit.NotFound(w, "no such routing incident")
		return scope, false
	}
	targetID, err := store.ReleaseEventRoutingRecoverySubscriber(r.Context(), acct.ID, d.AppID, d.ID, incident.String())
	if err != nil {
		h.writeRoutingRecoveryProblem(w, r, err)
		return scope, false
	}
	target, err := h.Store.AppByID(r.Context(), targetID)
	if err != nil || target.AccountID != acct.ID {
		if err == nil {
			err = state.ErrNotFound
		}
		h.writeRoutingRecoveryProblem(w, r, err)
		return scope, false
	}
	if problem := h.AuthorizeApp(r, acct, target); problem != nil {
		api.WriteProblem(w, problem)
		return scope, false
	}
	return routingRecoveryScope{store: store, deployment: d, incident: incident.String(), subscriber: target}, true
}

func (h Handler) RoutingRecovery(w http.ResponseWriter, r *http.Request, acct state.Account) {
	scope, ok := h.loadRoutingRecovery(w, r, acct)
	if !ok {
		return
	}
	d := scope.deployment
	if r.Method == http.MethodGet {
		preview, err := scope.store.PreviewReleaseEventRoutingRecovery(r.Context(), acct.ID, d.AppID, d.ID, scope.incident, r.URL.Query().Get("after"))
		if err != nil {
			h.writeRoutingRecoveryProblem(w, r, err)
			return
		}
		writeJSON(w, http.StatusOK, preview)
		return
	}
	var req api.ReleaseEventRecoveryRequest
	if err := httpkit.DecodeJSONSized(r, &req, 8<<10); err != nil || req.Selection == "" {
		api.WriteProblem(w, api.ErrValidation("Supply a selection from the routing incident recovery preview."))
		return
	}
	job, err := scope.store.ApplyReleaseEventRoutingRecovery(r.Context(), acct.ID, d.AppID, d.ID, scope.incident, req.Selection)
	if err != nil {
		h.writeRoutingRecoveryProblem(w, r, err)
		return
	}
	w.Header().Set("Location", "/v1/event-replays/"+job.ID)
	writeJSON(w, http.StatusAccepted, job)
}

func (h Handler) RecheckRoutingReceipt(w http.ResponseWriter, r *http.Request, acct state.Account) {
	scope, ok := h.loadRoutingRecovery(w, r, acct)
	if !ok {
		return
	}
	d := scope.deployment
	query := r.URL.Query()
	guard, err := api.ParseAppEventAcceptanceGuard(query.Get("expected_accepted_at"))
	if err != nil {
		api.WriteProblem(w, api.ErrValidation(err.Error()))
		return
	}
	result, err := scope.store.RecheckReleaseEventRoutingReceipt(r.Context(), acct.ID, d.AppID, d.ID, scope.incident, api.ReleaseEventRoutingReceiptQuery{
		EventSource: query.Get("source"), EventID: query.Get("event_id"), ExpectedAcceptedAt: guard.ExpectedAcceptedAt,
	})
	switch {
	case errors.Is(err, state.ErrNotFound):
		httpkit.NotFound(w, "no such receipt in this routing incident")
	case errors.Is(err, state.ErrRoutingIncidentReceiptReplaced):
		api.WriteProblem(w, api.NewProblem(http.StatusConflict, "event_acceptance_replaced", "Event acceptance replaced", err.Error()))
	case err != nil:
		h.writeRoutingRecoveryProblem(w, r, err)
	default:
		writeJSON(w, http.StatusOK, result)
	}
}

func (h Handler) RoutingRecoveryStatus(w http.ResponseWriter, r *http.Request, acct state.Account) {
	scope, ok := h.loadRoutingRecovery(w, r, acct)
	if !ok {
		return
	}
	query := r.URL.Query()
	options := api.ReleaseEventRoutingRecoveryStatusOptions{After: query.Get("after")}
	if raw := query.Get("limit"); raw != "" {
		limit, err := strconv.Atoi(raw)
		if err != nil || limit < 1 || limit > api.EventReplayPreviewPageMax {
			api.WriteProblem(w, api.ErrValidation("limit must be between 1 and 100"))
			return
		}
		options.Limit = limit
	}
	if raw := query.Get("retryable_only"); raw != "" {
		retryable, err := strconv.ParseBool(raw)
		if err != nil {
			api.WriteProblem(w, api.ErrValidation("retryable_only must be true or false"))
			return
		}
		options.RetryableOnly = retryable
	}
	d := scope.deployment
	out, err := scope.store.ReadReleaseEventRoutingRecoveryStatus(r.Context(), acct.ID, d.AppID, d.ID, scope.incident, options)
	if err != nil {
		h.writeRoutingRecoveryProblem(w, r, err)
		return
	}
	for _, item := range out.Items {
		if item.Retry != nil {
			if !h.canRetryRoutingRecovery(r, acct, scope) {
				for i := range out.Items {
					out.Items[i].Retry = nil
				}
			}
			break
		}
	}
	writeJSON(w, http.StatusOK, out)
}

func (h Handler) canRetryRoutingRecovery(r *http.Request, acct state.Account, scope routingRecoveryScope) bool {
	if !middleware.HasScope(r, api.ScopesDeployWriteSurface...) {
		return false
	}
	publisher, err := h.Store.AppByID(r.Context(), scope.deployment.AppID)
	if err != nil {
		return false
	}
	actor := actorAccount(r, acct)
	for _, app := range []state.App{publisher, scope.subscriber} {
		probe := r.Clone(r.Context())
		probe.Method = http.MethodPost
		probe.URL.Path = "/v1/deployments/" + scope.deployment.ID + "/event-routing-incidents/" + scope.incident + "/recovery/retry"
		if _, problem := appaccess.AuthorizeRoute(probe, h.Store, nil, actor, app, routingRetryRoute); problem != nil {
			return false
		}
	}
	return true
}

func (h Handler) RetryRoutingRecoveryItem(w http.ResponseWriter, r *http.Request, acct state.Account) {
	scope, ok := h.loadRoutingRecovery(w, r, acct)
	if !ok {
		return
	}
	var request api.ReleaseEventRoutingRecoveryRetryRequest
	if err := httpkit.DecodeJSONSized(r, &request, 2<<10); err != nil {
		api.WriteProblem(w, api.ErrValidation("Supply the retry details from an approved routing recovery item."))
		return
	}
	d := scope.deployment
	authorization := routingRecoveryRetryAuthorization(r, acct, scope.subscriber.OrgID)
	out, err := scope.store.RetryReleaseEventRoutingRecoveryItem(r.Context(), acct.ID, d.AppID, d.ID, scope.incident, request, authorization)
	if request.DeferOnCapacity && errors.Is(err, state.ErrEventReplayBackfillQuota) {
		out, err = scope.store.DeferReleaseEventRoutingRecoveryRetry(r.Context(), acct.ID, d.AppID, d.ID, scope.incident, request, authorization)
	}
	switch {
	case errors.Is(err, state.ErrReleaseEventRecoveryQuery):
		api.WriteProblem(w, api.ErrValidation("Supply the retry details from an approved routing recovery item."))
	case errors.Is(err, state.ErrEventReplayGenerationChanged):
		api.WriteProblem(w, api.NewProblem(http.StatusConflict, api.CodeReleaseEventRecoveryChanged, "Routing attempt changed", "Another retry changed this routing attempt. Review its current status."))
	case errors.Is(err, state.ErrEventReplayBackfillState), errors.Is(err, state.ErrReleaseEventRecoveryChanged):
		api.WriteProblem(w, api.NewProblem(http.StatusConflict, api.CodeReleaseEventRecoveryChanged, "Routing attempt changed", "This routing attempt is no longer retryable. Review its current status."))
	case errors.Is(err, state.ErrRoutingReceiptReviewExpired):
		api.WriteProblem(w, api.NewProblem(http.StatusConflict, api.CodeReleaseEventRecoveryUnavailable, "Receipt unavailable", "The original receipt is no longer available for this backfill item."))
	case errors.Is(err, state.ErrEventReplayAcceptanceChanged):
		api.WriteProblem(w, api.NewProblem(http.StatusConflict, api.CodeReleaseEventRecoveryChanged, "Event acceptance changed", "Review the item to verify the receipt you want to retry."))
	case errors.Is(err, state.ErrEventDeliveryExpired):
		api.WriteProblem(w, api.NewProblem(http.StatusConflict, api.CodeReleaseEventRecoveryUnavailable, "Delivery expired", "The delivery deadline for this receipt has passed."))
	case errors.Is(err, state.ErrNotFound):
		httpkit.NotFound(w, "no such approved recovery item in this routing incident")
	case errors.Is(err, state.ErrOrgAccessRevoked):
		api.WriteProblem(w, api.ErrOrgRoleForbidden("retry this routing recovery item"))
	case err != nil:
		h.writeRoutingRecoveryProblem(w, r, err)
	default:
		kind := "deployment.event_routing_recovery.item_retried"
		switch {
		case out.WaitingForCapacity:
			kind = "deployment.event_routing_recovery.retry_waiting"
		case request.DeferOnCapacity && out.RetriedCount == 0:
			// The defer found the retry already queued by an earlier attempt:
			// this request started nothing.
			kind = "deployment.event_routing_recovery.retry_already_queued"
		}
		h.Audit.Emit(r.Context(), kind, &acct.ID, map[string]any{
			"deployment_id": d.ID, "app_id": d.AppID, "routing_incident_id": scope.incident, "backfill_job_id": out.Job.ID,
			"acceptance_id": request.AcceptanceID, "routing_generation": request.ExpectedGeneration,
		})
		writeJSON(w, http.StatusAccepted, out)
	}
}

// routingRecoveryRetryAuthorization records the grant that confirmed a retry.
// An organization-owned key is kept with it, so a worker that runs the retry
// later checks the key's own row rather than its minter's membership.
func routingRecoveryRetryAuthorization(r *http.Request, acct state.Account, orgID string) state.RoutingRecoveryRetryAuthorization {
	authorization := state.RoutingRecoveryRetryAuthorization{AppOrgID: orgID}
	if p, ok := state.OrgKeyPrincipalFrom(r.Context()); ok {
		authorization.OrgKey = &p
	}
	if grant, ok := appaccess.From(r); ok {
		authorization.Actor = grant.Fence
		return authorization
	}
	actor, key, ok := middleware.AccountFromContext(r)
	if !ok {
		actor = acct
	}
	authorization.Actor = state.OrgAccessFence{AccountID: actor.ID}
	if key != nil {
		authorization.Actor.CredentialID, authorization.Actor.CredentialOrgID, authorization.Actor.AppID = key.ID, key.OrgID, key.AppID
	}
	return authorization
}

func (h Handler) writeRoutingRecoveryProblem(w http.ResponseWriter, r *http.Request, err error) {
	if errors.Is(err, state.ErrNotFound) {
		httpkit.NotFound(w, "no such routing incident")
		return
	}
	h.writeRecoveryProblem(w, r, err)
}
