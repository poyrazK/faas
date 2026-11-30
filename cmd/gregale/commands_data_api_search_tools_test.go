// adr: 20261130140000 — data-api search test compares rankings for one query
// and search costs sums embedding usage per table.
package main_test

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/onebox-faas/faas/cmd/gregale"
	"github.com/onebox-faas/faas/pkg/api"
)

func newSearchToolsClient(t *testing.T, mcp bool, answers map[string]api.DataAPIMCPResponse, requests *[]api.DataAPIMCPRequest) *api.Client {
	t.Helper()
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/v1/apps/shop-data/data-api/mcp":
			_ = json.NewEncoder(w).Encode(api.DataAPIMCPSettingsResponse{App: "shop-data", Enabled: mcp, Subject: "alice"})
		case "/v1/apps/shop-data/data-api/mcp/read":
			var req api.DataAPIMCPRequest
			_ = json.NewDecoder(r.Body).Decode(&req)
			*requests = append(*requests, req)
			answer, ok := answers[req.Function]
			if !ok {
				answer = api.DataAPIMCPResponse{Status: 404, Body: json.RawMessage(`{"code":"PGRST202","message":"Could not find the function"}`)}
			}
			_ = json.NewEncoder(w).Encode(answer)
		default:
			http.NotFound(w, r)
		}
	}))
	t.Cleanup(server.Close)
	return api.NewClient(server.URL, "test-token")
}

func TestDataAPISearchTestComparesRankings(t *testing.T) {
	var requests []api.DataAPIMCPRequest
	client := newSearchToolsClient(t, true, map[string]api.DataAPIMCPResponse{
		"search_docs":        {Status: 200, Body: json.RawMessage(`[{"id":1,"title":"Refund policy","embedding":[0.1,0.2],"search_text":"'refund':1A"}]`)},
		"match_docs":         {Status: 200, Body: json.RawMessage(`[]`)},
		"hybrid_search_docs": {Status: 503, Body: json.RawMessage(`{"code":"data_api_embeddings_unreachable","message":"the AI gateway did not answer"}`)},
	}, &requests)
	receipt, err := main.DataAPISearchTest(context.Background(), client, "shop-data", "api", "docs", "refund policy", 5)
	if err != nil || len(receipt.Rankings) != 3 || len(requests) != 3 {
		t.Fatalf("%+v %v", receipt, err)
	}
	if req := requests[0]; req.Operation != api.DataAPIMCPReadRPC || req.Schema != "api" || req.Query != "match_count=5&query=refund+policy" {
		t.Fatalf("request %+v", req)
	}
	text := main.DataAPISearchTestText(receipt, nil)
	for _, want := range []string{`Search api.docs for "refund policy" as alice`, "keyword (search_docs)", "1. id=1  title=Refund policy",
		"no matches the caller can see", "failed: data_api_embeddings_unreachable: the AI gateway did not answer"} {
		if !strings.Contains(text, want) {
			t.Fatalf("text %q lacks %q", text, want)
		}
	}
	if strings.Contains(text, "0.1") || strings.Contains(text, "'refund'") {
		t.Fatalf("vectors or tsvectors were printed: %q", text)
	}
	if shown := main.DataAPISearchTestText(receipt, []string{"title"}); !strings.Contains(shown, "1. title=Refund policy\n") {
		t.Fatalf("--show: %q", shown)
	}
}

func TestDataAPISearchTestNeedsMCPAndExplainsMissingSearch(t *testing.T) {
	var requests []api.DataAPIMCPRequest
	off := newSearchToolsClient(t, false, nil, &requests)
	if _, err := main.DataAPISearchTest(context.Background(), off, "shop-data", "api", "docs", "q", 5); err == nil || !strings.Contains(err.Error(), "--mcp on --mcp-read-only") {
		t.Fatalf("err %v", err)
	}
	none := newSearchToolsClient(t, true, nil, &requests)
	receipt, err := main.DataAPISearchTest(context.Background(), none, "shop-data", "api", "docs", "q", 5)
	if err != nil || !strings.Contains(main.DataAPISearchTestText(receipt, nil), "gregale data-api search add api.docs") {
		t.Fatalf("%+v %v", receipt, err)
	}
}

func TestDataAPISearchCostSumsUsagePerTable(t *testing.T) {
	var queries []string
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch {
		case r.URL.Path == "/v1/apps/shop-data/outbound-bindings":
			_ = json.NewEncoder(w).Encode(api.OutboundAppBindingList{Items: []api.OutboundAppBinding{
				{Integration: api.OutboundIntegrationOffer{ID: "ai-1", AIProvider: "openai"}},
				{Integration: api.OutboundIntegrationOffer{ID: "stripe"}},
			}})
		case r.URL.Path == "/v1/outbound/integrations/ai-1/ai-usage/tags/export":
			queries = append(queries, r.URL.RawQuery)
			_, _ = w.Write([]byte(`{"usage_date":"2026-11-29","tag":"data_api_table=docs","requests":10,"input_tokens":1000,"cost_millicents":200}
{"usage_date":"2026-11-30","tag":"data_api_table=docs","requests":5,"input_tokens":500,"cost_millicents":100}
{"usage_date":"2026-11-30","tag":"data_api_table=products","requests":2,"input_tokens":50,"cost_millicents":10}
`))
		default:
			http.NotFound(w, r)
		}
	}))
	t.Cleanup(server.Close)
	client := api.NewClient(server.URL, "test-token")
	receipt, err := main.DataAPISearchCost(context.Background(), client, "shop-data", 7, time.Date(2026, 11, 30, 12, 0, 0, 0, time.UTC))
	if err != nil || len(receipt.Tables) != 2 || receipt.Tables[0].Table != "docs" || receipt.Tables[0].Requests != 15 || receipt.Tables[0].CostMillicents != 300 {
		t.Fatalf("%+v %v", receipt, err)
	}
	if len(queries) != 1 || !strings.Contains(queries[0], "from=2026-11-24") || !strings.Contains(queries[0], "to=2026-11-30") || !strings.Contains(queries[0], "key=data_api_table") {
		t.Fatalf("export queries %v", queries)
	}
	if text := main.DataAPISearchCostText(receipt); !strings.Contains(text, "docs") || !strings.Contains(text, "products") || !strings.Contains(text, "total") {
		t.Fatalf("text %q", text)
	}
}
