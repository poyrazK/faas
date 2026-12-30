// adr: 20261223120000
package agents

import (
	"encoding/json"
	"fmt"

	"github.com/onebox-faas/faas/pkg/agentsearch"
	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/gregalemanifest"
)

// The API's checks of a policy want integration IDs, and a file has names.
// The checks run on these, and namePolicy then puts the names in.
const (
	searchPlaceholder   = "00000000-0000-4000-8000-000000000001"
	fallbackPlaceholder = "00000000-0000-4000-8000-000000000002"
)

// declaredPolicy is the capability policy of the file. It is always
// explicit, so an agent never gains a tool its file does not name.
func declaredPolicy(a *gregalemanifest.AgentConfig) *api.AgentCapabilityPolicy {
	policy := a.ToolPolicy()
	if s := a.WebSearch; s != nil {
		search := agentsearch.Policy{Binding: agentsearch.Binding{Provider: s.Provider, IntegrationID: searchPlaceholder, Anonymous: s.Anonymous},
			MaxResults: s.MaxResults, AllowDomains: s.AllowDomains, DenyDomains: s.DenyDomains}
		if f := s.Fallback; f != nil {
			search.Fallback = &agentsearch.Binding{Provider: f.Provider, IntegrationID: fallbackPlaceholder, Anonymous: f.Anonymous}
		}
		policy.Web, _ = json.Marshal(agentsearch.Web{Search: &search})
	}
	return policy
}

// namePolicy replaces the placeholders of a checked policy with the names of
// the file; the store resolves them.
func namePolicy(policy *api.AgentCapabilityPolicy, a *gregalemanifest.AgentConfig) error {
	for i := range policy.Connections() {
		policy.Data.Connections[i].Integration = a.Connections[i].Integration
	}
	if policy == nil || len(policy.Web) == 0 {
		return nil
	}
	names := map[string]string{searchPlaceholder: a.WebSearch.Integration}
	if a.WebSearch.Fallback != nil {
		names[fallbackPlaceholder] = a.WebSearch.Fallback.Integration
	}
	web, err := agentsearch.ReplaceIntegrations(policy.Web, func(id string) (string, error) { return names[id], nil })
	if err != nil {
		return fmt.Errorf("web_search: %w", err)
	}
	policy.Web = web
	return nil
}
