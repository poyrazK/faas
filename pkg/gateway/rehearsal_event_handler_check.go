package gateway

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"strings"
	"time"

	"github.com/google/uuid"
	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/state"
)

type releaseEventHandlerAcknowledgmentStore interface {
	AppByID(context.Context, string) (state.App, error)
	ReleaseEventHandlerFixtureAcknowledgment(context.Context, string, string, string, string, string, string, json.RawMessage) (api.EventAcknowledgmentStatus, error)
}

func releaseEventHandlerAcknowledgmentRoute(slug, path string) (rehearsalPlatformRoute, bool) {
	id, rest, _ := strings.Cut(path, "/acknowledgment/")
	if uuid.Validate(id) != nil || rest != "complete" && rest != "renew" {
		return nil, false
	}
	return func(w http.ResponseWriter, r *http.Request, call rehearsalPlatformCall) {
		serveReleaseEventHandlerAcknowledgment(w, r, call, slug, id, rest)
	}, true
}

func serveReleaseEventHandlerAcknowledgment(w http.ResponseWriter, r *http.Request, call rehearsalPlatformCall, slug, id, action string) {
	store, ok := call.store.(releaseEventHandlerAcknowledgmentStore)
	if !ok {
		api.WriteProblem(w, api.ErrCapacity("event handler check acknowledgments are unavailable"))
		return
	}
	const limit = api.EventAcknowledgmentResultMaxBytes + 4096
	var req api.EventAcknowledgmentRequest
	if r.Body == nil {
		api.WriteProblem(w, api.ErrValidation("invalid acknowledgment body"))
		return
	}
	controller := http.NewResponseController(w)
	_ = controller.SetReadDeadline(time.Now().Add(5 * time.Second))
	body, err := io.ReadAll(io.LimitReader(r.Body, limit+1))
	_ = controller.SetReadDeadline(time.Time{})
	if err != nil || len(body) > limit {
		api.WriteProblem(w, api.ErrValidation("invalid acknowledgment body"))
		return
	}
	if problem := decodeRehearsalStrictJSON(body, &req); problem != nil {
		api.WriteProblem(w, problem)
		return
	}
	if action == "renew" && len(req.Result) > 0 {
		api.WriteProblem(w, api.ErrValidation("renewal only accepts an acknowledgment token"))
		return
	}
	if slug == "self" {
		app, err := store.AppByID(r.Context(), call.caller)
		if err != nil {
			api.WriteProblem(w, api.ErrCapacity("could not resolve the contained caller"))
			return
		}
		slug = app.Slug
	}
	out, err := store.ReleaseEventHandlerFixtureAcknowledgment(r.Context(), call.caller, call.policy.RunID, slug, id, req.Token, action, req.Result)
	switch {
	case errors.Is(err, state.ErrNotFound):
		api.WriteProblem(w, api.NewProblem(http.StatusNotFound, api.CodeNotFound, "No such fixture delivery", "The delivery is unavailable in this contained run."))
	case errors.Is(err, state.ErrEventAcknowledgmentStale):
		api.WriteProblem(w, api.NewProblem(http.StatusConflict, "event_acknowledgment_stale", "Stale acknowledgment", err.Error()))
	case errors.Is(err, state.ErrInvalidArgument):
		api.WriteProblem(w, api.ErrValidation("invalid acknowledgment token or result"))
	case err != nil:
		api.WriteProblem(w, api.ErrCapacity("event handler check acknowledgment failed"))
	default:
		writeRehearsalCaptured(w, http.StatusOK, out)
	}
}
