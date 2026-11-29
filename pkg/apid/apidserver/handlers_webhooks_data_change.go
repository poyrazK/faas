package apidserver

import (
	"slices"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/state"
)

// appWebhookDataChangeProblem checks that data_change rules come with the
// data_api.change event and the event with rules (ADR-20261129210000).
func appWebhookDataChangeProblem(filter []string, dataChange *api.AppWebhookDataChange) *api.Problem {
	if slices.Contains(filter, api.DataAPIChangeWebhookEvent) != (dataChange != nil) {
		return api.ErrAppWebhookInvalid(api.ErrAppWebhookDataChangeCoupling.Error())
	}
	if dataChange != nil {
		if err := dataChange.Validate(); err != nil {
			return api.ErrAppWebhookInvalid(err.Error())
		}
	}
	return nil
}

// updatedAppWebhookDataChange resolves a PATCH's rules against the stored
// webhook: data_change replaces them, and an event filter without
// data_api.change clears them.
func updatedAppWebhookDataChange(existing state.AppWebhook, req api.UpdateAppWebhookRequest, params *state.UpdateAppWebhookParams) *api.Problem {
	filter, dataChange := existing.EventFilter, existing.DataChange
	if req.EventFilter != nil {
		filter = *req.EventFilter
		if !slices.Contains(filter, api.DataAPIChangeWebhookEvent) {
			dataChange = nil
		}
	}
	if req.DataChange != nil {
		dataChange = req.DataChange
	}
	if prob := appWebhookDataChangeProblem(filter, dataChange); prob != nil {
		return prob
	}
	params.DataChange = req.DataChange
	params.ClearDataChange = dataChange == nil && existing.DataChange != nil
	return nil
}
