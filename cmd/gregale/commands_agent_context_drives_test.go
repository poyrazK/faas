package main_test

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/onebox-faas/faas/pkg/api"
)

// fakeContextDriveAPI answers the /v1/agent-contexts routes and keeps the
// create request.
type fakeContextDriveAPI struct {
	mu      sync.Mutex
	created api.CreateAgentContextRequest
	polls   int
}

func (f *fakeContextDriveAPI) serve(t *testing.T) *httptest.Server {
	v1 := 1
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		f.mu.Lock()
		defer f.mu.Unlock()
		switch r.Method + " " + r.URL.Path {
		case "POST /v1/agent-contexts":
			_ = json.NewDecoder(r.Body).Decode(&f.created)
			w.WriteHeader(http.StatusCreated)
			_ = json.NewEncoder(w).Encode(api.AgentContext{Name: f.created.Name, Sources: f.created.Sources, Refresh: "push"})
		case "GET /v1/agent-contexts":
			_ = json.NewEncoder(w).Encode(api.AgentContextDriveList{Contexts: []api.AgentContext{{Name: "shop", Sources: make([]api.AgentContextSource, 2),
				Latest: &api.AgentContextDriveVersion{Version: 1, Status: "building"}}}})
		case "GET /v1/agent-contexts/shop":
			_ = json.NewEncoder(w).Encode(api.AgentContext{Name: "shop", Refresh: "push", Sources: []api.AgentContextSource{
				{Name: "code", Kind: "git", Repository: "acme/shop", Ref: "main"},
				{Name: "deps", Kind: "deps", Command: "npm ci", In: "code", Lockfiles: []string{"package-lock.json"}}},
				Latest:    &api.AgentContextDriveVersion{Version: 1, Status: "building", Digest: strings.Repeat("ab", 32)},
				LastBuild: &api.AgentContextBuild{ID: "b-1", State: "resolved", Reason: "create", Version: &v1}})
		case "POST /v1/agent-contexts/shop/builds":
			w.WriteHeader(http.StatusAccepted)
			_ = json.NewEncoder(w).Encode(api.AgentContextBuild{ID: "b-2", State: "pending", Reason: "manual", RequestedAt: time.Now()})
		case "GET /v1/agent-contexts/shop/builds":
			f.polls++
			_ = json.NewEncoder(w).Encode(api.AgentContextBuildList{Builds: []api.AgentContextBuild{{ID: "b-2", State: "resolved", Reason: "manual", Version: &v1, Reused: true}}})
		case "GET /v1/agent-contexts/shop/versions":
			_ = json.NewEncoder(w).Encode(api.AgentContextDriveVersionList{Versions: []api.AgentContextDriveVersion{{Version: 1, Status: "building",
				Digest: strings.Repeat("cd", 32), Revisions: []api.AgentContextRevision{{Source: "code", Commit: strings.Repeat("e", 40)}, {Source: "docs", Package: "docs", PackageVersion: 3}}}}})
		case "DELETE /v1/agent-contexts/shop":
			w.WriteHeader(http.StatusNoContent)
		default:
			http.Error(w, r.Method+" "+r.URL.Path, http.StatusNotFound)
		}
	}))
	t.Cleanup(srv.Close)
	return srv
}

func TestAgentContextCreateAndFollow(t *testing.T) {
	f := &fakeContextDriveAPI{}
	srv := f.serve(t)
	code, out := runAgentContextCLI(t, srv, "agent", "context", "create", "shop", "--git", "acme/shop@main", "--deps", "npm ci",
		"--lockfile", "package-lock.json", "--package", "docs@live", "--deliver", "pr:agent/*", "--refresh", "manual")
	if code != 0 || !strings.Contains(out, "Created agent context shop") {
		t.Fatalf("create: %d %q", code, out)
	}
	c := f.created
	if c.Name != "shop" || len(c.Sources) != 3 || c.Sources[0].Repository != "acme/shop" || c.Sources[0].Ref != "main" ||
		c.Sources[1].Command != "npm ci" || c.Sources[2].Package != "docs@live" || c.Refresh != "manual" || c.Permissions.Deliveries[0] != "pr:agent/*" {
		t.Fatalf("create request = %+v", c)
	}
	for _, args := range [][]string{
		{"create", "shop"},
		{"create", "shop", "--git", "acme/shop"},
		{"create", "shop", "--deps", "npm ci"},
		{"create", "shop", "--git", "acme/shop@main", "--lockfile", "x.lock"},
		{"create"},
	} {
		if code, _ := runAgentContextCLI(t, srv, append([]string{"agent", "context"}, args...)...); code != 1 {
			t.Errorf("%v = %d; want 1", args, code)
		}
	}
	if code, out := runAgentContextCLI(t, srv, "agent", "context", "list"); code != 0 || !strings.Contains(out, "v1 building") {
		t.Fatalf("list: %d %q", code, out)
	}
	if code, out := runAgentContextCLI(t, srv, "agent", "context", "get", "shop"); code != 0 || !strings.Contains(out, "git acme/shop@main") ||
		!strings.Contains(out, `deps "npm ci" over code`) || !strings.Contains(out, "-> version 1") {
		t.Fatalf("get: %d %q", code, out)
	}
	if code, out := runAgentContextCLI(t, srv, "agent", "context", "build", "shop"); code != 0 || !strings.Contains(out, "resolved") ||
		!strings.Contains(out, "(reused)") || f.polls == 0 {
		t.Fatalf("build: %d %q", code, out)
	}
	if code, out := runAgentContextCLI(t, srv, "agent", "context", "versions", "shop"); code != 0 || !strings.Contains(out, "code=eeeeeeeeeeee") ||
		!strings.Contains(out, "docs=docs@3") {
		t.Fatalf("versions: %d %q", code, out)
	}
	if code, out := runAgentContextCLI(t, srv, "agent", "context", "rm", "shop"); code != 0 || !strings.Contains(out, "Deleted agent context shop") {
		t.Fatalf("rm: %d %q", code, out)
	}
}
