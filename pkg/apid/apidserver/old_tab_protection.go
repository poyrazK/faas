package apidserver

import (
	"fmt"
	"net/http"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/state"
)

// oldTabProtectionProblem refuses an update that would leave old tab
// protection on without room for the old release beside the new one. An
// unrelated update of an app that lost the room with its plan goes through.
func oldTabProtectionProblem(app state.App, req *api.UpdateAppRequest) *api.Problem {
	on, concurrency := app.Manifest.OldTabProtection, app.MaxConcurrency
	if req.OldTabProtection != nil {
		on = *req.OldTabProtection
	}
	if req.MaxConcurrency != nil {
		concurrency = *req.MaxConcurrency
	}
	if !on || req.OldTabProtection == nil && req.MaxConcurrency == nil {
		return nil
	}
	if concurrency >= api.OldTabMinConcurrency {
		return nil
	}
	return api.NewProblem(http.StatusUnprocessableEntity, api.CodeValidation, "Old tab protection needs a second instance",
		fmt.Sprintf("the old release runs beside the new one, so the app needs max_concurrency %d or more; it is %d", api.OldTabMinConcurrency, concurrency)).
		WithHint(fmt.Sprintf("Use `gregale app update %s --max-concurrency %d`, or turn old tab protection off. Free apps run one instance at a time.", app.Slug, api.OldTabMinConcurrency))
}
