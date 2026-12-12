package dataapievents_test

import (
	"testing"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/apid/dataapievents"
	"github.com/onebox-faas/faas/pkg/state"
)

func TestUpdatedDataChange(t *testing.T) {
	rules := &api.AppWebhookDataChange{Rules: []api.AppWebhookDataChangeRule{{Table: "api.orders"}}}
	stored := state.AppWebhook{EventFilter: []string{api.DataAPIChangeWebhookEvent}, DataChange: rules}
	other := []string{"deploy.succeeded"}
	both := []string{api.DataAPIChangeWebhookEvent}
	cases := []struct {
		name      string
		existing  state.AppWebhook
		req       api.UpdateAppWebhookRequest
		wantProb  bool
		wantClear bool
	}{
		{name: "an unrelated change keeps the rules", existing: stored},
		{name: "a filter without the event clears them", existing: stored, req: api.UpdateAppWebhookRequest{EventFilter: &other}, wantClear: true},
		{name: "adding the event needs rules", existing: state.AppWebhook{EventFilter: other}, req: api.UpdateAppWebhookRequest{EventFilter: &both}, wantProb: true},
		{name: "rules without the event are refused", existing: state.AppWebhook{EventFilter: other}, req: api.UpdateAppWebhookRequest{DataChange: rules}, wantProb: true},
		{name: "event and rules together", existing: state.AppWebhook{EventFilter: other}, req: api.UpdateAppWebhookRequest{EventFilter: &both, DataChange: rules}},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			var params state.UpdateAppWebhookParams
			prob := dataapievents.UpdatedDataChange(tc.existing, tc.req, &params)
			if (prob != nil) != tc.wantProb {
				t.Fatalf("problem = %v, want problem %v", prob, tc.wantProb)
			}
			if !tc.wantProb && params.ClearDataChange != tc.wantClear {
				t.Fatalf("ClearDataChange = %v, want %v", params.ClearDataChange, tc.wantClear)
			}
		})
	}
}
