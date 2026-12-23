package agents_test

import (
	"context"
	"testing"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/apid/agents"
	"github.com/onebox-faas/faas/pkg/state"
)

func TestTaskArtifactDeliveryRequiresLiveOriginalThreadGrant(t *testing.T) {
	f, _ := newToolFixture(t)
	f.issue(t, callbackAccount, api.CreateAgentCallbackRequest{EndpointID: "ep-1", ThreadID: "thread"})
	feed := &taskFeed{link: state.ExecutionTaskInvocation{AccountID: callbackAccount, ExecutionID: "run", Callback: &state.ExecutionTaskCallback{EndpointID: "ep-1", ThreadID: "thread", ToolCallID: "call", IssuedAt: f.h.Now()}}, row: state.Execution{ID: "run", Status: api.ExecutionStatusSucceeded}}
	f.h.TaskCallbacks, f.h.TaskExecutions = feed, feed
	caller := keyCaller(callbackAccount)
	if _, p := f.h.TaskDeliveryReceipt(t.Context(), caller, "run"); p != nil {
		t.Fatal(p)
	}
	if status := f.revoke(t, callbackAccount, "ep-1", "thread"); status != 200 {
		t.Fatal(status)
	}
	if _, p := f.h.TaskDeliveryReceipt(t.Context(), caller, "run"); p == nil || p.Status != 404 {
		t.Fatal("closed thread could promote a new output", p)
	}
}

func TestOrdinaryMCPNamedTaskKeepsEndpointScopedReceipt(t *testing.T) {
	f, _ := newToolFixture(t)
	f.h.TaskToolEnabled = true
	const name, id, thread = "mcp-ordinary", "run", "thread"
	f.h.MCPConnections = mcpCatalog{{AccountID: callbackAccount, Name: name, Version: 1, Status: "active"}}
	caller := keyCaller(callbackAccount)
	caller.AppID = "app-1"
	token, _ := f.issue(t, callbackAccount, api.CreateAgentCallbackRequest{EndpointID: "ep-1", ThreadID: thread})
	feed := &taskFeed{row: state.Execution{ID: id, Status: api.ExecutionStatusSucceeded}}
	f.h.TaskCallbacks, f.h.TaskExecutions = feed, feed
	f.h.StartTask = func(_ context.Context, _ state.Account, req api.InvokeExecutionTaskRequest, _ string, callback *state.ExecutionTaskCallback) (state.Execution, bool, error) {
		feed.link = state.ExecutionTaskInvocation{AccountID: callbackAccount, ExecutionID: id,
			Ref: api.ExecutionTaskRef{Name: req.Name, Version: req.Version}, Callback: callback}
		return feed.row, false, nil
	}
	inv := invocation(token, thread, "call", map[string]any{"name": name, "version": 1})
	inv["operation"] = "gregale_task"
	if code := f.invokeAs(t, inv, &caller); code != 200 || feed.link.Callback == nil || feed.link.Callback.Operation != "gregale_task" {
		t.Fatalf("ordinary task lost its invocation type: %d, %+v", code, feed.link.Callback)
	}
	if code := f.revoke(t, callbackAccount, "ep-1", thread); code != 200 {
		t.Fatal(code)
	}
	if row, p := f.h.TaskReceipt(t.Context(), caller, id); p != nil || row.ID != id {
		t.Fatalf("ordinary receipt was treated as MCP: %s, %v", row.ID, p)
	}
	if _, p := f.h.TaskDeliveryReceipt(t.Context(), caller, id); p == nil || p.Status != 404 {
		t.Fatalf("closed thread could promote an output: %v", p)
	}

	// An older ordinary task is also distinguishable by its immutable metadata.
	feed.link.Callback.Operation = ""
	if row, p := f.h.TaskReceipt(t.Context(), caller, id); p != nil || row.ID != id {
		t.Fatalf("legacy ordinary receipt was treated as MCP: %s, %v", row.ID, p)
	}
	// Without the MCP catalog, or without the version, it is still an
	// ordinary task rather than a missing receipt.
	for label, catalog := range map[string]agents.MCPConnectionCatalog{"no catalog": nil, "no version": mcpCatalog{}} {
		f.h.MCPConnections = catalog
		if row, p := f.h.TaskReceipt(t.Context(), caller, id); p != nil || row.ID != id {
			t.Fatalf("%s: legacy ordinary receipt was refused: %s, %v", label, row.ID, p)
		}
	}
}
