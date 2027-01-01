package mcpmanagement

// adr: 20261226090000, 20261226110000 — an MCP client saves a browser run as a
// recipe, repeats it, and starts runs for a list of inputs or at set times.

import (
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"testing"

	"github.com/modelcontextprotocol/go-sdk/mcp"
	"github.com/onebox-faas/faas/pkg/api"
)

func TestBrowserBatchTools(t *testing.T) {
	var got []string
	backend := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if !strings.HasPrefix(r.URL.Path, "/v1/browser-r") {
			http.NotFound(w, r)
			return
		}
		body, _ := io.ReadAll(r.Body)
		got = append(got, r.Method+" "+r.URL.RequestURI()+" "+string(body))
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{}`))
	}))
	defer backend.Close()
	cs, ctx := connectConfiguredTestServer(t, backend, Options{APIBase: backend.URL, Token: testToken, AllowWrites: true, Toolsets: []string{ToolsetAll}}, "2026-07-28")
	for _, tc := range []struct {
		tool, args, want string // want is the request's start; "" is refused before it is sent
	}{
		{browserRunStartTool, `{"recipe":"price","inputs":{"sku":"41"},"signed_requests":true}`, `POST /v1/browser-runs {"goal":"","integration_id":"","model":"","recipe":"price","inputs":{"sku":"41"}`},
		{browserRunStartTool, `{"recipe":"price","goal":"another"}`, ""},
		{browserRecipeSaveTool, `{"name":"price","sandbox_id":"s1","run_id":"r1","inputs":{"sku":"41"}}`, `POST /v1/browser-recipes {"name":"price"`},
		{browserRecipeSaveTool, `{"name":"Price!","sandbox_id":"s1","run_id":"r1"}`, ""},
		{browserRecipeListTool, `{}`, "GET /v1/browser-recipes "},
		{browserBatchStartTool, `{"recipe":"price","inputs":[{"sku":"41"},{"sku":"77"}]}`, `POST /v1/browser-run-batches?limit=1 {"run":{`},
		{browserBatchStartTool, `{"recipe":"price","inputs":[]}`, ""},
		{browserBatchGetTool, `{"batch_id":"b1","after":100}`, "GET /v1/browser-run-batches/b1?after=100&limit=20 "},
		{browserBatchGetTool, `{"batch_id":"b1","limit":101}`, ""},
		{browserBatchGetTool, `{"schedule":"morning"}`, "GET /v1/browser-run-batches?schedule=morning "},
		{browserBatchCancelTool, `{"batch_id":"b1"}`, "POST /v1/browser-run-batches/b1/cancel?limit=1 "},
		{browserScheduleSetTool, `{"name":"morning","cron":"0 9 * * 1-5","timezone":"Europe/Istanbul","recipe":"price"}`, `PUT /v1/browser-run-schedules/morning {"cron":"0 9 * * 1-5"`},
		{browserScheduleSetTool, `{"name":"morning","cron":"* * * * *","recipe":"price"}`, ""},
		{browserScheduleListTool, `{}`, "GET /v1/browser-run-schedules "},
		{browserScheduleDeleteTool, `{"name":"morning"}`, "DELETE /v1/browser-run-schedules/morning "},
	} {
		got = nil
		res, err := cs.CallTool(ctx, &mcp.CallToolParams{Name: tc.tool, Arguments: json.RawMessage(tc.args)})
		if err != nil {
			t.Fatalf("%s %s: %v", tc.tool, tc.args, err)
		}
		switch {
		case tc.want == "" && (!res.IsError || len(got) != 0):
			t.Errorf("%s %s was sent: %v", tc.tool, tc.args, got)
		case tc.want != "" && (res.IsError || len(got) != 1 || !strings.HasPrefix(got[0], tc.want)):
			t.Errorf("%s %s sent %v, want %s (error %t)", tc.tool, tc.args, got, tc.want, res.IsError)
		}
	}
}

func TestBrowserBatchThatFits(t *testing.T) {
	page := func(n, bytes int) api.SandboxBrowserRunBatch {
		b := api.SandboxBrowserRunBatch{ID: "b1", Run: json.RawMessage(`{"goal":"` + strings.Repeat("g", 50<<10) + `"}`), NextAfter: 100}
		for i := range n {
			answer := strings.Repeat("a", bytes)
			b.Items = append(b.Items, api.SandboxBrowserRunBatchItem{N: i + 1, Inputs: json.RawMessage(`{}`), State: "succeeded", Answer: &answer})
		}
		return b
	}
	for name, tc := range map[string]struct{ n, bytes, items, next int }{
		"short answers":    {20, 100, 20, 100},
		"long answers":     {20, 20 << 10, 2, 2},
		"one large answer": {2, 64 << 10, 1, 1},
	} {
		got := browserBatchThatFits(page(tc.n, tc.bytes))
		raw, _ := json.Marshal(got)
		if len(got.Items) != tc.items || got.NextAfter != tc.next || len(raw) > maxResultBytes {
			t.Errorf("%s: %d items, next_after %d, %d bytes", name, len(got.Items), got.NextAfter, len(raw))
		}
	}
}

func TestBrowserBatchWritesNeedAllowWrites(t *testing.T) {
	backend := httptest.NewServer(http.NotFoundHandler())
	defer backend.Close()
	cs, ctx := connectConfiguredTestServer(t, backend, Options{APIBase: backend.URL, Token: testToken, Toolsets: []string{ToolsetAll}}, "2026-07-28")
	catalog, err := cs.ListTools(ctx, nil)
	if err != nil {
		t.Fatal(err)
	}
	names := toolNamesOf(catalog.Tools)
	for _, tool := range slices.Concat(browserBatchTools, desktopBatchTools) {
		read := tool == browserRecipeListTool || tool == browserBatchGetTool || tool == browserScheduleListTool ||
			tool == desktopBatchGetTool || tool == desktopScheduleListTool
		if slices.Contains(names, tool) != read {
			t.Errorf("%s listed on a read-only server = %t", tool, !read)
		}
	}
}

func TestBrowserScheduleRequestRefusesInputsWithoutARecipe(t *testing.T) {
	a := browserScheduleSetArgs{Name: "morning", Cron: "0 9 * * *", browserRunCallArgs: browserRunCallArgs{Inputs: map[string]string{"sku": "41"},
		browserRunStartArgs: browserRunStartArgs{StartURL: "https://shop.example.com", Goal: "price", IntegrationID: "4f6c2a51-0b8e-4c55-9d7a-2f3e1c0b9a11", Model: "m"}}}
	if _, err := browserScheduleRequest(a); err == nil {
		t.Error("inputs without a recipe were accepted")
	}
	a.Inputs = nil
	if req, err := browserScheduleRequest(a); err != nil || req.Run.View != api.SandboxBrowserRunViewText {
		t.Errorf("request %+v, %v", req, err)
	}
}
