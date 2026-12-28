package agents_test

// ADR-20261218143724 slice 2, against migrated Postgres: cards stored with
// deployments, the directory served from the live production release,
// gregale_find_agent, handoffs to a skill, and the owner routes.
import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/onebox-faas/faas/pkg/agentcard"
	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/state"
)

func testCard(t *testing.T, name string) []byte {
	t.Helper()
	body, err := agentcard.Validate(api.AgentCard{Name: name, Description: "Reviews payment-flow changes for PCI issues.", Skills: []api.AgentCardSkill{{
		ID: "review-diff", Description: "Review a diff and report findings.", Tags: []string{"payments"},
		InputSchema: json.RawMessage(`{"type":"object","required":["diff"],"properties":{"diff":{"type":"string"}}}`),
		Output:      &api.AgentSkillOutput{Publications: []string{"report"}},
	}}})
	if err != nil {
		t.Fatal(err)
	}
	return body
}

func TestAgentDirectoryAndSkillHandoff(t *testing.T) {
	f := newHandoffFixture(t)
	released := true
	f.h.DirectoryReleased = func(context.Context, state.Account, string) bool { return released }
	ctx := t.Context()
	w := httptest.NewRecorder()
	f.h.Toolset(w, httptest.NewRequest("GET", "/", nil))
	if !strings.Contains(w.Body.String(), `"name":"gregale_find_agent"`) {
		t.Fatal("find_agent not listed")
	}
	if text := f.call(t, "root", "find_agent", "empty", map[string]any{}); !strings.Contains(text, `"agents":[]`) {
		t.Fatalf("no cards yet: %s", text)
	}
	old, canary := "aaaaaaaa-0000-4000-8000-000000000001", "aaaaaaaa-0000-4000-8000-000000000002"
	f.sql(t, `INSERT INTO deployments (id, app_id, status, rootfs_key, image_digest) VALUES ($1, $2, 'live', 'k', 'sha256:test')`, old, otherEventApp)
	if err := f.store.SaveAgentCard(ctx, callbackAccount, otherEventApp, old, testCard(t, "Payments reviewer")); err != nil {
		t.Fatal(err)
	}
	if err := f.store.SaveAgentCard(ctx, callbackAccount, eventApp, old, testCard(t, "Wrong app")); err == nil {
		t.Fatal("a card stored against another app's deployment")
	}

	text := f.call(t, "root", "find_agent", "find", map[string]any{"query": "PCI"})
	if !strings.Contains(text, `"agent":"other-app"`) || !strings.Contains(text, `"id":"review-diff"`) || !strings.Contains(text, `"input_schema":true`) {
		t.Fatalf("find: %s", text)
	}
	if text := f.call(t, "root", "find_agent", "miss", map[string]any{"query": "kubernetes"}); !strings.Contains(text, `"agents":[]`) {
		t.Fatalf("miss: %s", text)
	}
	// The receiving agent does not find itself.
	if text := f.receiveHandoff(t, "self", "find_agent", "self", map[string]any{}); strings.Contains(text, "other-app") {
		t.Fatalf("self listed: %s", text)
	}
	if text := f.call(t, "root", "find_agent", "skill", map[string]any{"agent": "other-app", "skill": "review-diff"}); !strings.Contains(text, `"input_schema":{`) ||
		!strings.Contains(text, `"publications":["report"]`) {
		t.Fatalf("skill detail: %s", text)
	}

	for call, args := range map[string]map[string]any{
		"no-skill":  {"agent": "other-app", "task": "x", "skill": "deploy"},
		"bad-input": {"agent": "other-app", "task": "x", "skill": "review-diff", "context": map[string]any{"patch": "+1"}},
		"no-card":   {"agent": "my-api", "task": "x", "skill": "review-diff"},
	} {
		if text := f.call(t, "root", "handoff", call, args); !strings.HasPrefix(text, "invalid handoff arguments") {
			t.Fatalf("%s: %s", call, text)
		}
	}
	id := handoffID(t, f.call(t, "root", "handoff", "send", map[string]any{"agent": "other-app", "task": "review", "skill": "review-diff",
		"context": map[string]any{"diff": "+charge()"}}), "pending")
	if text := f.receiveHandoff(t, "handoff-"+id, "get_handoff", "look", map[string]string{"handoff_id": id}); !strings.Contains(text, `"skill":"review-diff"`) {
		t.Fatalf("receiver view: %s", text)
	}

	// A canary's card shows once it carries the release.
	f.sql(t, `INSERT INTO deployments (id, app_id, status, rootfs_key, image_digest, canary_total_steps, rollout_state, traffic_percent)
		VALUES ($1, $2, 'live', 'k', 'sha256:test', 4, 'rolling_out', 10)`, canary, otherEventApp)
	f.sql(t, `UPDATE deployments SET traffic_percent = 90 WHERE id = $1`, old)
	if err := f.store.SaveAgentCard(ctx, callbackAccount, otherEventApp, canary, testCard(t, "Reviewer v2")); err != nil {
		t.Fatal(err)
	}
	if text := f.call(t, "root", "find_agent", "during", map[string]any{"agent": "other-app"}); !strings.Contains(text, `"name":"Payments reviewer"`) {
		t.Fatalf("during canary: %s", text)
	}
	f.sql(t, `UPDATE deployments SET status = 'superseded', traffic_percent = 0 WHERE id = $1`, old)
	f.sql(t, `UPDATE deployments SET rollout_state = 'complete', traffic_percent = 100 WHERE id = $1`, canary)
	if text := f.call(t, "root", "find_agent", "after", map[string]any{"agent": "other-app"}); !strings.Contains(text, `"name":"Reviewer v2"`) {
		t.Fatalf("after canary: %s", text)
	}

	acct := f.caller.Account
	serve := func(fn func(http.ResponseWriter, *http.Request, state.Account), target, app string) *httptest.ResponseRecorder {
		r := httptest.NewRequest("GET", target, nil)
		r.SetPathValue("app", app)
		w := httptest.NewRecorder()
		fn(w, r, acct)
		return w
	}
	var list api.AgentDirectoryList
	if w := serve(f.h.ListDirectory, "/v1/agent-directory?q=payments", ""); w.Code != 200 || json.Unmarshal(w.Body.Bytes(), &list) != nil ||
		len(list.Items) != 1 || list.Items[0].App != "other-app" || list.Items[0].DeploymentID != canary {
		t.Fatalf("owner list: %d %s", w.Code, w.Body)
	}
	var one api.AgentDirectoryEntry
	if w := serve(f.h.GetDirectoryAgent, "/", "other-app"); w.Code != 200 || json.Unmarshal(w.Body.Bytes(), &one) != nil ||
		!strings.Contains(string(one.A2ACard), agentcard.ExtensionURI) || !strings.Contains(string(one.A2ACard), `"input_schema"`) {
		t.Fatalf("owner get: %d %s", w.Code, w.Body)
	}
	if w := serve(f.h.GetDirectoryAgent, "/", "my-api"); w.Code != 404 {
		t.Fatalf("no card: %d", w.Code)
	}

	released = false
	if text := f.call(t, "root", "find_agent", "off", map[string]any{}); !strings.Contains(text, "not available") {
		t.Fatal(text)
	}
	if text := f.call(t, "root", "handoff", "off-handoff", map[string]any{"agent": "other-app", "task": "x", "skill": "review-diff",
		"context": map[string]any{"diff": "+1"}}); !strings.Contains(text, "not available") {
		t.Fatal(text)
	}
}
