package appevents

import (
	"context"
	"errors"
	"net/http"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/apid/httpkit"
	"github.com/onebox-faas/faas/pkg/state"
)

func (s *Service) PreviewEventRoutingImpact(w http.ResponseWriter, r *http.Request, acct state.Account) {
	w.Header().Set("Cache-Control", "no-store")
	var req api.EventRoutingImpactRequest
	if err := httpkit.DecodeJSON(r, &req); err != nil {
		api.WriteProblem(w, api.ErrValidation(err.Error()))
		return
	}
	app, ok := s.Host.LoadApp(w, r, acct, r.PathValue("slug"))
	if !ok {
		return
	}
	store, ok := s.Host.Store().(state.EventRoutingImpactStore)
	if !ok {
		api.WriteProblem(w, api.ErrInternal("event routing impact store"))
		return
	}
	result, err := store.PreviewEventRoutingImpact(r.Context(), acct.ID, app.ID, req)
	if err != nil {
		problem := eventRoutingImpactProblem(err)
		if problem.Status >= http.StatusInternalServerError {
			s.Host.Logger().ErrorContext(r.Context(), "read retained event routing impact", "err", err)
		}
		api.WriteProblem(w, problem)
		return
	}
	for i := range result.Examples {
		example := &result.Examples[i]
		example.ReceiptURL = EventReceiptURL(example.EventSource, example.EventID)
	}
	httpkit.WriteJSON(w, http.StatusOK, result)
}

func eventRoutingImpactProblem(err error) *api.Problem {
	switch {
	case errors.Is(err, state.ErrNotFound):
		return api.NewProblem(http.StatusNotFound, api.CodeNotFound, "Not found", "no such app")
	case errors.Is(err, state.ErrEventRoutingImpactQuery):
		return api.ErrValidation(err.Error())
	case errors.Is(err, context.DeadlineExceeded), errors.Is(err, context.Canceled):
		return api.NewProblem(http.StatusServiceUnavailable, "event_routing_impact_timeout", "Event routing impact read timed out", "Narrow the acceptance range or reduce the limit and retry.")
	default:
		return api.ErrCapacity("could not read retained event routing impact")
	}
}
