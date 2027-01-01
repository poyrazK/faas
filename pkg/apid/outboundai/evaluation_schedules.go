package outboundai

import (
	"errors"
	"net/http"
	"strconv"
	"time"

	"github.com/google/uuid"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/apid/httpkit"
	"github.com/onebox-faas/faas/pkg/state"
)

const evaluationScheduleInvalidDetail = "a schedule needs a target from 2 to the route's last target, a judge_integration_id " +
	"naming one of the account's enabled AI integrations, a judge_model, a sample_size from 1 to 200, a max_loss_rate " +
	"from 0 to 100, and every_hours from 6 to 168"

// scheduleRequest reads the store, the route and, when target is set, the
// target of a schedule request.
func (s *Service) scheduleRequest(w http.ResponseWriter, r *http.Request, target bool) (store state.OutboundAIEvaluationScheduleStore, routeID string, position int, ok bool) {
	if routeID, ok = routePathID(w, r); !ok {
		return nil, "", 0, false
	}
	if target {
		var err error
		if position, err = strconv.Atoi(r.PathValue("target")); err != nil || position < 2 || position > api.OutboundAIRouteTargetsMax {
			problem(w, http.StatusBadRequest, api.CodeValidation, evaluationScheduleInvalidDetail)
			return nil, "", 0, false
		}
	}
	if store, ok = s.Host.Store().(state.OutboundAIEvaluationScheduleStore); !ok {
		problem(w, http.StatusServiceUnavailable, "outbound_ai_unavailable", "AI evaluation schedules are unavailable")
	}
	return store, routeID, position, ok
}

// PutEvaluationSchedule repeats an evaluation of a route target
// (ADR-20261223220000).
func (s *Service) PutEvaluationSchedule(w http.ResponseWriter, r *http.Request, acct state.Account) {
	store, routeID, position, ok := s.scheduleRequest(w, r, true)
	if !ok {
		return
	}
	var req api.PutOutboundAIEvaluationScheduleRequest
	err := httpkit.DecodeJSONSized(r, &req, 4<<10)
	req = req.Normalized()
	if _, idErr := uuid.Parse(req.JudgeIntegrationID); err != nil || idErr != nil || !req.Valid(position) {
		problem(w, http.StatusBadRequest, api.CodeValidation, evaluationScheduleInvalidDetail)
		return
	}
	saved, err := store.PutOutboundAIEvaluationSchedule(r.Context(), state.OutboundAIEvaluationSchedule{
		AccountID: acct.ID, RouteID: routeID, Position: position, JudgeIntegrationID: req.JudgeIntegrationID,
		JudgeModel: req.JudgeModel, SampleSize: *req.SampleSize, MaxLossRate: *req.MaxLossRate, EveryHours: *req.EveryHours,
	})
	if err != nil {
		scheduleProblem(w, err, "AI route not found")
		return
	}
	w.Header().Set("Cache-Control", "no-store")
	httpkit.WriteJSON(w, http.StatusOK, evaluationScheduleResponse(saved))
}

// ListEvaluationSchedules lists a route's schedules.
func (s *Service) ListEvaluationSchedules(w http.ResponseWriter, r *http.Request, acct state.Account) {
	store, routeID, _, ok := s.scheduleRequest(w, r, false)
	if !ok {
		return
	}
	schedules, err := store.ListOutboundAIEvaluationSchedules(r.Context(), acct.ID, routeID)
	if err != nil {
		scheduleProblem(w, err, "AI route not found")
		return
	}
	out := api.OutboundAIEvaluationScheduleList{Items: make([]api.OutboundAIEvaluationSchedule, 0, len(schedules))}
	for _, schedule := range schedules {
		out.Items = append(out.Items, evaluationScheduleResponse(schedule))
	}
	w.Header().Set("Cache-Control", "no-store")
	httpkit.WriteJSON(w, http.StatusOK, out)
}

// DeleteEvaluationSchedule stops a target's schedule.
func (s *Service) DeleteEvaluationSchedule(w http.ResponseWriter, r *http.Request, acct state.Account) {
	store, routeID, position, ok := s.scheduleRequest(w, r, true)
	if !ok {
		return
	}
	if err := store.DeleteOutboundAIEvaluationSchedule(r.Context(), acct.ID, routeID, position); err != nil {
		scheduleProblem(w, err, "AI evaluation schedule not found")
		return
	}
	w.WriteHeader(http.StatusNoContent)
}

func scheduleProblem(w http.ResponseWriter, err error, notFound string) {
	switch {
	case errors.Is(err, state.ErrNotFound):
		httpkit.NotFound(w, notFound)
	case errors.Is(err, state.ErrInvalidArgument):
		problem(w, http.StatusBadRequest, api.CodeValidation, evaluationScheduleInvalidDetail)
	default:
		problem(w, http.StatusServiceUnavailable, "outbound_ai_unavailable", "AI evaluation schedules are unavailable")
	}
}

func evaluationScheduleResponse(s state.OutboundAIEvaluationSchedule) api.OutboundAIEvaluationSchedule {
	out := api.OutboundAIEvaluationSchedule{RouteID: s.RouteID, Target: s.Position, JudgeIntegrationID: s.JudgeIntegrationID,
		JudgeModel: s.JudgeModel, SampleSize: s.SampleSize, MaxLossRate: s.MaxLossRate, EveryHours: s.EveryHours,
		PausedReason: optionalString(s.PausedReason), SkipReason: optionalString(s.SkipReason),
		LastEvaluationID: optionalString(s.LastEvaluationID), CreatedAt: s.CreatedAt.UTC(), UpdatedAt: s.UpdatedAt.UTC()}
	if s.LastRunAt != nil {
		last := s.LastRunAt.UTC()
		out.LastRunAt = &last
	}
	if s.PausedReason == "" {
		next := s.NextRunAt.UTC().Truncate(time.Second)
		out.NextRunAt = &next
	}
	return out
}
