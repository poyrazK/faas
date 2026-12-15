// adr: 20261116192126 — `gregale redis connect` sessions (amendment 6).
package apidserver_test

import (
	"encoding/json"
	"net/http"
	"slices"
	"strings"
	"testing"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/apid/apidserver"
)

// redisSessionFixture is a Pro account with interactive sessions on, a live
// app "web" and a cache "sessions"; bind decides whether web is bound.
func redisSessionFixture(t *testing.T, bind bool) apidserver.TestEnv {
	t.Helper()
	e := apidserver.SetupSecrets(t, api.PlanPro)
	apidserver.EnableAppTaskAPIForTest(&e)
	(*e.S()).WithInteractiveAppTasksEnabled(true).WithRedisReadOnlySessionsEnabled(true)
	apidserver.SeedAppTaskDeployment(t, e, "web")
	if rec := e.Do(t, "POST", "/v1/redis", api.CreateRedisCacheRequest{Name: "sessions", MemoryMB: 32}, nil); rec.Code != http.StatusCreated {
		t.Fatalf("create cache: %d %s", rec.Code, rec.Body.String())
	}
	if bind {
		if rec := e.Do(t, "POST", "/v1/redis/sessions/bindings", api.BindRedisCacheRequest{App: "web"}, nil); rec.Code != http.StatusOK {
			t.Fatalf("bind: %d %s", rec.Code, rec.Body.String())
		}
	}
	return e
}

func decodeRedisSession(t *testing.T, body []byte) api.RedisSessionResponse {
	t.Helper()
	var out api.RedisSessionResponse
	if err := json.Unmarshal(body, &out); err != nil {
		t.Fatalf("decode session: %v (%s)", err, body)
	}
	return out
}

// A deploy:write caller gets a full session: an interactive port-forward
// task of the bound app to the cache's address, with a one-time attach
// credential and a full attach record.
func TestRedisSessionFull(t *testing.T) {
	e := redisSessionFixture(t, true)
	rec := e.Do(t, "POST", "/v1/redis/sessions/sessions", api.CreateRedisSessionRequest{}, nil)
	if rec.Code != http.StatusAccepted {
		t.Fatalf("session: %d %s", rec.Code, rec.Body.String())
	}
	if rec.Header().Get("Cache-Control") != "no-store" {
		t.Fatalf("Cache-Control = %q, want no-store", rec.Header().Get("Cache-Control"))
	}
	got := decodeRedisSession(t, rec.Body.Bytes())
	addr := api.ManagedValkeyAddr("sessions")
	if got.Cache != "sessions" || got.App != "web" || got.ReadOnly || got.Address != addr ||
		!slices.Equal(got.Task.Command, []string{api.AppTaskPortForwardCommand, addr}) ||
		!got.Task.Interactive || got.Task.Attach == nil || got.Task.Attach.Token == "" ||
		got.Task.Attach.Path != api.AppTaskAttachPath("web", got.Task.ID) {
		t.Fatalf("session = %+v", got)
	}
	record, err := (*e.Store()).AppTaskAttachByTask(t.Context(), got.Task.ID)
	if err != nil || record.RedisReadOnly || record.TTY {
		t.Fatalf("attach record = %+v, %v; want a full non-tty session", record, err)
	}
}

// --read-only marks the attach record, which the service proxy reads.
func TestRedisSessionReadOnlyRequested(t *testing.T) {
	e := redisSessionFixture(t, true)
	rec := e.Do(t, "POST", "/v1/redis/sessions/sessions", api.CreateRedisSessionRequest{ReadOnly: true}, nil)
	if rec.Code != http.StatusAccepted {
		t.Fatalf("session: %d %s", rec.Code, rec.Body.String())
	}
	got := decodeRedisSession(t, rec.Body.Bytes())
	record, err := (*e.Store()).AppTaskAttachByTask(t.Context(), got.Task.ID)
	if !got.ReadOnly || err != nil || !record.RedisReadOnly {
		t.Fatalf("session read_only=%v record=%+v err=%v; want read-only", got.ReadOnly, record, err)
	}
	target, err := (*e.Store()).AppTaskAttachTarget(t.Context(), (*e.Acct()).ID, got.Task.AppID, got.Task.ID)
	if err != nil || !target.RedisReadOnly {
		t.Fatalf("attach target = %+v, %v; want read-only for the gateway", target, err)
	}
}

// An apps:read key may open a session, and it is always read-only, even
// when it asks for a full one. The same key still cannot start other tasks.
func TestRedisSessionReadKeyIsReadOnly(t *testing.T) {
	e := redisSessionFixture(t, true)
	plain, hash, err := api.GenerateAPIKey()
	if err != nil {
		t.Fatal(err)
	}
	if _, err := (*e.Store()).CreateAPIKey(t.Context(), (*e.Acct()).ID, hash, "read", []string{api.ScopeAppsRead}); err != nil {
		t.Fatal(err)
	}
	rec := e.DoAs(t, "POST", "/v1/redis/sessions/sessions", api.CreateRedisSessionRequest{ReadOnly: false}, nil, plain)
	if rec.Code != http.StatusAccepted {
		t.Fatalf("read-key session: %d %s", rec.Code, rec.Body.String())
	}
	got := decodeRedisSession(t, rec.Body.Bytes())
	record, err := (*e.Store()).AppTaskAttachByTask(t.Context(), got.Task.ID)
	if !got.ReadOnly || err != nil || !record.RedisReadOnly {
		t.Fatalf("read key got read_only=%v record=%+v err=%v; want read-only", got.ReadOnly, record, err)
	}
	other := e.DoAs(t, "POST", "/v1/apps/web/tasks", api.CreateAppTaskRequest{Command: []string{"sh"}, Interactive: true}, nil, plain)
	if other.Code != http.StatusForbidden {
		t.Fatalf("read key starting an app task = %d, want 403", other.Code)
	}
}

// The CLI ends a session whose attach failed through DELETE
// /v1/redis/{name}/sessions/{id}: a read key may end its read-only session
// but not a full one, and the route ends only session tasks of that cache.
func TestRedisSessionCancel(t *testing.T) {
	e := redisSessionFixture(t, true)
	plain, hash, err := api.GenerateAPIKey()
	if err != nil {
		t.Fatal(err)
	}
	if _, err := (*e.Store()).CreateAPIKey(t.Context(), (*e.Acct()).ID, hash, "read", []string{api.ScopeAppsRead}); err != nil {
		t.Fatal(err)
	}
	full := decodeRedisSession(t, e.Do(t, "POST", "/v1/redis/sessions/sessions", api.CreateRedisSessionRequest{}, nil).Body.Bytes())
	if rec := e.DoAs(t, "DELETE", "/v1/redis/sessions/sessions/"+full.Task.ID+"?app=web", nil, nil, plain); rec.Code != http.StatusForbidden {
		t.Fatalf("read key ending a full session: %d %s, want 403", rec.Code, rec.Body.String())
	}
	readOnly := decodeRedisSession(t, e.DoAs(t, "POST", "/v1/redis/sessions/sessions", api.CreateRedisSessionRequest{}, nil, plain).Body.Bytes())
	if rec := e.DoAs(t, "DELETE", "/v1/redis/sessions/sessions/"+readOnly.Task.ID+"?app=web", nil, nil, plain); rec.Code != http.StatusAccepted {
		t.Fatalf("read key ending its read-only session: %d %s", rec.Code, rec.Body.String())
	}
	if rec := e.Do(t, "DELETE", "/v1/redis/sessions/sessions/"+full.Task.ID+"?app=web", nil, nil); rec.Code != http.StatusAccepted {
		t.Fatalf("deploy key ending a full session: %d %s", rec.Code, rec.Body.String())
	}
	other := e.Do(t, "POST", "/v1/apps/web/tasks", api.CreateAppTaskRequest{Command: []string{"sh", "-c", "true"}}, nil)
	var task api.AppTaskResponse
	if err := json.Unmarshal(other.Body.Bytes(), &task); err != nil || task.ID == "" {
		t.Fatalf("start a batch task: %d %s", other.Code, other.Body.String())
	}
	if rec := e.Do(t, "DELETE", "/v1/redis/sessions/sessions/"+task.ID+"?app=web", nil, nil); rec.Code != http.StatusNotFound {
		t.Fatalf("ending a task that is not a session: %d %s, want 404", rec.Code, rec.Body.String())
	}
}

// With FAAS_REDIS_READ_ONLY_SESSIONS=0 (an installation whose nodes still
// run a service proxy that does not enforce read-only), --read-only is
// refused and a read key cannot open a session at all: such a node would let
// it write.
func TestRedisSessionReadOnlyGatedOff(t *testing.T) {
	e := redisSessionFixture(t, true)
	(*e.S()).WithRedisReadOnlySessionsEnabled(false)
	rec := e.Do(t, "POST", "/v1/redis/sessions/sessions", api.CreateRedisSessionRequest{ReadOnly: true}, nil)
	if rec.Code != http.StatusConflict || !strings.Contains(rec.Body.String(), "redis_read_only_unavailable") {
		t.Fatalf("--read-only while gated off: %d %s", rec.Code, rec.Body.String())
	}
	plain, hash, err := api.GenerateAPIKey()
	if err != nil {
		t.Fatal(err)
	}
	if _, err := (*e.Store()).CreateAPIKey(t.Context(), (*e.Acct()).ID, hash, "read", []string{api.ScopeAppsRead}); err != nil {
		t.Fatal(err)
	}
	if rec := e.DoAs(t, "POST", "/v1/redis/sessions/sessions", api.CreateRedisSessionRequest{}, nil, plain); rec.Code != http.StatusForbidden {
		t.Fatalf("read key while gated off: %d %s, want 403", rec.Code, rec.Body.String())
	}
	if rec := e.Do(t, "POST", "/v1/redis/sessions/sessions", api.CreateRedisSessionRequest{}, nil); rec.Code != http.StatusAccepted {
		t.Fatalf("full session while gated off: %d %s", rec.Code, rec.Body.String())
	}
}

// A cache with no binding for the environment, or an app that is not bound,
// is refused with the bind command to run.
func TestRedisSessionNeedsABinding(t *testing.T) {
	e := redisSessionFixture(t, false)
	for _, tc := range []struct {
		req  api.CreateRedisSessionRequest
		hint string
	}{
		{api.CreateRedisSessionRequest{}, "gregale redis bind sessions --app APP"},
		{api.CreateRedisSessionRequest{App: "web"}, "gregale redis bind sessions --app web"},
		{api.CreateRedisSessionRequest{Environment: "staging"}, "--environment staging"},
	} {
		rec := e.Do(t, "POST", "/v1/redis/sessions/sessions", tc.req, nil)
		if rec.Code != http.StatusConflict || !strings.Contains(rec.Body.String(), "redis_not_bound") || !strings.Contains(rec.Body.String(), tc.hint) {
			t.Fatalf("%+v: %d %s, want 409 redis_not_bound naming %q", tc.req, rec.Code, rec.Body.String(), tc.hint)
		}
	}
	if rec := e.Do(t, "POST", "/v1/redis/nope/sessions", api.CreateRedisSessionRequest{}, nil); rec.Code != http.StatusNotFound {
		t.Fatalf("unknown cache: %d %s", rec.Code, rec.Body.String())
	}
}
