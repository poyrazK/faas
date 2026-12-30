package agentsearch

import (
	"encoding/json"
	"errors"
)

// ReplaceIntegrations rewrites the integration of every binding of a web
// policy. gregale.yaml names integrations and a stored version has their IDs
// (ADR-20261223120000 §1), so the policy may hold either; Parse accepts only
// IDs.
func ReplaceIntegrations(raw json.RawMessage, replace func(integration string) (string, error)) (json.RawMessage, error) {
	var web Web
	if err := json.Unmarshal(raw, &web); err != nil || web.Search == nil {
		return nil, errors.New("web must contain a search policy")
	}
	bindings := []*Binding{&web.Search.Binding}
	if web.Search.Fallback != nil {
		bindings = append(bindings, web.Search.Fallback)
	}
	for _, b := range bindings {
		integration, err := replace(b.IntegrationID)
		if err != nil {
			return nil, err
		}
		b.IntegrationID = integration
	}
	return json.Marshal(web)
}
