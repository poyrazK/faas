package dataapievents

import (
	"slices"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/state"
)

// DataChangeProblem checks that data_change rules come with the
// data_api.change event and the event with rules (ADR-20261129210000).
func DataChangeProblem(filter []string, dataChange *api.AppWebhookDataChange) *api.Problem {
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

// UpdatedDataChange resolves a PATCH's rules against the stored webhook:
// data_change replaces them, and an event filter without data_api.change
// clears them. It sets params' data_change fields.
func UpdatedDataChange(existing state.AppWebhook, req api.UpdateAppWebhookRequest, params *state.UpdateAppWebhookParams) *api.Problem {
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
	if prob := DataChangeProblem(filter, dataChange); prob != nil {
		return prob
	}
	params.DataChange = req.DataChange
	params.ClearDataChange = dataChange == nil && existing.DataChange != nil
	return nil
}
