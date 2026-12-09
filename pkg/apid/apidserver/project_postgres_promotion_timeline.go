package apidserver

import (
	"context"
	"errors"
	"net/http"
	"net/url"
	"time"

	"github.com/google/uuid"
	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/managedpostgres"
	"github.com/onebox-faas/faas/pkg/state"
)

func (s *server) getPostgresPromotionTimeline(w http.ResponseWriter, r *http.Request, acct state.Account) {
	if !s.canReadPostgresPromotionCapture(r) {
		api.WriteProblem(w, api.NewProblem(http.StatusForbidden, api.CodeForbidden, "Account-wide PostgreSQL access required",
			"the promotion timeline uses database-wide comparison and activity records"))
		return
	}
	id, err := uuid.Parse(r.PathValue("promotion"))
	if err != nil || id == uuid.Nil {
		api.WriteProblem(w, api.ErrValidation("provide an exact promotion UUID"))
		return
	}
	query, err := url.ParseQuery(r.URL.RawQuery)
	if err != nil {
		api.WriteProblem(w, api.ErrValidation("invalid PostgreSQL timeline query parameters"))
		return
	}
	var byBinding, saved bool
	for _, option := range []struct {
		name string
		set  *bool
	}{{"by_binding", &byBinding}, {"saved", &saved}} {
		if raw, present := query[option.name]; present {
			if len(raw) != 1 || (raw[0] != "true" && raw[0] != "false") {
				api.WriteProblem(w, api.ErrValidation(option.name+" must be true or false"))
				return
			}
			*option.set = raw[0] == "true"
		}
	}
	reader, ok := s.store.(state.PostgresPromotionTimelineReader)
	if !ok {
		api.WriteProblem(w, api.ErrCapacity("PostgreSQL promotion timeline is unavailable"))
		return
	}
	ctx, env, ok := s.loadPostgresPromotionCaptureEnvironment(w, r, acct)
	if !ok {
		return
	}
	ctx, cancel := context.WithTimeout(ctx, 5*time.Second)
	defer cancel()
	read := reader.PostgresPromotionTimeline
	if saved {
		read = reader.PostgresPromotionSavedTimeline
	}
	report, err := read(ctx, env, managedpostgres.Organization(ctx), id.String(), byBinding, time.Now().UTC())
	if errors.Is(err, state.ErrNotFound) {
		api.WriteProblem(w, api.NewProblem(http.StatusNotFound, api.CodeNotFound, "Environment promotion not found", "no promotion exists with that id in the destination environment"))
		return
	}
	if err != nil {
		api.WriteProblem(w, api.ErrCapacity("could not read the PostgreSQL promotion timeline"))
		return
	}
	w.Header().Set("Cache-Control", "no-store")
	writeJSON(w, http.StatusOK, report)
}
