package mcpmanagement

// adr: 20261215080439 amendments 9 and 10 — an MCP client gives a desktop run
// files, and starts runs for a list of inputs or at set times.

import (
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/modelcontextprotocol/go-sdk/mcp"
	"github.com/onebox-faas/faas/pkg/api"
)

func TestDesktopFilesAndBatchTools(t *testing.T) {
	const snapshot = "193cacae-17d5-41b7-a351-47e4a9d077cc"
	var got []string
	backend := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		body, _ := io.ReadAll(r.Body)
		w.Header().Set("Content-Type", "application/json")
		switch r.URL.Path {
		case "/v1/sandbox-snapshots/source/lookup":
			http.NotFound(w, r)
		case "/v1/sandbox-snapshots/source":
			got = append(got, "upload")
			_ = json.NewEncoder(w).Encode(api.SandboxSnapshot{ID: snapshot, Bytes: int64(len(body)), SHA256: r.Header.Get(api.SandboxSourceSHA256Header)})
		default:
			if !strings.HasPrefix(r.URL.Path, "/v1/desktop-run") {
				http.NotFound(w, r)
				return
			}
			got = append(got, r.Method+" "+r.URL.RequestURI()+" "+string(body))
			_, _ = w.Write([]byte(`{}`))
		}
	}))
	defer backend.Close()
	cs, ctx := connectConfiguredTestServer(t, backend, Options{APIBase: backend.URL, Token: testToken, AllowWrites: true, Toolsets: []string{ToolsetAll}}, "2026-07-28")
	const (
		run   = `"goal":"Enter {{file}}","integration_id":"4f6c2a51-0b8e-4c55-9d7a-2f3e1c0b9a11","model":"m"`
		once  = `"goal":"Enter orders.csv","integration_id":"4f6c2a51-0b8e-4c55-9d7a-2f3e1c0b9a11","model":"m"`
		files = `"files":[{"name":"orders.csv","content":"id"},{"name":"in/a.bin","content_base64":"AQI="}]`
		sent  = `"snapshot_id":"` + snapshot + `","files":["orders.csv","in/a.bin"]`
	)
	for _, tc := range []struct{ tool, args, want, has string }{ // want is the last request's start; "" sends nothing
		{desktopRunStartTool, `{` + once + `,` + files + `}`, "POST /v1/desktop-runs ", sent},
		{desktopBatchStartTool, `{` + run + `,` + files + `,"inputs":[{"file":"orders.csv"},{"file":"in/a.bin"}]}`, "POST /v1/desktop-run-batches?limit=1 ", sent},
		{desktopBatchStartTool, `{` + run + `,"snapshot_id":"` + snapshot + `","inputs":[{"file":"a"}]}`, "POST /v1/desktop-run-batches?limit=1 ", `"snapshot_id":"` + snapshot + `"`},
		{desktopBatchStartTool, `{` + run + `,` + files + `,"inputs":[]}`, "", ""},
		{desktopBatchGetTool, `{"batch_id":"b1","after":3}`, "GET /v1/desktop-run-batches/b1?after=3&limit=20 ", ""},
		{desktopBatchGetTool, `{"schedule":"leads"}`, "GET /v1/desktop-run-batches?schedule=leads ", ""},
		{desktopBatchCancelTool, `{"batch_id":"b1"}`, "POST /v1/desktop-run-batches/b1/cancel?limit=1 ", ""},
		{desktopScheduleSetTool, `{"name":"leads","cron":"0 9 * * 1-5",` + once + `,` + files + `}`, `PUT /v1/desktop-run-schedules/leads {"cron":"0 9 * * 1-5"`, sent},
		{desktopScheduleSetTool, `{"name":"leads","cron":"* * * * *",` + once + `,` + files + `}`, "", ""},
		{desktopScheduleSetTool, `{"name":"Leads!","cron":"0 9 * * *",` + once + `}`, "", ""},
		{desktopScheduleListTool, `{}`, "GET /v1/desktop-run-schedules ", ""},
		{desktopScheduleDeleteTool, `{"name":"leads"}`, "DELETE /v1/desktop-run-schedules/leads ", ""},
	} {
		got = nil
		res, err := cs.CallTool(ctx, &mcp.CallToolParams{Name: tc.tool, Arguments: json.RawMessage(tc.args)})
		if err != nil {
			t.Fatalf("%s %s: %v", tc.tool, tc.args, err)
		}
		if tc.want == "" {
			if !res.IsError || len(got) != 0 {
				t.Errorf("%s %s was sent: %v", tc.tool, tc.args, got)
			}
			continue
		}
		if res.IsError || len(got) == 0 || !strings.HasPrefix(got[len(got)-1], tc.want) || !strings.Contains(got[len(got)-1], tc.has) {
			t.Errorf("%s %s sent %v, want %s with %s (error %t)", tc.tool, tc.args, got, tc.want, tc.has, res.IsError)
		}
	}
}
