package agents_test

// ADR-20261218143724 slice 4, against migrated Postgres: the mission
// channel's posts, reads, subscriptions and merged wake-ups.
import (
	"context"
	"encoding/json"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/state"
)

func (f *eventFixture) wakeups(t *testing.T, thread, call string) []string {
	t.Helper()
	var out []string
	for _, m := range f.inbox.messages {
		var v struct {
			Type  string `json:"type"`
			Group string `json:"group_id"`
			Call  string `json:"tool_call_id"`
			Text  string `json:"text"`
		}
		if json.Unmarshal(m.Data, &v) == nil && v.Type == "subscription_event" && v.Group == thread && v.Call == call {
			out = append(out, v.Text)
		}
	}
	return out
}

func TestMissionChannel(t *testing.T) {
	f := newMissionFixture(t)
	ctx := t.Context()
	released := true
	f.h.MissionChannelReleased = func(context.Context, state.Account, string) bool { return released }
	w := httptest.NewRecorder()
	f.h.Toolset(w, httptest.NewRequest("GET", "/", nil))
	for _, name := range []string{"mission_post", "mission_read", "mission_subscribe"} {
		if !strings.Contains(w.Body.String(), `"name":"gregale_`+name+`"`) {
			t.Fatal(name)
		}
	}
	if text := f.call(t, "root", "mission_post", "early", map[string]any{"topic": "findings", "body": map[string]any{"n": 1}}); !strings.Contains(text, "not in a mission") {
		t.Fatal(text)
	}
	mission(t, f.call(t, "root", "start_mission", "start", map[string]any{"title": "Audit", "budget_cents": 500}), "open")
	id := handoffID(t, f.call(t, "root", "handoff", "send", map[string]any{"agent": "other-app", "task": "audit"}), "pending")
	member := "handoff-" + id

	for call, args := range map[string]map[string]any{
		"bad-topic": {"topic": "Findings!", "body": 1},
		"no-body":   {"topic": "findings"},
		"big-body":  {"topic": "findings", "body": strings.Repeat("x", 2100)},
	} {
		if text := f.call(t, "root", "mission_post", call, args); !strings.HasPrefix(text, "invalid mission channel arguments") {
			t.Fatalf("%s: %s", call, text)
		}
	}
	sub := f.receiveHandoff(t, member, "mission_subscribe", "sub", map[string]any{"topic": "findings", "audience": "members"})
	if !strings.Contains(sub, `"subscribed":true`) || !strings.Contains(sub, `"after_seq":0`) {
		t.Fatalf("subscribe: %s", sub)
	}
	if text := f.call(t, "root", "mission_post", "wrong-audience", map[string]any{"topic": "findings", "audience": "organization", "body": 1}); !strings.Contains(text, "different audience") {
		t.Fatal(text)
	}
	first := f.call(t, "root", "mission_post", "p1", map[string]any{"topic": "findings", "body": map[string]any{"issue": "PCI scope"}, "artifacts": []string{"report.md"}})
	if !strings.Contains(first, `"seq":1`) || f.call(t, "root", "mission_post", "p1", map[string]any{"topic": "findings", "body": map[string]any{"issue": "PCI scope"}, "artifacts": []string{"report.md"}}) != first {
		t.Fatalf("post or replay: %s", first)
	}
	token, _ := f.issue(t, callbackAccount, api.CreateAgentCallbackRequest{EndpointID: eventEndpoint, ThreadID: "root"})
	inv := invocation(token, "root", "p1", map[string]any{"topic": "findings", "body": 2})
	inv["operation"] = "gregale_mission_post"
	if code := f.invokeAs(t, inv, &f.caller); code != 409 {
		t.Fatalf("conflicting replay: %d", code)
	}
	f.call(t, "root", "mission_post", "p2", map[string]any{"topic": "findings", "body": map[string]any{"issue": "logging"}})
	f.call(t, "root", "mission_post", "p3", map[string]any{"topic": "notes", "body": "other topic"})

	// Two posts on the topic wake the subscriber once, with the latest seq.
	if _, err := f.h.DeliverHandoffs(ctx); err != nil {
		t.Fatal(err)
	}
	if got := f.wakeups(t, member, "sub"); len(got) != 1 || !strings.Contains(got[0], `"type":"mission_post"`) || !strings.Contains(got[0], `"seq":2`) || strings.Contains(got[0], "PCI") {
		t.Fatalf("wake-ups: %v", got)
	}
	if _, err := f.h.DeliverHandoffs(ctx); err != nil {
		t.Fatal(err)
	}
	if got := f.wakeups(t, member, "sub"); len(got) != 1 {
		t.Fatalf("wake-up repeated: %v", got)
	}

	page := f.receiveHandoff(t, member, "mission_read", "read", map[string]any{"topic": "findings", "limit": 1})
	if !strings.Contains(page, `"issue":"PCI scope"`) || !strings.Contains(page, `"next_after_seq":1`) || !strings.Contains(page, `"untrusted":true`) {
		t.Fatalf("read: %s", page)
	}
	page = f.receiveHandoff(t, member, "mission_read", "read-2", map[string]any{"topic": "findings", "after_seq": 1})
	if !strings.Contains(page, `"issue":"logging"`) || strings.Contains(page, "next_after_seq") {
		t.Fatalf("read 2: %s", page)
	}
	if all := f.receiveHandoff(t, member, "mission_read", "all", map[string]any{}); !strings.Contains(all, "other topic") || !strings.Contains(all, `"app":"my-api"`) {
		t.Fatalf("read all: %s", all)
	}
	// The poster is not woken by its own posts.
	f.receiveHandoff(t, member, "mission_post", "self", map[string]any{"topic": "findings", "body": "ack"})
	if _, err := f.h.DeliverHandoffs(ctx); err != nil {
		t.Fatal(err)
	}
	if got := f.wakeups(t, member, "sub"); len(got) != 1 {
		t.Fatalf("self wake-up: %v", got)
	}
	if text := f.call(t, "outsider", "mission_read", "foreign", map[string]any{}); !strings.Contains(text, "not in a mission") {
		t.Fatal(text)
	}

	mission(t, f.call(t, "root", "finish_mission", "finish", map[string]any{}), "finished")
	if text := f.call(t, "root", "mission_post", "late", map[string]any{"topic": "findings", "body": 1}); !strings.Contains(text, "mission_closed") {
		t.Fatal(text)
	}
	if text := f.receiveHandoff(t, member, "mission_read", "after-close", map[string]any{"after_seq": 3}); !strings.Contains(text, `"body":"ack"`) {
		t.Fatalf("read after close: %s", text)
	}
	released = false
	if text := f.call(t, "root", "mission_read", "off", map[string]any{}); !strings.Contains(text, "not available") {
		t.Fatal(text)
	}
}
