// adr: 20261224104108

package gateway

import (
	"context"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/market"
	marketstore "github.com/onebox-faas/faas/pkg/state/market"
)

func mcpRequestTo(t *testing.T, gw *httptest.Server, body string) *http.Request {
	t.Helper()
	r := marketRequest(t, gw, http.MethodPost, "market.apps.dom", "/acme/summary")
	r.Body, r.ContentLength = io.NopCloser(strings.NewReader(body)), int64(len(body))
	r.Header.Set("Accept", "application/json, text/event-stream")
	r.Header.Set("Mcp-Session-Id", "session-1")
	return r
}

const callSummarize = `{"jsonrpc":"2.0","id":7,"method":"tools/call","params":{"name":"summarize","arguments":{}}}`

func TestMarketMCPChargesForResults(t *testing.T) {
	result := `{"jsonrpc":"2.0","id":7,"result":{"content":[]}}`
	for name, tc := range map[string]struct {
		media, answer string
		status        int
		want          market.Outcome
	}{
		"batched result":  {"application/json", "[" + result + "]", 502, market.Failed},
		"JSON result":     {"application/json", result, 200, market.Succeeded},
		"tool error":      {"application/json", `{"jsonrpc":"2.0","id":7,"result":{"content":[],"isError":true}}`, 200, market.Failed},
		"protocol error":  {"application/json", `{"jsonrpc":"2.0","id":7,"error":{"code":-1,"message":"no"}}`, 200, market.Failed},
		"another ID":      {"application/json", `{"jsonrpc":"2.0","id":8,"result":{"content":[]}}`, 502, market.Failed},
		"needs input":     {"application/json", `{"jsonrpc":"2.0","id":7,"result":{"resultType":"input_required"}}`, 200, market.Failed},
		"HTTP error":      {"application/json", result, 500, market.Failed},
		"stream result":   {"text/event-stream", "id: 1\ndata: {\"jsonrpc\":\"2.0\",\"method\":\"notifications/progress\"}\n\nid: 2\ndata: " + result + "\n\n", 200, market.Succeeded},
		"stream, no end":  {"text/event-stream", "data: {\"jsonrpc\":\"2.0\",\"method\":\"notifications/progress\"}\n\n", 200, market.Failed},
		"stream tool err": {"text/event-stream", "data: {\"jsonrpc\":\"2.0\",\"id\":7,\"result\":{\"isError\":true}}\n\n", 200, market.Failed},
	} {
		t.Run(name, func(t *testing.T) {
			gw, store, _ := marketServer(t, marketCallKeyRow, func(w http.ResponseWriter, r *http.Request) {
				if body, _ := io.ReadAll(r.Body); string(body) != callSummarize || r.URL.Path != "/mcp" || r.Header.Get("Mcp-Session-Id") != "session-1" {
					t.Errorf("app got %s %s %v", r.URL.Path, body, r.Header)
				}
				w.Header().Set("Content-Type", tc.media)
				if tc.status == http.StatusInternalServerError {
					w.WriteHeader(tc.status)
				}
				_, _ = w.Write([]byte(tc.answer))
			})
			store.mcp = true
			resp, body, err := send(t, mcpRequestTo(t, gw, callSummarize))
			if err != nil || resp.StatusCode != tc.status {
				t.Fatalf("got %v, %v", resp, err)
			}
			if res := store.results(); len(res) != 1 || res[0].Outcome != tc.want || store.tools[0] != "summarize" {
				t.Fatalf("settled %+v for %v, want %s", res, store.tools, tc.want)
			}
			if tc.want == market.Succeeded && !strings.Contains(body, result) {
				t.Fatalf("the buyer got %q", body)
			}
			if strings.Contains(body, "id: ") {
				t.Fatalf("event IDs invite a client to resume: %q", body)
			}
		})
	}
}

func TestMarketMCPFreeAndRefusedRequests(t *testing.T) {
	const tools = `{"jsonrpc":"2.0","id":1,"result":{"tools":[{"name":"summarize","description":"d"},{"name":"admin"}],"nextCursor":"n"}}`
	for name, tc := range map[string]struct {
		request, contains, missing string
		reaches                    bool
	}{
		"handshake":     {`{"jsonrpc":"2.0","id":1,"method":"initialize","params":{}}`, `"admin"`, "", true}, // passed as it is
		"tool list":     {`{"jsonrpc":"2.0","id":1,"method":"tools/list"}`, `"summarize"`, `"admin"`, true},
		"unsold tool":   {`{"jsonrpc":"2.0","id":1,"method":"tools/call","params":{"name":"admin"}}`, "does not sell", "", false},
		"task":          {`{"jsonrpc":"2.0","id":1,"method":"tools/call","params":{"name":"summarize","task":{}}}`, "as tasks", "", false},
		"without an ID": {`{"jsonrpc":"2.0","method":"tools/call","params":{"name":"summarize"}}`, "an id that is", "", false},
		"object ID":     {`{"jsonrpc":"2.0","id":{"a":1},"method":"tools/call","params":{"name":"summarize"}}`, "an id that is", "", false},
		"resources":     {`{"jsonrpc":"2.0","id":1,"method":"resources/read","params":{"uri":"x"}}`, "tools only", "", false},
		"task result":   {`{"jsonrpc":"2.0","id":1,"method":"tasks/result","params":{}}`, "tools only", "", false},
		"batch":         {`[` + callSummarize + `]`, "one JSON-RPC message", "", false},
		"two methods":   {`{"jsonrpc":"2.0","id":1,"method":"ping","Method":"tools/call"}`, "one JSON-RPC message", "", false},
	} {
		t.Run(name, func(t *testing.T) {
			reached := false
			gw, store, _ := marketServer(t, marketCallKeyRow, func(w http.ResponseWriter, _ *http.Request) {
				reached = true
				w.Header().Set("Content-Type", "application/json")
				_, _ = w.Write([]byte(tools))
			})
			store.mcp = true
			_, body, err := send(t, mcpRequestTo(t, gw, tc.request))
			if err != nil || !strings.Contains(body, tc.contains) || tc.missing != "" && strings.Contains(body, tc.missing) {
				t.Fatalf("got %s, %v", body, err)
			}
			if reached != tc.reaches || len(store.reserved) != 0 || len(store.results()) != 0 {
				t.Fatalf("reached the app %v; reserved %v, settled %v", reached, store.reserved, store.results())
			}
		})
	}
}

// A client matches a result to its call by the ID's value, so the gateway
// charges for one that is only written differently, and holds back one that
// names no call.
func TestMarketMCPChargesHoweverTheIDIsWritten(t *testing.T) {
	for name, tc := range map[string]struct {
		sent, answered string
		paid           bool
	}{
		"number":  {`1.0`, `1`, true},
		"power":   {`10e1`, `100`, true},
		"escape":  {`"\u0061"`, `"a"`, true},
		"another": {`1`, `"1"`, false},
		"none":    {`1`, `null`, false},
	} {
		for _, media := range []string{"application/json", "text/event-stream"} {
			t.Run(name+" "+media, func(t *testing.T) {
				gw, store, _ := marketServer(t, marketCallKeyRow, func(w http.ResponseWriter, _ *http.Request) {
					w.Header().Set("Content-Type", media)
					answer := `{"jsonrpc":"2.0","id":` + tc.answered + `,"result":{"content":["secret"]}}`
					if media == "text/event-stream" {
						answer = "data: " + answer + "\n\n"
					}
					_, _ = w.Write([]byte(answer))
				})
				store.mcp = true
				_, body, _ := send(t, mcpRequestTo(t, gw, strings.Replace(callSummarize, `"id":7`, `"id":`+tc.sent, 1)))
				res := store.results()
				if len(res) != 1 || (res[0].Outcome == market.Succeeded) != tc.paid || strings.Contains(body, "secret") != tc.paid {
					t.Fatalf("settled %+v; the buyer got %q", res, body)
				}
			})
		}
	}
}

// A result whose charge cannot be stored does not reach the buyer.
func TestMarketMCPWithholdsUnpaidResults(t *testing.T) {
	for _, media := range []string{"application/json", "text/event-stream"} {
		t.Run(media, func(t *testing.T) {
			gw, store, _ := marketServer(t, marketCallKeyRow, func(w http.ResponseWriter, _ *http.Request) {
				w.Header().Set("Content-Type", media)
				answer := `{"jsonrpc":"2.0","id":7,"result":{"content":["secret"]}}`
				if media == "text/event-stream" {
					answer = "data: " + answer + "\n\n"
				}
				_, _ = w.Write([]byte(answer))
			})
			store.mcp, store.settleErr = true, errors.New("database down")
			if _, body, _ := send(t, mcpRequestTo(t, gw, callSummarize)); strings.Contains(body, "secret") {
				t.Fatalf("the buyer got %q", body)
			}
		})
	}
}

// The gateway's own check stands in for the app's MCP policy.
func TestMarketMCPPassesTheAppsMCPPolicy(t *testing.T) {
	h, _, _ := newTestHandler(t)
	rule := &EdgeRuleJWTResolved{ID: "rule-1", AccountID: "acct-1", MCP: &api.MCPResourcePolicy{}}
	r := httptest.NewRequestWithContext(t.Context(), http.MethodPost, "/mcp", nil)
	r = r.WithContext(context.WithValue(r.Context(), marketCallKey{}, &marketCall{appID: "app-1", mcp: &marketMCP{}}))
	if h.applyEdgeRuleJWTRule(httptest.NewRecorder(), r, App{ID: "app-1", AccountID: "acct-1"}, rule) || r.Header.Get(api.MCPGatewayAuthorizedHeader) != "rule-1" {
		t.Fatal("a marketplace call was refused by the app's MCP policy")
	}
}

var _ MarketStore = (*marketstore.Store)(nil)
