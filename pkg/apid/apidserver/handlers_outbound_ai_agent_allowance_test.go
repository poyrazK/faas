package apidserver_test

// adr: 20261223163000 — slice 3: Free may set up one Claude integration for an
// agent, and the rest of the AI gateway stays a paid feature.

import (
	"encoding/json"
	"net/http"
	"testing"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/apid/apidserver"
	"github.com/onebox-faas/faas/pkg/platformflags"
)

func claudeIntegration(name string) api.CreateOutboundIntegrationRequest {
	return api.CreateOutboundIntegrationRequest{
		Name: name, Origin: "https://api.anthropic.com", AllowedMethods: []string{"POST"}, AllowedPathPrefixes: []string{"/v1/messages"},
		AIProvider: api.OutboundAIProviderAnthropic,
	}
}

func TestAIAgentAllowanceOnFree(t *testing.T) {
	e := apidserver.Setup(t, api.PlanFree)
	(*e.S()).EnablePlatformFlagForAll(platformflags.AIGateway)
	const catalog = "/v1/outbound/ai-price-catalog?provider=anthropic"
	gated := func(method, path string, body any) {
		t.Helper()
		apidserver.AssertProblem(t, e.Do(t, method, path, body, nil), http.StatusPaymentRequired, api.CodePlanFeatureGated)
	}
	// With the switch off, nothing changes for Free.
	gated(http.MethodGet, catalog, nil)
	gated(http.MethodPost, "/v1/outbound/integrations", claudeIntegration("agent"))

	(*e.S()).EnablePlatformFlagForAll(platformflags.AIGatewayFreeAgents)
	if got := e.Do(t, http.MethodGet, catalog, nil, nil); got.Code != http.StatusOK {
		t.Fatalf("price catalog = %d %s", got.Code, got.Body.String())
	}
	openAI := claudeIntegration("agent")
	openAI.Origin, openAI.AIProvider = "https://api.openai.com", api.OutboundAIProviderOpenAI
	gated(http.MethodPost, "/v1/outbound/integrations", openAI)
	proxy := claudeIntegration("agent")
	proxy.Origin = "https://claude.example.com"
	gated(http.MethodPost, "/v1/outbound/integrations", proxy)

	created := e.Do(t, http.MethodPost, "/v1/outbound/integrations", claudeIntegration("agent"), nil)
	var offer api.OutboundIntegrationOffer
	if created.Code != http.StatusCreated || json.Unmarshal(created.Body.Bytes(), &offer) != nil {
		t.Fatalf("create = %d %s", created.Code, created.Body.String())
	}
	apidserver.AssertProblem(t, e.Do(t, http.MethodPost, "/v1/outbound/integrations", claudeIntegration("agent-2"), nil),
		http.StatusTooManyRequests, "outbound_integration_limit")

	path := "/v1/outbound/integrations/" + offer.ID
	cost, tokens := int64(500_000), int64(200_000)
	policy := api.PutOutboundAIPolicyRequest{AIProvider: api.OutboundAIProviderAnthropic, RequestLogEnabled: true,
		DailyCostLimitMillicents: &cost, UserDailyTokenLimit: &tokens}
	if got := e.Do(t, http.MethodPut, path+"/ai", policy, nil); got.Code != http.StatusNoContent {
		t.Fatalf("caps and request log = %d %s", got.Code, got.Body.String())
	}
	content := policy
	content.RequestLogContent = true
	gated(http.MethodPut, path+"/ai", content)
	export := policy
	export.LogExport = true
	gated(http.MethodPut, path+"/ai", export)
	other := policy
	other.AIProvider = api.OutboundAIProviderOpenAI
	gated(http.MethodPut, path+"/ai", other)
	// An ordinary integration cannot become the second AI one.
	ordinary := claudeIntegration("ordinary")
	ordinary.AIProvider = ""
	created = e.Do(t, http.MethodPost, "/v1/outbound/integrations", ordinary, nil)
	var second api.OutboundIntegrationOffer
	if created.Code != http.StatusCreated || json.Unmarshal(created.Body.Bytes(), &second) != nil {
		t.Fatalf("create ordinary = %d %s", created.Code, created.Body.String())
	}
	apidserver.AssertProblem(t, e.Do(t, http.MethodPut, "/v1/outbound/integrations/"+second.ID+"/ai", policy, nil),
		http.StatusTooManyRequests, "outbound_integration_limit")
	// A moderation check is a model call of its own: it can be turned off here
	// after moving down from a paid plan, but not on.
	if got := e.Do(t, http.MethodPut, path+"/ai-content-policy", api.OutboundAIContentPolicy{Email: "redact"}.Normalized(), nil); got.Code != http.StatusNoContent {
		t.Fatalf("content policy without moderation = %d %s", got.Code, got.Body.String())
	}
	gated(http.MethodPut, path+"/ai-content-policy", api.OutboundAIContentPolicy{Moderation: api.OutboundAIModeration{
		Action: "block", Kind: api.OutboundAIModerationKindOpenAI, IntegrationID: offer.ID, Categories: []string{"hate"}, OnError: "block"}}.Normalized())
	for _, read := range []string{"/ai-usage", "/ai-usage/users", "/ai-usage/tags", "/ai-traces", "/ai-alerts"} {
		if got := e.Do(t, http.MethodGet, path+read, nil, nil); got.Code == http.StatusPaymentRequired || got.Code == http.StatusForbidden {
			t.Errorf("GET %s = %d %s", read, got.Code, got.Body.String())
		}
	}
	// The rest of the gateway is still a paid feature.
	gated(http.MethodGet, "/v1/outbound/ai-routes", nil)
	gated(http.MethodGet, "/v1/outbound/ai-prompts", nil)
}
