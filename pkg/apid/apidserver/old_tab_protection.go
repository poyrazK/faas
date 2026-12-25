package apidserver

import (
	"fmt"
	"net/http"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/state"
)

const oldTabProtectionCapability = "old-tab-protection"

// oldTabProtectionProblem refuses turning old tab protection on
// (ADR-20261225160000) where the preview is off, or on an app that can run
// only one instance: an old release answers beside the new one.
func (s *server) oldTabProtectionProblem(acct state.Account, app state.App, req *api.UpdateAppRequest) *api.Problem {
	if req.OldTabProtection == nil || !*req.OldTabProtection {
		return nil
	}
	if !s.capabilityEnabledFor(oldTabProtectionCapability, acct, app) {
		return api.ErrValidation("old tab protection is a preview and is not turned on for this account")
	}
	concurrency := app.MaxConcurrency
	if req.MaxConcurrency != nil {
		concurrency = *req.MaxConcurrency
	}
	if concurrency < api.OldTabMinConcurrency {
		return api.NewProblem(http.StatusUnprocessableEntity, api.CodeValidation, "Old tab protection needs a second instance",
			fmt.Sprintf("the old release runs beside the new one, so the app needs max_concurrency %d or more; it is %d", api.OldTabMinConcurrency, concurrency)).
			WithHint(fmt.Sprintf("Run `gregale app %s --max-concurrency %d --old-tab-protection`. Free apps run one instance at a time.", app.Slug, api.OldTabMinConcurrency))
	}
	return nil
}
