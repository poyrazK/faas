package apidserver

import (
	"net/http"
	"strconv"
	"strings"

	"github.com/google/uuid"
	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/cursor"
	"github.com/onebox-faas/faas/pkg/state"
)

func (s *server) listReleaseDiffActivations(w http.ResponseWriter, r *http.Request, acct state.Account) {
	target, app, ok := s.loadCanaryDeployment(w, r, acct)
	if !ok {
		return
	}
	limit := api.ReleaseDiffActivationPageDefault
	if raw := strings.TrimSpace(r.URL.Query().Get("limit")); raw != "" {
		value, err := strconv.Atoi(raw)
		if err != nil || value < 1 || value > api.ReleaseDiffActivationPageMax {
			api.WriteProblem(w, api.ErrValidation("limit must be between 1 and "+strconv.Itoa(api.ReleaseDiffActivationPageMax)))
			return
		}
		limit = value
	}
	before, err := cursor.Decode(strings.TrimSpace(r.URL.Query().Get("after")))
	if err == nil && !before.IsZero() {
		var id uuid.UUID
		id, err = uuid.Parse(before.ID)
		if err == nil {
			before.ID = id.String()
		}
	}
	if err != nil {
		api.WriteProblem(w, api.ErrValidation("after must be an activation history cursor"))
		return
	}
	page := api.ReleaseDiffActivationPage{
		Target: api.ReleaseDiffActivationSide{DeploymentID: target.ID, Revision: target.Revision},
		Items:  []api.ReleaseDiffActivationItem{},
	}
	if app.ProjectID != "" {
		history, ok := s.store.(state.DeploymentProjectActivationHistoryStore)
		if !ok {
			api.WriteProblem(w, api.ErrCapacity("project activation history is unavailable"))
			return
		}
		rows, err := history.ListDeploymentProjectActivations(r.Context(), app.AccountID, app.ID, target.ID, before, limit+1)
		if err != nil {
			logCustomerFailure(s.log, "list project activation history", err)
			api.WriteProblem(w, api.ErrCapacity("could not read project activation history"))
			return
		}
		if len(rows) > limit {
			tail := rows[limit-1]
			page.NextAfter = cursor.Encode(cursor.Key{CreatedAt: tail.RecordedAt, ID: tail.Activation.ID})
			rows = rows[:limit]
		}
		page.Items = append(page.Items, rows...)
	}
	writeJSON(w, http.StatusOK, page)
}
