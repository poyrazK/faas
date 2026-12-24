package apidserver

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/state"
)

// prepareSourceRefRealtimeTrigger readies a realtime trigger a source
// deployment creates: it resolves an endpoint named by slug, as the CLI does,
// and runs the checks every realtime trigger gets. It returns nil for every
// other kind. A source deployment creates no realtime endpoints
// (ADR-20261019102657), so a trigger whose endpoint is missing is refused
// rather than left without a consumer.
func (s *server) prepareSourceRefRealtimeTrigger(ctx context.Context, acct state.Account, app state.App, req *api.CreateTriggerRequest) (*api.RealtimeTriggerConfig, *api.Problem) {
	if req.Kind != api.TriggerKindRealtime {
		return nil, nil
	}
	var config map[string]any
	if err := json.Unmarshal(req.Config, &config); err != nil {
		return nil, sourceRefRealtimeProblem(req.Slug, "its config is not an object")
	}
	if slug, ok := config["endpoint"].(string); ok {
		endpoints, ok := s.store.(state.ManagedRealtimeEndpointStore)
		if !ok {
			return nil, api.ErrCapacity("realtime endpoints unavailable")
		}
		list, err := endpoints.ListManagedRealtimeEndpointsForApp(ctx, app.ID)
		if err != nil {
			return nil, api.ErrCapacity("could not list realtime endpoints")
		}
		id := ""
		for _, e := range list {
			if e.Slug == slug {
				id = e.ID
			}
		}
		if id == "" {
			return nil, sourceRefRealtimeProblem(req.Slug, fmt.Sprintf("app %s has no realtime endpoint %q yet. Run `gregale deploy` from the source once: "+
				"it creates the endpoints and consumer groups gregale.yaml declares, which a source deployment does not", app.Slug, slug))
		}
		delete(config, "endpoint")
		config["endpoint_id"] = id
		req.Config = marshalConfig(config)
	}
	return s.prepareRealtimeTrigger(ctx, acct, req)
}

func sourceRefRealtimeProblem(slug, detail string) *api.Problem {
	return api.NewProblem(http.StatusUnprocessableEntity, "trigger_invalid_config", "Invalid realtime trigger",
		fmt.Sprintf("realtime trigger %q: %s", slug, detail))
}
