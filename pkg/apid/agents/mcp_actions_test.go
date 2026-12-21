// adr: 20261215203446
package agents_test

import (
	"context"
	"strings"
	"testing"

	"github.com/google/uuid"
	"github.com/onebox-faas/faas/pkg/agentmcp"
	"github.com/onebox-faas/faas/pkg/api"
)

func TestAgentMCPActionNeedsAuthenticatedThread(t *testing.T) {
	f, _ := newToolFixture(t)
	token, _ := f.issue(t, callbackAccount, api.CreateAgentCallbackRequest{EndpointID: "ep-1", ThreadID: "thread"})
	caller := keyCaller(callbackAccount)
	connection := uuid.NewString()
	calls := 0
	f.h.InvokeMCP = func(_ context.Context, thread agentmcp.Thread, r agentmcp.Request) (any, error) {
		calls++
		if thread.Account != callbackAccount || thread.Endpoint != "ep-1" || thread.ThreadID != "thread" || thread.IssuedAt.IsZero() || thread.ExpiresAt.IsZero() || r.ID != "ask" || r.Connection != connection || r.Name != "publish" || string(r.Arguments) != `{"a":1,"b":2}` {
			t.Fatal("incorrect action binding", r)
		}
		return map[string]any{"status": "pending"}, nil
	}
	args := map[string]any{"connection_id": connection, "name": "publish", "arguments": map[string]int{"b": 2, "a": 1}}
	inv := invocation(token, "thread", "ask", args)
	inv["operation"] = agentmcp.Propose
	if code := f.invokeAs(t, inv, nil); code != 401 {
		t.Fatal(code)
	}
	wrong := caller
	wrong.AppID = "other"
	if code := f.invokeAs(t, inv, &wrong); code != 404 {
		t.Fatal(code)
	}
	if code := f.invokeAs(t, inv, &caller); code != 200 || calls != 1 || !strings.Contains(resultText(t, f.inbox.messages[0]), "pending") {
		t.Fatal("proposal", code, calls)
	}
	for _, field := range []string{"approved", "decision", "resource", "endpoint_id", "access_token", "action_id"} {
		inv["id"] = field
		args[field] = "invalid"
		if code := f.invokeAs(t, inv, &caller); code != 200 || calls != 1 {
			t.Fatal("accepted override", field, code)
		}
		delete(args, field)
	}
}
