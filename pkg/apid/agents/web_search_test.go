package agents_test

import (
	"encoding/json"
	"net/http"
	"testing"

	"github.com/onebox-faas/faas/pkg/agentsearch"
	"github.com/onebox-faas/faas/pkg/api"
)

func TestAgentWebSearchPolicy(t *testing.T) {
	const web = `{"search":{"provider":"brave","integration_id":"11111111-1111-1111-1111-111111111111"}}`
	for _, tc := range []struct {
		name, mode, config string
		flag, accepted     bool
	}{
		{"dark", "allow", web, false, false}, {"dark without config", "allow", "null", false, false},
		{"no binding", "allow", "{}", true, false}, {"deny with binding", "deny", web, true, false},
		{"opted in", "allow", web, true, true}, {"approval", "approve", web, true, true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			store := &fakeStore{}
			h := newHandler(store)
			h.WebSearchEnabled = tc.flag
			body := `{"name":"t","harness":{"preset":"codex"},"prompt_template":"p","capability_policy":{"tools":[{"name":"web_search","mode":"` + tc.mode + `"}],"web":` + tc.config + `}}`
			rec := serve(h.CreateAgent, api.PlanPro, http.MethodPost, "/v1/agents", body, nil)
			if !tc.accepted {
				if rec.Code != 400 || store.spec.CapabilityPolicy != nil {
					t.Fatal(rec.Code, rec.Body)
				}
				return
			}
			if rec.Code != 201 || !store.spec.CapabilityPolicy.Lists(api.AgentCapabilityWebSearch) {
				t.Fatal(rec.Code, rec.Body)
			}
			var parsed agentsearch.Web
			if json.Unmarshal(store.spec.CapabilityPolicy.Web, &parsed) != nil || parsed.Search == nil || parsed.Search.Provider != "brave" {
				t.Fatal("binding lost")
			}
		})
	}
}
