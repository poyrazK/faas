package agents_test

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/onebox-faas/faas/pkg/api"
	agentstore "github.com/onebox-faas/faas/pkg/state/agents"
)

func memoryResult(t *testing.T, text string) agentstore.Memory {
	t.Helper()
	var m agentstore.Memory
	if json.Unmarshal([]byte(text), &m) != nil || m.Version == "" || m.Key == "" || m.Scope == "" || m.UpdatedAt.IsZero() {
		t.Fatalf("invalid memory result %s", text)
	}
	return m
}

func TestAgentMemoryValidation(t *testing.T) {
	f := newHandoffFixture(t)
	for i, args := range []map[string]any{
		{"key": "key"},
		{"key": "invalid key", "value": true},
		{"key": "key", "scope": "account", "value": true},
		{"key": "key", "project_id": eventApp, "value": true},
		{"key": "key", "ttl": "1.5s", "value": true},
		{"key": "key", "ttl": "8761h", "value": true},
		{"key": "key", "if_version": "old", "value": true},
		{"key": "key", "value": strings.Repeat("a", api.AgentMemoryValueBytes)},
		{"key": "key", "value": "\x00"},
		{"key": "key", "value": json.Number("1e1500")},
	} {
		msg := f.call(t, "a", "remember", fmt.Sprintf("invalid-%d", i), args)
		if !strings.Contains(msg, "invalid") {
			t.Fatalf("%d %s", i, msg)
		}
	}
	for _, tc := range []struct {
		op   string
		args map[string]string
	}{
		{"forget", map[string]string{"key": "key"}},
		{"search_memory", map[string]string{"query": "  "}},
		{"search_memory", map[string]string{"query": strings.Repeat("x", api.AgentMemoryQueryBytes+1)}},
		{"recall", map[string]string{"key": "key", "thread": "other"}},
		{"list_memories", map[string]string{"after": "bad key"}},
	} {
		if msg := f.call(t, "a", tc.op, "invalid-"+tc.op+fmt.Sprint(len(tc.args["query"])), tc.args); !strings.Contains(msg, "invalid") {
			t.Fatal(msg)
		}
	}
	if msg := f.call(t, "a", "list_memories", "empty", map[string]string{}); msg != `{"memories":[]}` {
		t.Fatal(msg)
	}
	memoryResult(t, f.call(t, "a", "remember", "null", map[string]any{"key": "k", "value": nil}))
	if got := memoryResult(t, f.call(t, "a", "recall", "get", map[string]string{"key": "k"})); string(got.Value) != "null" {
		t.Fatal("JSON null lost")
	}
}

func TestAgentMemoryConcurrentUpdatesAndLimits(t *testing.T) {
	f := newHandoffFixture(t)
	ctx := context.Background()
	req := agentstore.MemoryRequest{Owner: agentstore.EventOwner{AccountID: callbackAccount, EndpointID: eventEndpoint, ThreadID: "source"},
		IssuedAt: f.now, CallID: "first", Operation: agentstore.Remember, Scope: "agent", Key: "k", Value: json.RawMessage("1")}
	original, err := f.store.AgentMemory(ctx, req)
	if err != nil {
		t.Fatal(err)
	}
	req.Value = json.RawMessage("2")
	if _, err := f.store.AgentMemory(ctx, req); !errors.Is(err, agentstore.ErrMemoryConflict) {
		t.Fatalf("changed call %v", err)
	}
	req.IfVersion = original[0].Version
	done := make(chan error, 2)
	for i := 0; i < 2; i++ {
		go func(in agentstore.MemoryRequest, i int) {
			in.CallID = fmt.Sprintf("update-%d", i)
			in.Owner.ThreadID = in.CallID
			_, err := f.store.AgentMemory(ctx, in)
			done <- err
		}(req, i)
	}
	a, b := <-done, <-done
	if !(a == nil && errors.Is(b, agentstore.ErrMemoryConflict) || b == nil && errors.Is(a, agentstore.ErrMemoryConflict)) {
		t.Fatalf("race %v %v", a, b)
	}
	f.sql(t, `INSERT INTO agent_memories(account_id,app_id,scope,memory_key,value)
        SELECT $1,$2,'agent','fill'||i,'true' FROM generate_series(1,$3::int) i`, callbackAccount, eventApp, api.AgentMemoriesPerAccount-1)
	req.Key, req.CallID, req.IfVersion = "extra", "full", ""
	var limit *agentstore.LimitError
	if _, err := f.store.AgentMemory(ctx, req); !errors.As(err, &limit) || limit.Limit != "AgentMemoriesPerAccount" {
		t.Fatal(err)
	}
	f.sql(t, `UPDATE agent_memories SET expires_at=clock_timestamp()-interval '1 minute' WHERE memory_key='fill1'`)
	after, err := f.store.AgentMemory(ctx, req)
	if err != nil {
		t.Fatal(err)
	}
	f.sql(t, `INSERT INTO agent_memory_calls(account_id,endpoint_id,thread_id,tool_call_id,request_hash,receipt)
        SELECT $1,$2,'other','bulk'||i,repeat('a',32)::bytea,'{}'::bytea FROM generate_series(1,$3::int) i`, callbackAccount, eventEndpoint, api.AgentMemoryWritesPerDay-3)
	if _, err := f.store.AgentMemory(ctx, req); err != nil {
		t.Fatal("replay over quota", err)
	}
	req.CallID, req.IfVersion = "over", after[0].Version
	if _, err := f.store.AgentMemory(ctx, req); !errors.As(err, &limit) || limit.Limit != "AgentMemoryWritesPerDay" {
		t.Fatal(err)
	}
}

func TestAgentMemoryLifecycle(t *testing.T) {
	f := newHandoffFixture(t)
	w := httptest.NewRecorder()
	f.h.Toolset(w, httptest.NewRequest("GET", "/", nil))
	for _, name := range []string{"remember", "recall", "list_memories", "search_memory", "forget"} {
		if strings.Count(w.Body.String(), `"name":"gregale_`+name+`"`) != 1 {
			t.Fatal(name)
		}
	}
	args := map[string]any{"key": "report/last", "value": map[string]any{"page": json.Number("9007199254740993")}, "ttl": "1h"}
	token, _ := f.issue(t, callbackAccount, api.CreateAgentCallbackRequest{EndpointID: eventEndpoint, ThreadID: "source"})
	inv := invocation(token, "source", "create", args)
	inv["operation"] = "gregale_remember"
	if code := f.invoke(t, inv); code != 401 {
		t.Fatalf("callback alone %d", code)
	}
	wrong := f.caller
	wrong.AppID = otherEventApp
	if code := f.invokeAs(t, inv, &wrong); code == 200 {
		t.Fatal("another app wrote memory")
	}
	first := f.call(t, "source", "remember", "create", args)
	created := memoryResult(t, first)
	if created.Scope != "thread" || created.Value != nil || created.ExpiresAt == nil || created.ExpiresAt.Sub(created.UpdatedAt) != time.Hour {
		t.Fatal(first)
	}
	f.now = f.now.Add(time.Second)
	if replay := f.call(t, "source", "remember", "create", args); replay != first || len(f.inbox.messages) != 1 {
		t.Fatalf("retry %s", replay)
	}
	key := map[string]string{"key": created.Key}
	got := memoryResult(t, f.call(t, "source", "recall", "get", key))
	if string(got.Value) != `{"page":9007199254740993}` || got.Version != created.Version {
		t.Fatalf("recall %+v", got)
	}
	if msg := f.call(t, "source", "remember", "duplicate", args); !strings.Contains(msg, "conflict") {
		t.Fatal(msg)
	}
	updated := memoryResult(t, f.call(t, "source", "remember", "update", map[string]any{"key": created.Key, "value": false, "if_version": created.Version}))
	if updated.Version == created.Version || updated.ExpiresAt != nil {
		t.Fatal("replacement must rotate version and clear expiry")
	}
	for _, op := range []string{"remember", "forget"} {
		stale := map[string]any{"key": created.Key, "if_version": created.Version}
		if op == "remember" {
			stale["value"] = "old"
		}
		if msg := f.call(t, "source", op, "stale-"+op, stale); !strings.Contains(msg, "conflict") {
			t.Fatal(msg)
		}
	}
	del := map[string]string{"key": created.Key, "if_version": updated.Version}
	removed := memoryResult(t, f.call(t, "source", "forget", "delete", del))
	if !removed.Forgotten || removed.Value != nil || removed.Version != updated.Version {
		t.Fatal("invalid delete receipt")
	}
	f.call(t, "source", "remember", "create", args)
	if msg := f.call(t, "source", "recall", "gone", key); !strings.Contains(msg, "No such memory") {
		t.Fatal("retry resurrected memory", msg)
	}
	third := memoryResult(t, f.call(t, "source", "remember", "again", args))
	f.call(t, "source", "forget", "delete", del)
	if got := memoryResult(t, f.call(t, "source", "recall", "latest", key)); got.Version != third.Version {
		t.Fatal("stale delete replay")
	}
	var receipts int
	if err := f.pool.QueryRow(context.Background(), `SELECT count(*) FROM agent_memory_calls WHERE convert_from(receipt,'UTF8')::jsonb ? 'value'`).Scan(&receipts); err != nil || receipts != 0 {
		t.Fatalf("receipt retained a value %d %v", receipts, err)
	}
	if code := f.revokeAs(t, f.caller, eventEndpoint, "source"); code >= 300 {
		t.Fatalf("revoke %d", code)
	}
	if code := f.invokeAs(t, inv, &f.caller); code != 404 {
		t.Fatalf("revoked grant %d", code)
	}
}

func TestAgentMemoryScopes(t *testing.T) {
	f := newHandoffFixture(t)
	key := map[string]string{"key": "status"}
	agent := map[string]string{"key": "status", "scope": "agent"}
	project := map[string]string{"key": "status", "scope": "project"}
	memoryResult(t, f.call(t, "a", "remember", "private", map[string]string{"key": "status", "value": "private"}))
	memoryResult(t, f.call(t, "a", "remember", "shared", map[string]string{"key": "status", "value": "shared", "scope": "agent"}))
	for _, msg := range []string{f.call(t, "b", "recall", "other-thread", key), f.receiveHandoff(t, "a", "recall", "other-app", key), f.receiveHandoff(t, "a", "recall", "other-agent", agent)} {
		if !strings.Contains(msg, "No such memory") {
			t.Fatal(msg)
		}
	}
	if got := memoryResult(t, f.call(t, "b", "recall", "sibling", agent)); string(got.Value) != `"shared"` {
		t.Fatal("missing app memory")
	}
	if got := memoryResult(t, f.call(t, "a", "recall", "original", key)); string(got.Value) != `"private"` {
		t.Fatal("thread memory shadowed")
	}
	if msg := f.call(t, "a", "recall", "absent-project", project); !strings.Contains(msg, "no available project") {
		t.Fatal(msg)
	}
	f.sql(t, `INSERT INTO orgs(slug,name) VALUES ('memory-team','Memory Team')`)
	f.sql(t, `INSERT INTO projects(account_id,org_id,slug) SELECT $1,id,p.slug FROM orgs CROSS JOIN (VALUES ('one'),('two')) p(slug) WHERE orgs.slug='memory-team'`, callbackAccount)
	f.sql(t, `UPDATE apps SET org_id=p.org_id,project_id=p.id,workload_name=apps.slug FROM projects p WHERE p.slug='one' AND apps.account_id=$1`, callbackAccount)
	m := memoryResult(t, f.call(t, "a", "remember", "team", map[string]string{"key": "status", "scope": "project", "value": "common"}))
	if got := memoryResult(t, f.receiveHandoff(t, "b", "recall", "peer", project)); got.Version != m.Version || string(got.Value) != `"common"` {
		t.Fatal("project read")
	}
	f.sql(t, `UPDATE apps SET project_id=(SELECT id FROM projects WHERE slug='two') WHERE id=$1`, otherEventApp)
	if msg := f.receiveHandoff(t, "b", "recall", "moved", project); !strings.Contains(msg, "No such memory") {
		t.Fatal("project leak", msg)
	}
	if msg := f.receiveHandoff(t, "b", "forget", "foreign", map[string]string{"scope": "project", "key": "status", "if_version": m.Version}); !strings.Contains(msg, "conflict") {
		t.Fatal(msg)
	}
	if got := memoryResult(t, f.call(t, "a", "recall", "still-present", project)); got.Version != m.Version {
		t.Fatal("removed foreign key")
	}
}

func TestAgentMemoryPaginationAndExpiry(t *testing.T) {
	f := newHandoffFixture(t)
	for i := 0; i < 7; i++ {
		k := fmt.Sprintf("Item%d", i)
		memoryResult(t, f.call(t, "a", "remember", k, map[string]any{"key": k, "value": "50%_off " + strings.Repeat(`"`, 490), "ttl": "2h"}))
	}
	f.sql(t, `UPDATE agent_memories SET expires_at=clock_timestamp()-interval '1 second' WHERE memory_key='Item2'`)
	for _, op := range []string{"list_memories", "search_memory"} {
		args := map[string]string{}
		if op == "search_memory" {
			args["query"] = "%_OFF"
		}
		var keys []string
		for i := 0; i < 8; i++ {
			msg := f.call(t, "a", op, fmt.Sprintf("%s-%d", op, i), args)
			var page struct {
				Memories []agentstore.Memory `json:"memories"`
				After    string              `json:"next_after"`
			}
			if json.Unmarshal([]byte(msg), &page) != nil || len(page.Memories) == 0 || len(page.Memories) > api.AgentMemoryPageSize {
				t.Fatal(msg)
			}
			for _, item := range page.Memories {
				if (op == "list_memories") != (item.Value == nil) {
					t.Fatal("wrong value projection")
				}
				keys = append(keys, item.Key)
			}
			if page.After == "" {
				break
			}
			if page.After != keys[len(keys)-1] {
				t.Fatalf("cursor %q", page.After)
			}
			args["after"] = page.After
		}
		if strings.Join(keys, ",") != "Item0,Item1,Item3,Item4,Item5,Item6" {
			t.Fatal(op, keys)
		}
	}
	if msg := f.call(t, "a", "search_memory", "miss", map[string]string{"query": "%NOT%"}); msg != `{"memories":[]}` {
		t.Fatal(msg)
	}
	if msg := f.call(t, "a", "search_memory", "hit", map[string]string{"query": "item4"}); !strings.Contains(msg, `"key":"Item4"`) {
		t.Fatal(msg)
	}
	if msg := f.call(t, "a", "recall", "expired", map[string]string{"key": "Item2"}); !strings.Contains(msg, "No such memory") {
		t.Fatal(msg)
	}
	f.sql(t, `UPDATE agent_memory_calls SET created_at=clock_timestamp()-interval '25 hours' WHERE tool_call_id='Item2'`)
	if err := f.store.SweepAgentMemories(context.Background()); err != nil {
		t.Fatal(err)
	}
	var entries, calls int
	if err := f.pool.QueryRow(context.Background(), `SELECT (SELECT count(*) FROM agent_memories),(SELECT count(*) FROM agent_memory_calls)`).Scan(&entries, &calls); err != nil || entries != 6 || calls != 6 {
		t.Fatalf("sweep %d %d %v", entries, calls, err)
	}
}
