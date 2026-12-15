package mcpmanagement

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/onebox-faas/faas/pkg/api"
)

type dataFixture struct {
	mu       sync.Mutex
	routes   []string
	requests []api.DataAPIMCPRequest
	body     json.RawMessage
}

func newDataFixture(t *testing.T, capabilities []string, writes bool) (*management, *dataFixture) {
	t.Helper()
	f := &dataFixture{body: json.RawMessage(`[{"id":1}]`)}
	backend := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		route, ok := strings.CutPrefix(r.URL.Path, "/v1/apps/notes-data/data-api/mcp/")
		if !ok || r.Method != http.MethodPost {
			http.NotFound(w, r)
			return
		}
		var req api.DataAPIMCPRequest
		_ = json.NewDecoder(r.Body).Decode(&req)
		f.mu.Lock()
		f.routes, f.requests = append(f.routes, route), append(f.requests, req)
		body := f.body
		f.mu.Unlock()
		_ = json.NewEncoder(w).Encode(api.DataAPIMCPResponse{App: "notes-data", Status: 200, Body: body})
	}))
	t.Cleanup(backend.Close)
	_, m, err := newManagementServer(api.NewClient(backend.URL, testToken), Options{APIBase: backend.URL, Token: testToken, agentKey: true, Capabilities: capabilities, Toolsets: []string{ToolsetAll}, AllowWrites: writes})
	if err != nil {
		t.Fatal(err)
	}
	return m, f
}

func TestDataToolsFollowScopes(t *testing.T) {
	read, _ := newDataFixture(t, []string{api.ScopeDataRead}, false)
	for name, want := range map[string]bool{"gregale_query_data": true, "gregale_get_data_schema": true, "gregale_insert_data": false, "gregale_delete_data": false} {
		if read.toolNames[name] != want {
			t.Fatalf("data:read catalog lists %s = %v", name, read.toolNames[name])
		}
	}
	// Hosted capabilities are data scopes only, never deploy:write: an agent
	// key's deploy:write arrives as AllowWrites (keyOptions).
	write, _ := newDataFixture(t, []string{api.ScopeDataRead}, true)
	for _, name := range []string{"gregale_insert_data", "gregale_update_data", "gregale_delete_data", "gregale_call_data_write_function", "gregale_restore_data_history"} {
		if !write.toolNames[name] || !write.toolWrites[name] {
			t.Fatalf("write catalog lacks %s as a write tool", name)
		}
	}
	noData, _ := newDataFixture(t, nil, true)
	if noData.toolNames["gregale_insert_data"] || noData.toolNames["gregale_query_data"] {
		t.Fatal("a connection without data:read lists data tools")
	}
}

// TestAgentKeyOptionsListDataWrites builds an agent key's options the way the
// hosted bridge does: data:read with deploy:write lists the data write tools.
func TestAgentKeyOptionsListDataWrites(t *testing.T) {
	client := api.NewClient("http://127.0.0.1:1", testToken)
	r := &remoteServer{opts: HTTPOptions{APIBase: "http://127.0.0.1:1", AllowWrites: true, AgentKeyToolsetSelection: true, Timeout: time.Second}}
	opts := r.keyOptions(&keyConnection{scopes: []string{"agent", api.ScopeDataRead, api.ScopeDeployWrite}, client: client})
	_, m, err := newManagementServer(client, opts)
	if err != nil {
		t.Fatal(err)
	}
	if !m.toolNames["gregale_insert_data"] || !m.toolNames["gregale_query_data"] {
		t.Fatalf("an agent key with data:read and deploy:write lacks data tools: insert=%v query=%v", m.toolNames["gregale_insert_data"], m.toolNames["gregale_query_data"])
	}
}

func TestDataToolsSendEachOperationToItsRoute(t *testing.T) {
	m, f := newDataFixture(t, []string{api.ScopeDataRead, api.ScopeDeployWrite}, true)
	ctx := t.Context()
	target := dataTarget{App: "notes-data"}
	calls := []func() (any, error){
		func() (any, error) {
			return m.queryData(ctx, dataQueryArgs{dataTarget: target, Relation: "notes", Query: "select=id"})
		},
		func() (any, error) {
			return m.callDataFunction(ctx, dataFunctionArgs{dataTarget: target, Function: "search", Arguments: json.RawMessage(`{"q":"milk","limit":5}`)})
		},
		func() (any, error) {
			return m.insertData(ctx, dataInsertArgs{dataTarget: target, Relation: "notes", Rows: json.RawMessage(`{"title":"x"}`), Upsert: true, Conflict: "slug"})
		},
		func() (any, error) {
			return m.updateData(ctx, dataUpdateArgs{dataTarget: target, Relation: "notes", Filter: "id=eq.1", Values: json.RawMessage(`{"done":true}`)})
		},
		func() (any, error) {
			return m.deleteData(ctx, dataDeleteArgs{dataTarget: target, Relation: "notes", Filter: "id=eq.1"})
		},
		func() (any, error) {
			return m.callDataWriteFunction(ctx, dataFunctionArgs{dataTarget: target, Function: "archive"})
		},
		func() (any, error) {
			return m.restoreDataHistory(ctx, dataRestoreArgs{dataTarget: target, Job: "cleanup", DryRun: true})
		},
	}
	for i, call := range calls {
		if _, err := call(); err != nil {
			t.Fatalf("call %d: %v", i, err)
		}
	}
	if r := f.requests[6]; r.Operation != api.DataAPIMCPWriteRPC || r.Function != "history_undo_request" || string(r.Body) != `{"dry_run":true,"force":false,"job":"cleanup"}` {
		t.Fatalf("restore request = %+v %s", r, r.Body)
	}
	if _, err := m.restoreDataHistory(ctx, dataRestoreArgs{dataTarget: target, Job: "cleanup", RequestID: "r-1"}); err == nil {
		t.Fatal("a job and a request accepted together")
	}
	if _, err := m.restoreDataHistory(ctx, dataRestoreArgs{dataTarget: target, Job: "cleanup", AsOf: true}); err == nil {
		t.Fatal("as_of without an entry accepted")
	}
	if got := strings.Join(f.routes, ","); got != "read,read,write,write,delete,write,write" {
		t.Fatalf("routes = %s", got)
	}
	if q := f.requests[1].Query; q != "limit=5&q=milk" {
		t.Fatalf("function arguments became %q", q)
	}
	if r := f.requests[2]; r.Query != "on_conflict=slug" || !r.Upsert {
		t.Fatalf("upsert request = %+v", r)
	}
	if string(f.requests[5].Body) != "{}" {
		t.Fatalf("write function body = %s", f.requests[5].Body)
	}
	// Refused locally, before apid: no filter, and object arguments by GET.
	if _, err := m.deleteData(ctx, dataDeleteArgs{dataTarget: target, Relation: "notes", Filter: "select=id"}); err == nil {
		t.Fatal("unfiltered delete accepted")
	}
	if _, err := m.callDataFunction(ctx, dataFunctionArgs{dataTarget: target, Function: "search", Arguments: json.RawMessage(`{"tags":["a"]}`)}); err == nil {
		t.Fatal("array argument accepted by GET")
	}
	if len(f.routes) != len(calls) {
		t.Fatalf("refused calls reached apid: %d", len(f.routes))
	}
}

func TestDataFileLinkSignsOnTheReadRoute(t *testing.T) {
	read, f := newDataFixture(t, []string{api.ScopeDataRead}, false)
	if !read.toolNames["gregale_create_data_file_link"] || read.toolWrites["gregale_create_data_file_link"] {
		t.Fatal("data:read catalog lacks gregale_create_data_file_link as a read tool")
	}
	ctx := t.Context()
	signedFor := func(seconds int) {
		f.mu.Lock()
		f.body = json.RawMessage(`{"url":"https://s3.example/b/x?X-Amz-Expires=` + strconv.Itoa(seconds) + `&X-Amz-Signature=abc","expires_at":"2026-12-11T00:00:00Z"}`)
		f.mu.Unlock()
	}
	for _, tc := range []struct {
		args    dataFileLinkArgs
		body    string
		seconds int
	}{
		{dataFileLinkArgs{App: "notes-data", Bucket: "uploads", File: "alice/q4.pdf"}, `{"expires_in":3600}`, 3600},
		{dataFileLinkArgs{App: "notes-data", Bucket: "uploads", File: "alice/q4.pdf", ExpiresInSeconds: 604800, Download: true}, `{"download":true,"expires_in":604800}`, 604800},
		{dataFileLinkArgs{App: "notes-data", Bucket: "uploads", File: "alice/q4.pdf", DownloadAs: "Q4.pdf"}, `{"download":"Q4.pdf","expires_in":3600}`, 3600},
	} {
		signedFor(tc.seconds)
		if _, err := read.createDataFileLink(ctx, tc.args); err != nil {
			t.Fatal(err)
		}
		r := f.requests[len(f.requests)-1]
		if r.Operation != api.DataAPIMCPSignFile || r.Bucket != "uploads" || r.File != "alice/q4.pdf" || string(r.Body) != tc.body {
			t.Fatalf("link request = %+v %s, want body %s", r, r.Body, tc.body)
		}
	}
	for _, bad := range []dataFileLinkArgs{
		{App: "notes-data", Bucket: "uploads", File: "a.pdf", Download: true, DownloadAs: "b.pdf"},
		{App: "notes-data", Bucket: "uploads", File: "../a.pdf"},
		{App: "notes-data", Bucket: "Uploads", File: "a.pdf"},
	} {
		if _, err := read.createDataFileLink(ctx, bad); err == nil {
			t.Fatalf("accepted %+v", bad)
		}
	}
	if got := strings.Join(f.routes, ","); got != "read,read,read" {
		t.Fatalf("routes = %s; refused calls must not reach apid", got)
	}
	// A runtime from before amendment 4 signs 60 seconds whatever it was asked.
	signedFor(60)
	if _, err := read.createDataFileLink(ctx, dataFileLinkArgs{App: "notes-data", Bucket: "uploads", File: "alice/q4.pdf"}); err == nil || !strings.Contains(err.Error(), "data-api deploy notes-data") {
		t.Fatalf("a 60-second link was handed out as a 1-hour one: %v", err)
	}
}

func TestDataSchemaSummarizesTheOpenAPIDocument(t *testing.T) {
	m, f := newDataFixture(t, []string{api.ScopeDataRead}, false)
	f.body = json.RawMessage(`{"definitions":{"notes":{"properties":{"title":{"type":"string","format":"text"},"id":{"type":"integer","format":"bigint"}}}},"paths":{"/":{},"/notes":{},"/rpc/search":{}}}`)
	out, err := m.getDataSchema(t.Context(), dataSchemaArgs{dataTarget{App: "notes-data", Schema: "api"}})
	if err != nil {
		t.Fatal(err)
	}
	raw, _ := json.Marshal(out)
	want := `{"app":"notes-data","relations":[{"name":"notes","columns":[{"name":"id","type":"integer","format":"bigint"},{"name":"title","type":"string","format":"text"}]}],"functions":["search"],"status":200}`
	if string(raw) != want {
		t.Fatalf("schema = %s", raw)
	}
	if r := f.requests[0]; r.Operation != api.DataAPIMCPSchema || r.Schema != "api" {
		t.Fatalf("schema request = %+v", r)
	}
}
