package outboundai

import (
	"context"
	"errors"
	"net/http"

	"github.com/onebox-faas/faas/pkg/agentcheck"
	"github.com/onebox-faas/faas/pkg/aitasks"
	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/apid/httpkit"
	"github.com/onebox-faas/faas/pkg/state"
)

type TaskStore interface {
	Create(context.Context, string, string, aitasks.Config) (aitasks.Study, error)
	List(context.Context, string, string) ([]aitasks.Study, error)
	Start(context.Context, string, string, string, string) (aitasks.Assignment, error)
	ReportOutcome(context.Context, string, string, string, string, aitasks.Outcome) error
	Results(context.Context, string, string, string) (aitasks.Report, error)
}

func (s *Service) tasksEnabled(a state.Account) bool {
	return s.Tasks != nil && s.TasksEnabled != nil && s.TasksEnabled(a)
}
func (s *Service) taskApp(w http.ResponseWriter, r *http.Request, a state.Account) (state.App, bool) {
	w.Header().Set("Cache-Control", "no-store")
	if !s.tasksEnabled(a) {
		httpkit.NotFound(w, "Not found")
		return state.App{}, false
	}
	return s.Host.LoadApp(w, r, a, r.PathValue("slug"))
}
func writeTask(w http.ResponseWriter, status int, body any, err error) {
	if err != nil {
		// Nothing ran, and what refused it (a parked app, an active canary)
		// can clear: a retry with the same key is evaluated again.
		httpkit.SkipIdempotentReplay(w)
	}
	var refusal *aitasks.Refusal
	switch {
	case err == nil:
		if status == http.StatusNoContent {
			w.WriteHeader(status)
			return
		}
		httpkit.WriteJSON(w, status, body)
	case errors.Is(err, aitasks.ErrInvalid):
		problem(w, 400, api.CodeValidation, "Check the IDs, app bindings, route formats, thresholds and outcome fields.")
	case errors.Is(err, agentcheck.ErrReceipt), errors.Is(err, agentcheck.ErrExpired), errors.Is(err, agentcheck.ErrSuite), errors.Is(err, agentcheck.ErrBuild),
		errors.Is(err, agentcheck.ErrPrompt), errors.Is(err, agentcheck.ErrRoutes), errors.Is(err, agentcheck.ErrScope):
		problem(w, 409, api.CodeConflict, err.Error())
	case errors.As(err, &refusal):
		p := api.NewProblem(http.StatusConflict, api.CodeConflict, http.StatusText(http.StatusConflict), refusal.Reason)
		if refusal.Limit > 0 {
			p = p.WithLimit(int64(refusal.Limit), int64(refusal.Observed))
		}
		api.WriteProblem(w, p)
	case errors.Is(err, aitasks.ErrConflict):
		problem(w, 409, api.CodeConflict, "A study limit or route revision changed, or this task or event has already been used.")
	case errors.Is(err, aitasks.ErrNotFound):
		httpkit.NotFound(w, "Study or task")
	default:
		problem(w, 503, "outbound_ai_tasks_unavailable", "AI task reporting is unavailable.")
	}
}

func (s *Service) TaskStudies(w http.ResponseWriter, r *http.Request, a state.Account) {
	app, ok := s.taskApp(w, r, a)
	if !ok {
		return
	}
	if r.Method == http.MethodGet {
		studies, err := s.Tasks.List(r.Context(), a.ID, app.ID)
		writeTask(w, 200, map[string]any{"items": studies}, err)
		return
	}
	var cfg aitasks.Config
	if httpkit.DecodeJSONSized(r, &cfg, 2048) != nil || !cfg.Valid() {
		writeTask(w, 0, nil, aitasks.ErrInvalid)
		return
	}
	study, err := s.Tasks.Create(r.Context(), a.ID, app.ID, cfg)
	writeTask(w, 201, study, err)
}

func (s *Service) StartTask(w http.ResponseWriter, r *http.Request, a state.Account) {
	app, ok := s.taskApp(w, r, a)
	if !ok {
		return
	}
	assignment, err := s.Tasks.Start(r.Context(), a.ID, app.ID, r.PathValue("study"), r.PathValue("task"))
	writeTask(w, 200, assignment, err)
}

func (s *Service) TaskOutcome(w http.ResponseWriter, r *http.Request, a state.Account) {
	app, ok := s.taskApp(w, r, a)
	if !ok {
		return
	}
	var o aitasks.Outcome
	if httpkit.DecodeJSONSized(r, &o, 1024) != nil || !o.Valid() {
		writeTask(w, 0, nil, aitasks.ErrInvalid)
		return
	}
	err := s.Tasks.ReportOutcome(r.Context(), a.ID, app.ID, r.PathValue("study"), r.PathValue("task"), o)
	writeTask(w, 204, nil, err)
}

func (s *Service) TaskReport(w http.ResponseWriter, r *http.Request, a state.Account) {
	app, ok := s.taskApp(w, r, a)
	if !ok {
		return
	}
	report, err := s.Tasks.Results(r.Context(), a.ID, app.ID, r.PathValue("study"))
	writeTask(w, 200, report, err)
}
