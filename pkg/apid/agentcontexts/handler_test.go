package agentcontexts_test

import (
	"archive/tar"
	"bytes"
	"compress/gzip"
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/onebox-faas/faas/migrations"
	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/apid/agentcontexts"
	"github.com/onebox-faas/faas/pkg/db/pgtest"
	"github.com/onebox-faas/faas/pkg/state"
	store "github.com/onebox-faas/faas/pkg/state/agentcontexts"
)

const acctID = "11111111-1111-1111-1111-111111111111"

func server(t *testing.T, h *agentcontexts.Handler) *httptest.Server {
	t.Helper()
	acct := state.Account{ID: acctID, Plan: api.PlanPro}
	mux := http.NewServeMux()
	route := func(pattern string, fn func(http.ResponseWriter, *http.Request, state.Account)) {
		mux.HandleFunc(pattern, func(w http.ResponseWriter, r *http.Request) { fn(w, r, acct) })
	}
	route("GET /v1/agent-context-packages", h.List)
	route("GET /v1/agent-context-packages/{name}", h.Get)
	route("DELETE /v1/agent-context-packages/{name}", h.Delete)
	route("POST /v1/agent-context-packages/{name}/versions", h.Push)
	route("GET /v1/agent-context-packages/{name}/versions", h.Versions)
	route("GET /v1/agent-context-packages/{name}/versions/{version}", h.Version)
	route("PUT /v1/agent-context-packages/{name}/live", h.SetLive)
	route("POST /v1/agent-context-packages/{name}/rollback", h.Rollback)
	route("GET /v1/agent-context-packages/{name}/diff", h.Diff)
	route("GET /v1/agent-context-packages/{name}/usage", h.Usage)
	route("POST /v1/agent-context-packages/{name}/versions/{version}/resolve", h.Resolve)
	route("GET /v1/agent-context-packages/{name}/versions/{version}/index", h.Index)
	route("GET /v1/agent-context-packages/{name}/versions/{version}/files/{path...}", h.File)
	route("POST /v1/agent-context-packages/{name}/versions/{version}/search", h.Search)
	route("PUT /v1/agent-context-packages/{name}/git", h.PutGitSource)
	route("GET /v1/agent-context-packages/{name}/git", h.GetGitSource)
	route("DELETE /v1/agent-context-packages/{name}/git", h.DeleteGitSource)
	route("POST /v1/agent-context-packages/{name}/git/sync", h.SyncGitSource)
	route("PUT /v1/agent-context-packages/{name}/git/checks", h.PutChecks)
	route("GET /v1/agent-context-packages/{name}/git/checks", h.GetChecks)
	route("DELETE /v1/agent-context-packages/{name}/git/checks", h.DeleteChecks)
	route("GET /v1/agent-context-packages/{name}/git/checks/{id}", h.GetCheck)
	route("PUT /v1/agent-context-packages/{name}/semantic-search", h.PutSemanticSearch)
	route("GET /v1/agent-context-packages/{name}/semantic-search", h.GetSemanticSearch)
	route("DELETE /v1/agent-context-packages/{name}/semantic-search", h.DeleteSemanticSearch)
	route("GET /v1/agent-context-resolutions/{id}", h.Resolve)
	route("GET /v1/agent-context-resolutions/{id}/index", h.Index)
	route("GET /v1/agent-context-resolutions/{id}/files/{path...}", h.File)
	route("POST /v1/agent-context-resolutions/{id}/search", h.Search)
	route("GET /v1/agent-context-runs", h.ListRuns)
	route("GET /v1/agent-context-runs/{key}", h.GetRun)
	route("GET /v1/agent-context-runs/{key}/turns/{n}", h.GetTurn)
	route("GET /v1/agent-context-runs/{key}/diff", h.DiffRuns)
	route("POST /v1/agent-context-runs/{key}/outcome", h.SetOutcome)
	route("GET /v1/agent-context-bindings", h.ListBindings)
	route("PUT /v1/agent-context-bindings/{slug}/{integration}", h.PutBinding)
	route("DELETE /v1/agent-context-bindings/{slug}/{integration}", h.DeleteBinding)
	route("PUT /v1/agent-context-agent-bindings/{agent}", h.PutAgentBinding)
	route("DELETE /v1/agent-context-agent-bindings/{agent}", h.DeleteAgentBinding)
	route("POST /v1/agent-context-runs/{key}/needs", h.RecordNeed)
	route("GET /v1/agent-context-needs", h.ListNeeds)
	route("POST /v1/agent-context-needs/answer", h.AnswerNeeds)
	route("POST /v1/agent-context-needs/dismiss", h.DismissNeeds)
	route("POST /v1/agent-context-packages/{name}/proposals", h.Propose)
	route("GET /v1/agent-context-packages/{name}/proposals", h.ListProposals)
	route("GET /v1/agent-context-packages/{name}/proposals/{id}", h.Proposal)
	route("POST /v1/agent-context-packages/{name}/proposals/{id}/promote", h.PromoteProposal)
	route("POST /v1/agent-context-packages/{name}/proposals/{id}/discard", h.DiscardProposal)
	route("POST /v1/agent-context-packages/{name}/proposals/{id}/pull-request", h.OpenProposalPullRequest)
	route("POST /v1/agent-context-packages/{name}/proposals/{id}/redraft", h.RedraftProposal)
	route("POST /v1/agent-context-packages/{name}/suggestions", h.Suggest)
	route("GET /v1/agent-context-packages/{name}/suggestions/{id}", h.Suggestion)
	route("POST /v1/agent-context-packages/{name}/evaluations", h.CreateEvaluation)
	route("GET /v1/agent-context-packages/{name}/evaluations", h.ListEvaluations)
	route("GET /v1/agent-context-packages/{name}/evaluations/{id}", h.Evaluation)
	route("PUT /v1/agent-context-packages/{name}/tests", h.PutTests)
	route("GET /v1/agent-context-packages/{name}/tests", h.GetTests)
	route("DELETE /v1/agent-context-packages/{name}/tests", h.DeleteTests)
	route("GET /v1/agent-context-packages/{name}/tests/failures", h.ListFailedRuns)
	route("POST /v1/agent-context-packages/{name}/tests/tasks", h.AddTestTask)
	route("DELETE /v1/agent-context-packages/{name}/tests/tasks/{task}", h.RemoveTestTask)
	route("POST /v1/agent-context-packages/{name}/suites", h.CreateSuite)
	route("GET /v1/agent-context-packages/{name}/suites", h.ListSuites)
	route("GET /v1/agent-context-packages/{name}/suites/{id}", h.Suite)
	route("DELETE /v1/agent-context-packages/{name}/suites/{id}", h.CancelSuite)
	route("PUT /v1/agent-context-packages/{name}/canary", h.PutCanary)
	route("GET /v1/agent-context-packages/{name}/canary", h.Canary)
	route("DELETE /v1/agent-context-packages/{name}/canary", h.StopCanary)
	route("POST /v1/agent-contexts", h.CreateContext)
	route("GET /v1/agent-contexts", h.ListContexts)
	route("GET /v1/agent-contexts/{name}", h.GetContext)
	route("PATCH /v1/agent-contexts/{name}", h.PatchContext)
	route("DELETE /v1/agent-contexts/{name}", h.DeleteContext)
	route("POST /v1/agent-contexts/{name}/builds", h.RequestBuild)
	route("GET /v1/agent-contexts/{name}/builds", h.ListBuilds)
	route("GET /v1/agent-contexts/{name}/versions", h.ListContextVersions)
	srv := httptest.NewServer(mux)
	t.Cleanup(srv.Close)
	return srv
}

func openStore(t *testing.T) *store.Store {
	t.Helper()
	s, _ := openStoreWithPool(t)
	return s
}

func openStoreWithPool(t *testing.T) (*store.Store, *pgxpool.Pool) {
	t.Helper()
	pool := pgtest.Open(t)
	ctx := context.Background()
	if _, err := pool.Exec(ctx, `CREATE TABLE accounts (id uuid PRIMARY KEY, plan text NOT NULL DEFAULT 'pro');
		INSERT INTO accounts (id) VALUES ('`+acctID+`');
		CREATE TABLE apps (id uuid PRIMARY KEY, account_id uuid NOT NULL, slug text NOT NULL, status text NOT NULL DEFAULT 'running');
		CREATE TABLE outbound_integrations (id uuid PRIMARY KEY, account_id uuid, name text NOT NULL, ai_provider text);
		CREATE TABLE outbound_app_bindings (account_id uuid NOT NULL, app_id uuid NOT NULL, integration_id uuid NOT NULL,
			PRIMARY KEY (app_id, integration_id));
		CREATE TABLE agents (id uuid PRIMARY KEY, account_id uuid NOT NULL, name text NOT NULL, state text NOT NULL DEFAULT 'active');
		CREATE TABLE agent_runs (id uuid PRIMARY KEY, account_id uuid, agent_id uuid, state text NOT NULL DEFAULT 'queued', outcome_message text);
		CREATE TABLE github_installations (account_id uuid NOT NULL, installation_id bigint NOT NULL, sealed_at timestamptz NOT NULL DEFAULT now());`); err != nil {
		t.Fatal(err)
	}
	for _, name := range []string{"20261222214633100_agent_context_packages.sql", "20261224200337100_agent_context_git_sync.sql",
		"20261224200337200_agent_context_agent_bindings.sql", "20261226010000100_agent_context_checks.sql",
		"20261226020000100_agent_context_proposal_pull_requests.sql",
		"20261226020000200_agent_context_proposal_pull_requests_validate.sql",
		"20261226030000100_agent_context_semantic_search.sql", "20270101115416100_agent_context_suggestions.sql",
		"20270101115416200_agent_context_suggestion_fixes.sql",
		"20270102130000100_agent_context_saved_tests.sql", "20270102130000200_agent_context_automatic_suites.sql"} {
		raw, err := migrations.FS.ReadFile(name)
		if err != nil {
			t.Fatal(err)
		}
		up, _, _ := strings.Cut(string(raw), "-- +goose Down")
		if _, err := pool.Exec(ctx, up); err != nil {
			t.Fatalf("apply %s: %v", name, err)
		}
	}
	return store.New(pool), pool
}

func tgz(t *testing.T, files map[string]string) io.Reader {
	t.Helper()
	var buf bytes.Buffer
	zw := gzip.NewWriter(&buf)
	tw := tar.NewWriter(zw)
	for p, body := range files {
		tw.WriteHeader(&tar.Header{Name: p, Typeflag: tar.TypeReg, Mode: 0o644, Size: int64(len(body))})
		tw.Write([]byte(body))
	}
	tw.Close()
	zw.Close()
	return &buf
}

// reply is the part of a response the tests read; the body is already
// read and closed.
type reply struct {
	StatusCode int
	Header     http.Header
}

func do(t *testing.T, method, url string, body io.Reader, out any) (*reply, string) {
	t.Helper()
	return doRun(t, method, url, "", body, out)
}

// doRun is do with an X-Gregale-Context-Run header when run is set.
func doRun(t *testing.T, method, url, run string, body io.Reader, out any) (*reply, string) {
	t.Helper()
	req, _ := http.NewRequest(method, url, body)
	if run != "" {
		req.Header.Set(api.AgentContextRunHeader, run)
	}
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	raw, _ := io.ReadAll(resp.Body)
	if out != nil && resp.StatusCode < 300 {
		if err := json.Unmarshal(raw, out); err != nil {
			t.Fatalf("%s %s: %v: %s", method, url, err, raw)
		}
	}
	return &reply{StatusCode: resp.StatusCode, Header: resp.Header}, string(raw)
}

func TestHandlerLifecycle(t *testing.T) {
	srv := server(t, &agentcontexts.Handler{Store: openStore(t)})
	base := srv.URL + "/v1/agent-context-packages"

	var push api.AgentContextPushResult
	resp, body := do(t, "POST", base+"/base/versions?note=first", tgz(t, map[string]string{
		"instructions/style.md": "# Style\nShort sentences.\n", "knowledge/go.md": "Use errors.Is.\n"}), &push)
	if resp.StatusCode != http.StatusCreated || push.Version.Version != 1 || push.Version.Note != "first" {
		t.Fatalf("push base: %d %s", resp.StatusCode, body)
	}
	resp, body = do(t, "POST", base+"/frontend/versions", tgz(t, map[string]string{
		"context.yaml":         "requires: [base@live]\n",
		"instructions/ui.md":   "Use the Dialog component.\n",
		"knowledge/drawers.md": "Mobile navigation uses a drawer.\n",
	}), &push)
	if resp.StatusCode != http.StatusCreated {
		t.Fatalf("push frontend: %d %s", resp.StatusCode, body)
	}
	// Identical push: 200, not created.
	resp, _ = do(t, "POST", base+"/frontend/versions", tgz(t, map[string]string{
		"context.yaml":         "requires: [base@live]\n",
		"instructions/ui.md":   "Use the Dialog component.\n",
		"knowledge/drawers.md": "Mobile navigation uses a drawer.\n",
	}), &push)
	if resp.StatusCode != http.StatusOK || push.Created {
		t.Fatalf("identical push: %d %+v", resp.StatusCode, push)
	}

	// Refusals carry their codes.
	for _, tc := range []struct {
		url   string
		files map[string]string
		code  int
		want  string
	}{
		{base + "/Bad/versions", map[string]string{"a.md": "a"}, 400, api.CodeValidation},
		{base + "/p/versions", map[string]string{"a.bin": "\x00"}, 400, "agent_context_binary_file"},
		{base + "/p/versions", map[string]string{"a.md": "AWS_SECRET_ACCESS_KEY=AKIAIOSFODNN7EXAMPLQ\n"}, 422, "agent_context_secret_found"},
		{base + "/p/versions?live=maybe", map[string]string{"a.md": "a"}, 400, api.CodeValidation},
	} {
		resp, body := do(t, "POST", tc.url, tgz(t, tc.files), nil)
		if resp.StatusCode != tc.code || !strings.Contains(body, tc.want) {
			t.Errorf("%s: %d %s, want %d %s", tc.url, resp.StatusCode, body, tc.code, tc.want)
		}
	}

	var list api.AgentContextList
	if resp, _ := do(t, "GET", base, nil, &list); resp.StatusCode != 200 || len(list.Packages) != 2 {
		t.Fatalf("list = %+v", list)
	}
	var v api.AgentContextVersion
	if resp, _ := do(t, "GET", base+"/frontend/versions/live", nil, &v); resp.StatusCode != 200 || len(v.Files) != 2 {
		t.Fatalf("live version = %+v", v)
	}

	var res api.AgentContextResolution
	if resp, body := do(t, "POST", base+"/frontend/versions/live/resolve", nil, &res); resp.StatusCode != 200 || len(res.Files) != 4 {
		t.Fatalf("resolve: %d %s", resp.StatusCode, body)
	}
	var idx api.AgentContextIndex
	do(t, "GET", srv.URL+"/v1/agent-context-resolutions/"+res.ID+"/index", nil, &idx)
	if !strings.Contains(idx.Markdown, "`knowledge/go.md`") || idx.Resolution.ID != res.ID {
		t.Fatalf("index = %s", idx.Markdown)
	}
	resp, body = do(t, "GET", srv.URL+"/v1/agent-context-resolutions/"+res.ID+"/files/knowledge/go.md", nil, nil)
	if resp.StatusCode != 200 || body != "Use errors.Is.\n" || !strings.HasPrefix(resp.Header.Get("X-Gregale-Agent-Context"), "base@1;res=") ||
		resp.Header.Get("Content-Type") != "text/markdown; charset=utf-8" {
		t.Fatalf("file: %d %q %v", resp.StatusCode, body, resp.Header)
	}
	req, _ := http.NewRequest("GET", srv.URL+"/v1/agent-context-resolutions/"+res.ID+"/files/knowledge/go.md", nil)
	req.Header.Set("If-None-Match", resp.Header.Get("ETag"))
	r2, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	_ = r2.Body.Close()
	if r2.StatusCode != http.StatusNotModified {
		t.Fatalf("conditional read: %d", r2.StatusCode)
	}
	if resp, body := do(t, "GET", base+"/frontend/versions/1/files/nope.md", nil, nil); resp.StatusCode != 404 || !strings.Contains(body, "agent_context_not_found") {
		t.Fatalf("missing file: %d %s", resp.StatusCode, body)
	}
	var hits api.AgentContextSearchResult
	do(t, "POST", base+"/frontend/versions/live/search", strings.NewReader(`{"query":"drawer"}`), &hits)
	if len(hits.Hits) != 1 || hits.Hits[0].Path != "knowledge/drawers.md" || hits.ResolutionID != res.ID {
		t.Fatalf("search = %+v", hits)
	}

	// Version pointers.
	do(t, "POST", base+"/frontend/versions?live=true", tgz(t, map[string]string{"context.yaml": "requires: [base@1]\n", "instructions/ui.md": "v2"}), &push)
	var pkg api.AgentContextPackage
	if resp, _ := do(t, "POST", base+"/frontend/rollback", nil, &pkg); resp.StatusCode != 200 || *pkg.LiveVersion != 1 {
		t.Fatalf("rollback = %+v", pkg)
	}
	if resp, _ := do(t, "PUT", base+"/frontend/live", strings.NewReader(`{"version":2}`), &pkg); resp.StatusCode != 200 || *pkg.LiveVersion != 2 {
		t.Fatalf("live = %+v", pkg)
	}
	var d api.AgentContextDiff
	if do(t, "GET", base+"/frontend/diff?from=1", nil, &d); d.To != 2 || len(d.Removed) != 1 || len(d.Changed) != 1 || !d.ManifestChanged {
		t.Fatalf("diff = %+v", d)
	}
	if resp, body := do(t, "POST", base+"/base/rollback", nil, nil); resp.StatusCode != 409 || !strings.Contains(body, "agent_context_no_previous_version") {
		t.Fatalf("rollback without previous: %d %s", resp.StatusCode, body)
	}

	if resp, _ := do(t, "DELETE", base+"/frontend", nil, nil); resp.StatusCode != http.StatusNoContent {
		t.Fatalf("delete: %d", resp.StatusCode)
	}
	if resp, _ := do(t, "GET", srv.URL+"/v1/agent-context-resolutions/"+res.ID, nil, nil); resp.StatusCode != 404 {
		t.Fatalf("resolution of a deleted package: %d", resp.StatusCode)
	}
}

func TestHandlerWithoutStore(t *testing.T) {
	srv := server(t, &agentcontexts.Handler{})
	resp, body := do(t, "GET", srv.URL+"/v1/agent-context-packages", nil, nil)
	if resp.StatusCode != http.StatusServiceUnavailable || !strings.Contains(body, "agent_contexts_unavailable") {
		t.Fatalf("%d %s", resp.StatusCode, body)
	}
}
