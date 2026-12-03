package apidserver

import (
	"errors"
	"net/http"

	"github.com/google/uuid"
	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/apid/appaccess"
	"github.com/onebox-faas/faas/pkg/apid/httpkit"
	"github.com/onebox-faas/faas/pkg/state"
)

func (s *server) reviewReleaseEventRoutingReceiptWatch(w http.ResponseWriter, r *http.Request, acct state.Account) {
	scope, ok := s.loadReleaseEventRoutingRecovery(w, r, acct)
	if !ok {
		return
	}
	watchID, err := uuid.Parse(r.PathValue("watch_id"))
	if err != nil {
		s.notFound(w, "no such eligible receipt watch")
		return
	}
	store, ok := s.store.(state.ReleaseEventRoutingReceiptWatchStore)
	if !ok {
		api.WriteProblem(w, api.ErrCapacity("release routing receipt watches are unavailable"))
		return
	}
	d := scope.deployment
	out, err := store.ReviewReleaseEventRoutingReceiptWatch(r.Context(), acct.ID, d.AppID, d.ID, scope.incident, watchID.String())
	switch {
	case errors.Is(err, state.ErrNotFound):
		s.notFound(w, "the receipt watch or its original receipt is unavailable in this routing incident")
	case errors.Is(err, state.ErrRoutingReceiptReviewExpired):
		api.WriteProblem(w, api.NewProblem(http.StatusConflict, api.CodeReleaseEventRecoveryUnavailable, "Receipt expired", err.Error()))
	case errors.Is(err, state.ErrRoutingIncidentReceiptReplaced):
		api.WriteProblem(w, api.NewProblem(http.StatusConflict, "event_acceptance_replaced", "Event acceptance replaced", err.Error()))
	case err != nil:
		s.writeReleaseEventRoutingRecoveryProblem(w, r, err)
	default:
		if progress := out.ApprovedRecovery; progress != nil && progress.InvocationURL != "" {
			s.limitRoutingReceiptInvocationLink(r, acct, scope.subscriber, progress)
		}
		writeJSON(w, http.StatusOK, out)
	}
}

func (s *server) limitRoutingReceiptInvocationLink(r *http.Request, acct state.Account, subscriber state.App, progress *api.ReleaseEventRoutingReceiptRecovery) {
	probe := r.Clone(r.Context())
	probe.URL.Path = progress.InvocationURL
	_, problem := appaccess.AuthorizeRoute(probe, s.store, loadOrgAuditFrom(s.audit), actorAccount(r, acct), subscriber, "GET /v1/invocations/{id}")
	if problem != nil {
		progress.InvocationURL = ""
	}
}

func (s *server) startReleaseEventRoutingReceiptWatch(w http.ResponseWriter, r *http.Request, acct state.Account) {
	scope, ok := s.loadReleaseEventRoutingRecovery(w, r, acct)
	if !ok {
		return
	}
	store, ok := s.store.(state.ReleaseEventRoutingReceiptWatchStore)
	if !ok {
		api.WriteProblem(w, api.ErrCapacity("release routing receipt watches are unavailable"))
		return
	}
	var body struct {
		EventSource        string `json:"event_source"`
		EventID            string `json:"event_id"`
		ExpectedAcceptedAt string `json:"expected_accepted_at"`
	}
	if err := httpkit.DecodeJSONSized(r, &body, 4<<10); err != nil {
		api.WriteProblem(w, api.ErrValidation("supply the source, event ID and expected acceptance timestamp"))
		return
	}
	guard, err := api.ParseAppEventAcceptanceGuard(body.ExpectedAcceptedAt)
	if err != nil || guard.ExpectedAcceptedAt == nil {
		api.WriteProblem(w, api.ErrValidation("expected_accepted_at must be an RFC3339 timestamp with its original precision"))
		return
	}
	d := scope.deployment
	out, err := store.StartReleaseEventRoutingReceiptWatch(r.Context(), acct.ID, d.AppID, d.ID, scope.incident, api.ReleaseEventRoutingReceiptWatchRequest{
		EventSource: body.EventSource, EventID: body.EventID, ExpectedAcceptedAt: *guard.ExpectedAcceptedAt,
	})
	switch {
	case errors.Is(err, state.ErrNotFound):
		s.notFound(w, "no such receipt in this routing incident")
	case errors.Is(err, state.ErrRoutingIncidentReceiptReplaced):
		api.WriteProblem(w, api.NewProblem(http.StatusConflict, "event_acceptance_replaced", "Event acceptance replaced", err.Error()))
	case errors.Is(err, state.ErrRoutingReceiptWatchResolved):
		api.WriteProblem(w, api.NewProblem(http.StatusConflict, api.CodeReleaseEventRecoveryChanged, "Receipt evidence changed", err.Error()))
	case errors.Is(err, state.ErrRoutingReceiptWatchCapacity):
		api.WriteProblem(w, api.NewProblem(http.StatusTooManyRequests, "routing_receipt_watch_limit", "Active receipt watch limit reached", err.Error()))
	case err != nil:
		s.writeReleaseEventRoutingRecoveryProblem(w, r, err)
	default:
		writeJSON(w, http.StatusAccepted, out)
	}
}
