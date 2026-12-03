package apidserver

import (
	"net/http"

	"github.com/google/uuid"
	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/state"
)

type cacheRefreshSaveCheckRequest struct {
	Path          string `json:"path"`
	ConfirmUpdate *struct {
		CheckID                string  `json:"check_id"`
		ExpectedContentVersion *string `json:"expected_content_version"`
	} `json:"confirm_update,omitempty"`
}

type cacheRefreshSaveCheckResult struct {
	Check                api.CacheSavedCheck `json:"check"`
	ConfirmationRequired bool                `json:"confirmation_required"`
}

func (s *server) saveCacheRefreshCheck(w http.ResponseWriter, r *http.Request, acct state.Account) {
	app, publish, ok := s.loadConfirmedCacheRefreshReceipt(w, r, acct)
	if !ok {
		return
	}
	var request cacheRefreshSaveCheckRequest
	if err := decodeJSONSized(r, &request, 8<<10); err != nil || request.Path == "" {
		api.WriteProblem(w, cacheCheckValidation("select one route from this receipt"))
		return
	}
	var confirmation *state.CacheSavedCheckVersionConfirmation
	if update := request.ConfirmUpdate; update != nil {
		id, err := uuid.Parse(update.CheckID)
		if err != nil || update.ExpectedContentVersion == nil ||
			(*update.ExpectedContentVersion != "" && !api.ValidCacheRefreshReleaseID(*update.ExpectedContentVersion)) {
			api.WriteProblem(w, cacheCheckValidation("confirm the existing check ID and its current expected version"))
			return
		}
		confirmation = &state.CacheSavedCheckVersionConfirmation{CheckID: id.String(), ExpectedContentVersion: *update.ExpectedContentVersion}
	}
	ctx := r.Context()
	input, problem := s.validateCacheRefreshReceiptPath(ctx, app, publish, request.Path)
	if problem != nil {
		api.WriteProblem(w, problem)
		return
	}
	store, ok := s.store.(state.CacheSavedCheckStore)
	if !ok {
		api.WriteProblem(w, api.ErrCapacity("saved cache checks"))
		return
	}
	check, err := store.SaveCacheSavedCheckWithVersion(ctx, app.ID, api.CacheSavedCheckRequest{
		RuleID: input.RuleID, Inspection: input.CacheInspectRequest,
	}, publish.ExpectedReleaseID, confirmation)
	if err != nil {
		s.writeCacheSavedCheckError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, cacheRefreshSaveCheckResult{
		Check: check, ConfirmationRequired: check.ExpectedContentVersion != publish.ExpectedReleaseID,
	})
}
