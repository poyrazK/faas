package agentservice

// adr: 20261223163000

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"reflect"
	"strings"
	"testing"

	"github.com/modelcontextprotocol/go-sdk/mcp"

	"github.com/onebox-faas/faas/pkg/api"
)

const shop = `
openapi: 3.0.3
info: {title: "Shop\u0007 API"}
servers: [{url: "https://{region}.shop.test/v1/", variables: {region: {default: eu}}}]
security: [{token: []}]
components:
  securitySchemes:
    token: {type: http, scheme: bearer}
    header: {type: apiKey, in: header, name: X-Key}
  parameters:
    Id: {name: order_id, in: path, required: true, schema: {type: string}}
  schemas:
    Category:
      type: object
      properties: {name: {type: string}, parent: {$ref: '#/components/schemas/Category'}}
    Base: {type: object, required: [reason], properties: {reason: {type: string, nullable: true, enum: [late, broken]}}}
paths:
  /orders:
    get:
      operationId: list-orders
      summary: List orders
      parameters:
        - {name: customer_id, in: query, required: true, schema: {type: string}}
        - {name: status, in: query, schema: {type: array, items: {type: string}}}
        - {name: "filter[x]", in: query, schema: {type: string}}
        - {name: X-Trace, in: header, schema: {type: string}}
      responses: {200: {description: ok}}
  /orders/{order_id}/refund:
    parameters: [{$ref: '#/components/parameters/Id'}]
    post:
      summary: Refund an order
      requestBody:
        required: true
        content:
          application/json:
            schema:
              allOf:
                - {$ref: '#/components/schemas/Base'}
                - type: object
                  required: [amount, id]
                  properties:
                    id: {type: string, readOnly: true}
                    amount: {type: number, minimum: 0, exclusiveMinimum: true, x-note: hidden}
                    category: {$ref: '#/components/schemas/Category'}
  /old: {get: {operationId: old, deprecated: true}}
  /keyed: {get: {operationId: keyed, security: [{header: []}]}}
  /open: {get: {operationId: open, security: []}}
  /upload: {post: {operationId: upload, requestBody: {required: true, content: {multipart/form-data: {}}}}}
  /tenant: {get: {operationId: tenant, parameters: [{name: X-Tenant, in: header, required: true}]}}
  /files/{name}: {get: {operationId: file}}
`

func read(t *testing.T, document, server string) *Service {
	t.Helper()
	s, err := Read(t.Context(), http.DefaultClient, api.WebAgentServiceSource{OpenAPI: document, Server: server})
	if err != nil {
		t.Fatal(err)
	}
	return s
}

func find(t *testing.T, s *Service, name string) Action {
	t.Helper()
	for _, action := range s.Actions {
		if action.Name == name {
			return action
		}
	}
	t.Fatalf("no action %s among %+v; skipped %+v", name, s.Actions, s.Skipped)
	return Action{}
}

func sameJSON(t *testing.T, got json.RawMessage, want string) {
	t.Helper()
	var a, b any
	if err := errors.Join(json.Unmarshal(got, &a), json.Unmarshal([]byte(want), &b)); err != nil {
		t.Fatal(err)
	}
	if !reflect.DeepEqual(a, b) {
		t.Errorf("schema = %s\nwant %s", got, want)
	}
}

func TestReadOpenAPI(t *testing.T) {
	s := read(t, shop, "")
	if s.URL != "https://eu.shop.test/v1" || s.Title != "Shop API" || !s.NeedsKey || len(s.Actions) != 3 {
		t.Fatalf("service = %+v", s)
	}
	list := find(t, s, "list_orders")
	if !list.ReadOnly || list.Method != "GET" || list.Path != "/orders" || !reflect.DeepEqual(list.Query, []string{"customer_id", "status"}) || list.Description != "List orders" {
		t.Errorf("list = %+v", list)
	}
	sameJSON(t, list.InputSchema, `{"type":"object","required":["customer_id"],"properties":{"customer_id":{"type":"string"},"status":{"type":"array","items":{"type":"string"}}}}`)
	refund := find(t, s, "post_orders_order_id_refund")
	if refund.ReadOnly || refund.Path != "/orders/{order_id}/refund" {
		t.Errorf("refund = %+v", refund)
	}
	sameJSON(t, refund.InputSchema, `{"type":"object","required":["order_id","body"],"properties":{"order_id":{"type":"string"},"body":{"type":"object","required":["amount","reason"],"properties":{
		"reason":{"type":["string","null"],"enum":["late","broken",null]},"amount":{"type":"number","exclusiveMinimum":0},
		"category":{"type":"object","properties":{"name":{"type":"string"},"parent":{}}}}}}}`)
	skipped := map[string]string{}
	for _, skip := range s.Skipped {
		skipped[skip.Name] = skip.Reason
	}
	for name, why := range map[string]string{"old": "deprecated", "keyed": "Authorization", "upload": "no JSON", "tenant": "X-Tenant", "file": "{name}"} {
		if !strings.Contains(skipped[name], why) {
			t.Errorf("%s is skipped because %q; want %q", name, skipped[name], why)
		}
	}
}

func TestReadOpenAPIRefusesWhatItCannotUse(t *testing.T) {
	for name, tc := range map[string]struct{ document, server, want string }{
		"not a document": {"{[", "", "neither JSON nor YAML"},
		"swagger":        {`{"swagger":"2.0"}`, "", "Swagger 2.0"},
		"something else": {`{"hello":1}`, "", "not an OpenAPI 3 file"},
		"no server":      {`{"openapi":"3.1.0","paths":{}}`, "", "does not say where the API is"},
		"plain http":     {`{"openapi":"3.1.0","servers":[{"url":"http://a.test"}]}`, "", "the API's address"},
		"key in address": {`{"openapi":"3.1.0"}`, "https://a.test/?key=1", "give a key separately"},
		"too large":      {"{" + strings.Repeat(" ", api.WebAgentServiceDocumentMaxBytes) + "}", "", "larger than"},
		// Each level names the one below ten times.
		"alias bomb": {"openapi: 3.0.0\na: &a [x,x,x,x,x,x,x,x,x,x]\nb: &b [*a,*a,*a,*a,*a,*a,*a,*a,*a,*a]\nc: &c [*b,*b,*b,*b,*b,*b,*b,*b,*b,*b]\nd: &d [*c,*c,*c,*c,*c,*c,*c,*c,*c,*c]\ne: &e [*d,*d,*d,*d,*d,*d,*d,*d,*d,*d]\nf: [*e,*e,*e,*e,*e,*e,*e,*e,*e,*e]", "", "too large"},
	} {
		if _, err := Read(t.Context(), http.DefaultClient, api.WebAgentServiceSource{OpenAPI: tc.document, Server: tc.server}); err == nil || !strings.Contains(err.Error(), tc.want) {
			t.Errorf("%s: %v; want %q", name, err, tc.want)
		}
	}
}

// A schema that repeats itself at each level must not grow without end.
func TestSchemasHaveALimit(t *testing.T) {
	parts := []string{`"S0":{"type":"string"}`}
	for _, level := range []string{"1", "2", "3", "4", "5"} {
		below := `{"$ref":"#/components/schemas/S` + string(level[0]-1) + `"}`
		parts = append(parts, `"S`+level+`":{"type":"object","properties":{"a":`+below+`,"b":`+below+`,"c":`+below+`,"d":`+below+`,"e":`+below+`}}`)
	}
	document := `{"openapi":"3.1.0","servers":[{"url":"https://a.test"}],"components":{"schemas":{` + strings.Join(parts, ",") + `}},"paths":{"/x":{"post":{"operationId":"x","requestBody":{"content":{"application/json":{"schema":{"$ref":"#/components/schemas/S5"}}}}}}}}`
	if s := read(t, document, ""); len(s.Actions) != 0 || len(s.Skipped) != 1 || !strings.Contains(s.Skipped[0].Reason, "too large") {
		t.Fatalf("service = %+v", s)
	}
}

func TestReadOpenAPIFromItsAddress(t *testing.T) {
	srv := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("Authorization") != "" {
			t.Error("the key went to where the file is")
		}
		if r.URL.Path != "/docs/openapi.json" {
			w.WriteHeader(http.StatusNotFound)
			return
		}
		_, _ = io.WriteString(w, `{"openapi":"3.1.0","servers":[{"url":"../v2"}],"paths":{}}`)
	}))
	defer srv.Close()
	s, err := Read(t.Context(), srv.Client(), api.WebAgentServiceSource{OpenAPIURL: srv.URL + "/docs/openapi.json", Authorization: "Bearer x"})
	if err != nil || s.URL != srv.URL+"/v2" {
		t.Fatalf("service = %+v, %v", s, err)
	}
	if _, err := Read(t.Context(), srv.Client(), api.WebAgentServiceSource{OpenAPIURL: srv.URL + "/none"}); err == nil || !strings.Contains(err.Error(), "404") {
		t.Fatalf("missing file: %v", err)
	}
}

func TestReadMCP(t *testing.T) {
	server := mcp.NewServer(&mcp.Implementation{Name: "calendar", Title: "Calendar", Version: "1"}, nil)
	tool := func(name, schema string, hints *mcp.ToolAnnotations) {
		server.AddTool(&mcp.Tool{Name: name, Description: "Does " + name, InputSchema: json.RawMessage(schema), Annotations: hints}, func(context.Context, *mcp.CallToolRequest) (*mcp.CallToolResult, error) {
			t.Errorf("%s was called", name)
			return &mcp.CallToolResult{}, nil
		})
	}
	tool("free_slots", `{"type":"object","properties":{"day":{"$ref":"#/$defs/Day"}},"$defs":{"Day":{"type":"string","format":"date"}},"oneOf":[{"required":["day"]}]}`, &mcp.ToolAnnotations{ReadOnlyHint: true, Title: "Free times"})
	tool("book", `{"type":"object"}`, nil)
	handler := mcp.NewStreamableHTTPHandler(func(*http.Request) *mcp.Server { return server }, nil)
	srv := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("Authorization") != "Bearer right" {
			w.WriteHeader(http.StatusUnauthorized)
			return
		}
		handler.ServeHTTP(w, r)
	}))
	defer srv.Close()
	source := api.WebAgentServiceSource{MCP: srv.URL + "/mcp"}
	if _, err := Read(t.Context(), srv.Client(), source); !errors.Is(err, ErrNeedsKey) {
		t.Fatalf("without a key: %v", err)
	}
	source.Authorization = "Bearer wrong"
	if _, err := Read(t.Context(), srv.Client(), source); !errors.Is(err, ErrKeyRefused) {
		t.Fatalf("with a wrong key: %v", err)
	}
	source.Authorization = "Bearer right"
	s, err := Read(t.Context(), srv.Client(), source)
	if err != nil || s.Title != "Calendar" || s.Protocol == "" || s.URL != srv.URL+"/mcp" || len(s.Actions) != 2 {
		t.Fatalf("service = %+v, %v", s, err)
	}
	slots := find(t, s, "free_slots")
	if !slots.ReadOnly || slots.Title != "Free times" || find(t, s, "book").ReadOnly {
		t.Errorf("only what the server calls a read is one: %+v", s.Actions)
	}
	sameJSON(t, slots.InputSchema, `{"type":"object","properties":{"day":{"type":"string","format":"date"}}}`)
}

func TestReadMCPSaysWhatIsWrong(t *testing.T) {
	srv := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/moved" {
			http.Redirect(w, r, "/mcp", http.StatusTemporaryRedirect)
			return
		}
		_, _ = io.WriteString(w, "<html>")
	}))
	defer srv.Close()
	for path, want := range map[string]string{"/page": "does not answer as an MCP server", "/moved": "leads to another one"} {
		if _, err := Read(t.Context(), srv.Client(), api.WebAgentServiceSource{MCP: srv.URL + path}); err == nil || !strings.Contains(err.Error(), want) {
			t.Errorf("%s: %v; want %q", path, err, want)
		}
	}
}

func TestWithout(t *testing.T) {
	raw := json.RawMessage(`{"type":"object","required":["customer_id","body"],"properties":{"customer_id":{},"body":{"type":"object","required":["email"],"properties":{"email":{},"note":{}}}}}`)
	got, err := Without(raw, map[string]string{"customer_id": "user.id", "body.email": "user.claims.email"})
	if err != nil {
		t.Fatal(err)
	}
	sameJSON(t, got, `{"type":"object","required":["body"],"properties":{"body":{"type":"object","properties":{"note":{}}}}}`)
	for _, name := range []string{"customer", "body.phone", "body."} {
		if _, err := Without(raw, map[string]string{name: "user.id"}); err == nil {
			t.Errorf("%s is not an input", name)
		}
	}
}
