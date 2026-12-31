// adr: 20261224104108

package market_test

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"strings"
	"testing"

	"github.com/google/uuid"

	"github.com/onebox-faas/faas/pkg/api"
	apidmarket "github.com/onebox-faas/faas/pkg/apid/market"
	"github.com/onebox-faas/faas/pkg/state"
)

const toolListing = `{"app":"docs","kind":"mcp","content":{"title":"Docs","summary":"Reads documents.","data_statement":"None.","path":"/mcp",
	"tools":["read","count"],"mcp_version":"1","tool_definitions":[{"name":"forged"}]},"price":{"model":"call","millicents":1000,"tools":{"read":3000}}}`

// Publishing reads the sold tools from the server, which may speak only the
// older protocol, page its list and answer with a stream. An agent's call is
// then one request, at the tool's own price.
func TestAgentCallsATool(t *testing.T) {
	h := newHandler(t)
	if _, err := h.Store.CreatePublisher(t.Context(), seller, "acme", "Acme"); err != nil {
		t.Fatal(err)
	}
	speaks, second := api.MCPLegacyProtocolVersion, "count"
	h.Try = func(_ context.Context, _ state.Account, _ string, req api.InvokeRequest) (json.RawMessage, *api.Problem) {
		var headers map[string]string
		var body struct{ Params struct{ Cursor string } }
		if json.Unmarshal(req.Headers, &headers) != nil || json.Unmarshal(req.Payload, &body) != nil || req.Path != "/mcp" {
			t.Errorf("asked %+v", req)
		}
		if headers["Mcp-Protocol-Version"] != speaks {
			return nil, api.NewProblem(http.StatusConflict, api.CodeMarketListingConflict, "", "unsupported version")
		}
		page := `{"jsonrpc":"2.0","id":"gregale-market","result":{"tools":[{"name":"read","description":"Reads one","inputSchema":{"type":"object",
			"properties":{"url":{"type":"string","x-mcp-header":"Url"}}}}],"nextCursor":"2"}}`
		if body.Params.Cursor == "2" {
			page = `{"jsonrpc":"2.0","id":"gregale-market","result":{"tools":[{"name":"` + second + `","inputSchema":{"type":"object"}}]}}`
		}
		stream, err := json.Marshal("data: " + strings.ReplaceAll(page, "\n", " ") + "\n\n")
		return stream, map[bool]*api.Problem{true: api.ErrInternal("")}[err != nil]
	}
	publish := func(w http.ResponseWriter, r *http.Request) { h.Publish(w, r, state.Account{ID: seller}) }
	second = "other"
	if raw := call(t, publish, toolListing, http.StatusConflict, nil, "name", "docs"); !strings.Contains(raw, "no tool") {
		t.Fatal(raw)
	}
	second = "count"
	var published api.PublishedMarketListing
	call(t, publish, toolListing, http.StatusOK, &published, "name", "docs")
	agent := apidmarket.Buyer{AccountID: buyer, OrgID: org}
	s, err := h.AgentService(t.Context(), agent, "acme/docs")
	if err != nil || s.Content.MCPVersion != speaks || len(s.Content.ToolDefinitions) != 2 || s.Content.ToolDefinitions[0].Description != "Reads one" {
		t.Fatalf("%+v, %v", s.Content, err)
	}
	if _, err := h.Store.Subscribe(t.Context(), published.ID, buyer, org, "", 10_000); err != nil {
		t.Fatal(err)
	}
	if _, err := h.Store.GrantCredit(t.Context(), uuid.NewString(), buyer, "", "test", 10_000); err != nil {
		t.Fatal(err)
	}

	var job apidmarket.Job
	h.StartJob = func(ctx context.Context, j apidmarket.Job) (string, error) {
		job = j
		id := uuid.NewString()
		return id, j.Attach(ctx, id)
	}
	for _, tool := range []string{"", "forged"} {
		var refused *apidmarket.Refused
		if _, _, err := h.AgentCall(t.Context(), agent, uuid.NewString(), "acme/docs", tool, nil); !errors.As(err, &refused) || job.CallID != "" {
			t.Fatalf("tool %q: %v", tool, err)
		}
	}
	if most, err := h.AgentQuote(t.Context(), agent, "acme/docs", "read"); err != nil || most != 3000 {
		t.Fatalf("quoted %d, %v", most, err)
	}
	id := uuid.NewString()
	if c, _, err := h.AgentCall(t.Context(), agent, id, "acme/docs", "read", json.RawMessage(`{"url":"u","n":12345678901234567890}`)); err != nil || c.State != "running" {
		t.Fatalf("%+v, %v", c, err)
	}
	if want := `{"id":"` + id + `","jsonrpc":"2.0","method":"tools/call","params":{"arguments":{"n":12345678901234567890,"url":"u"},"name":"read"}}`; string(job.Payload) != want ||
		job.Method != http.MethodPost || job.Path != "/mcp" || job.Headers["Mcp-Protocol-Version"] != speaks || job.Headers[api.MarketCallHeader] != id {
		t.Fatalf("%+v %s", job, job.Payload)
	}
	if b, err := h.Store.Balance(t.Context(), buyer); err != nil || b.Reserved != 3000 {
		t.Fatalf("%+v, %v", b, err)
	}

	// The current protocol names the call and mirrored arguments in headers.
	speaks = api.MCPProtocolVersion
	call(t, publish, toolListing, http.StatusOK, nil, "name", "docs")
	if _, _, err := h.AgentCall(t.Context(), agent, uuid.NewString(), "acme/docs", "read", json.RawMessage(`{"url":"u"}`)); err != nil {
		t.Fatal(err)
	}
	if job.Headers["Mcp-Name"] != "read" || job.Headers["Mcp-Method"] != "tools/call" || job.Headers["Mcp-Param-Url"] != "u" || !strings.Contains(string(job.Payload), `"_meta"`) {
		t.Fatalf("%+v %s", job.Headers, job.Payload)
	}
}
