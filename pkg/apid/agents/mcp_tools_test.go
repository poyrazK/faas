// adr: 20261215193000
package agents_test

import (
	"context"
	"encoding/json"
	"fmt"
	"strings"
	"testing"

	"github.com/google/uuid"

	"github.com/onebox-faas/faas/pkg/agentmcp"
	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/runtask"
	"github.com/onebox-faas/faas/pkg/state"
)

type mcpCatalog []state.ExecutionTaskVersion

func (c mcpCatalog) ExecutionTaskVersionByName(_ context.Context, account, name string, version int) (state.ExecutionTaskVersion, error) {
	for _, row := range c {
		if row.AccountID == account && row.Name == name && row.Version == version {
			return row, nil
		}
	}
	return state.ExecutionTaskVersion{}, state.ErrNotFound
}

func (c mcpCatalog) ListExecutionTaskVersions(_ context.Context, account, after string, version, limit int) ([]state.ExecutionTaskVersion, error) {
	var out []state.ExecutionTaskVersion
	for _, row := range c {
		if row.AccountID == account && (row.Name > after || row.Name == after && row.Version < version) {
			out = append(out, row)
			if len(out) == limit {
				break
			}
		}
	}
	return out, nil
}

func TestAgentMCPCatalogAndDelegation(t *testing.T) {
	f, _ := newToolFixture(t)
	ep, other, integration := uuid.NewString(), uuid.NewString(), uuid.NewString()
	f.inbox.endpoints[ep] = state.ManagedRealtimeEndpoint{ID: ep, AccountID: callbackAccount, AppID: "app-1"}
	token, _ := f.issue(t, callbackAccount, api.CreateAgentCallbackRequest{EndpointID: ep, ThreadID: "reader"})
	caller := keyCaller(callbackAccount)
	caller.AppID = "app-1"
	var catalog mcpCatalog
	const first = api.ExecutionTaskListMax + 1
	connection := func(i int) string { return fmt.Sprintf("docs%04d", i) }
	// The first entire storage page is private to another inbox. Neither
	// those names nor the retired version may appear in a result or cursor.
	for i := 0; i < first+api.AgentMCPConnectionsPage+1; i++ {
		endpoint := ep
		if i < api.ExecutionTaskListMax {
			endpoint = other
		}
		task, err := agentmcp.Definition(connection(i), 1, endpoint, integration, "/mcp", []string{"search"})
		if err != nil {
			t.Fatal(err)
		}
		_, meta, err := runtask.Normalize(task, api.PlanPro)
		if err != nil {
			t.Fatal(err)
		}
		row := state.ExecutionTaskVersion{AccountID: callbackAccount, Name: task.Name, Version: 1, Digest: meta.Digest, Metadata: meta, Status: "active"}
		if i == api.ExecutionTaskListMax {
			row.Status = "retired"
		}
		catalog = append(catalog, row)
	}
	f.h.MCPConnections = catalog
	f.h.TaskToolEnabled = true
	admissions := 0
	var admissionErr error
	f.h.StartTask = func(_ context.Context, acct state.Account, request api.InvokeExecutionTaskRequest, key string, callback *state.ExecutionTaskCallback) (state.Execution, bool, error) {
		admissions++
		if acct.ID != callbackAccount || request.Name != agentmcp.Prefix+connection(first) || request.Version != 1 || key == "" ||
			callback.EndpointID != ep || callback.ThreadID != "reader" || callback.ToolCallID == "" ||
			string(request.Input) != `{"name":"search","operation":"list"}` {
			t.Fatal("wrong delegated call", request)
		}
		return state.Execution{}, false, admissionErr
	}
	inv := invocation(token, "reader", "page1", map[string]any{})
	inv["operation"] = "gregale_list_mcp_connections"
	if got := f.invokeAs(t, inv, nil); got != 401 {
		t.Fatal("callback alone listed connections", got)
	}
	for i, want := range []int{api.AgentMCPConnectionsPage, 1} {
		if code := f.invokeAs(t, inv, &caller); code != 200 || len(f.inbox.messages) != i+1 {
			t.Fatal("missing page", i, code)
		}
		page := resultText(t, f.inbox.messages[i])
		var result struct {
			Connections []struct {
				Connection string
				Version    int
			}
			Next string `json:"next_after"`
		}
		if json.Unmarshal([]byte(page), &result) != nil || len(result.Connections) != want ||
			strings.Contains(page, integration) || (i == 0) != (result.Next != "") {
			t.Fatal("unexpected catalog", page)
		}
		for j, ref := range result.Connections {
			if ref.Connection != connection(first+i*api.AgentMCPConnectionsPage+j) || ref.Version != 1 {
				t.Fatal("private or missing ref", ref)
			}
		}
		inv["id"], inv["arguments"] = "page2", map[string]any{"after": result.Next}
	}
	inv["id"], inv["operation"] = "describe", "gregale_list_mcp_tools"
	inv["arguments"] = map[string]any{"connection": connection(first), "version": 1, "name": "search"}
	if code := f.invokeAs(t, inv, &caller); code != 200 || admissions != 1 || len(f.inbox.messages) != 2 {
		t.Fatal("expected a single deferred admission", code, admissions)
	}
	for i, err := range []error{state.ErrExecutionOutboundIntegrationUnavailable, state.ErrExecutionTaskUnavailable} {
		inv["id"], admissionErr = fmt.Sprintf("denied%d", i), err
		if code := f.invokeAs(t, inv, &caller); code != 200 || len(f.inbox.messages) != 3+i ||
			resultText(t, f.inbox.messages[2+i]) != "MCP connection or tool unavailable." {
			t.Fatal("expected a generic denial for a revoked grant or retired version", code)
		}
	}
	f.h.TaskToolEnabled = false
	inv["id"] = "disabled"
	if code := f.invokeAs(t, inv, &caller); code != 200 || admissions != 3 || len(f.inbox.messages) != 5 {
		t.Fatal("disabled task admitted", code, admissions)
	}
}
