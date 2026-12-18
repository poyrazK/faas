//go:build !no_pg

package apidserver_test

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"os/exec"
	"reflect"
	"regexp"
	"slices"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5/pgtype"
	"github.com/modelcontextprotocol/go-sdk/mcp"
	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/apid/apidserver"
	"github.com/onebox-faas/faas/pkg/apihostingreceipt"
	"github.com/onebox-faas/faas/pkg/frameworkprofile"
	"github.com/onebox-faas/faas/pkg/githubd"
	"github.com/onebox-faas/faas/pkg/githubrepair"
	"github.com/onebox-faas/faas/pkg/githubscope"
	"github.com/onebox-faas/faas/pkg/mcpmanagement"
	"github.com/onebox-faas/faas/pkg/repairpatch"
	"github.com/onebox-faas/faas/pkg/routeprobe"
	"github.com/onebox-faas/faas/pkg/state"
	"github.com/onebox-faas/faas/pkg/state/sqlc"
	"github.com/onebox-faas/faas/pkg/wire"
)

func TestOpenExactPreviewReleaseFastAPI(t *testing.T) {
	testOpenExactPreviewReleaseFastAPI(t, "")
}

func TestSavedPreviewComparisonCanaryFastAPI(t *testing.T) {
	for _, scenario := range []string{"regression", "advance_and_abort"} {
		t.Run(scenario, func(t *testing.T) { testOpenExactPreviewReleaseFastAPI(t, scenario) })
	}
}

func testOpenExactPreviewReleaseFastAPI(t *testing.T, canaryScenario string) {
	fastAPI, cli := os.Getenv("GREGALE_TEST_PREVIEW_PRODUCTION_FASTAPI"), os.Getenv("GREGALE_TEST_PREVIEW_PRODUCTION_CLI")
	if fastAPI == "" || cli == "" {
		t.Skip("set the private FastAPI fixture URL and built CLI path")
	}
	ctx := t.Context()
	must := func(err error) {
		t.Helper()
		if err != nil {
			t.Fatal(err)
		}
	}
	e := apidserver.SetupPGHandler(t, api.PlanPro)
	store, account := state.NewPgStore(*e.Pool()), e.Acct().ID
	must(store.MarkAccountEmailVerified(ctx, account))
	customer := httptest.NewServer(*e.H())
	t.Cleanup(customer.Close)
	admin := api.NewClient(customer.URL, *e.Key())
	newKey := func(accountID string, extraScopes ...string) string {
		t.Helper()
		plain, hash, err := api.GenerateAPIKey()
		must(err)
		_, err = store.CreateAPIKey(ctx, accountID, hash, "preview-release-reader", append([]string{api.ScopeAgent, api.ScopeAppsRead}, extraScopes...))
		must(err)
		return plain
	}
	ownerKey := newKey(account)
	writerKey := newKey(account, api.ScopeDeployWrite)
	outsider, err := store.CreateAccount(ctx, "unrelated-preview-reader@example.test", api.PlanPro)
	must(err)
	must(store.MarkAccountEmailVerified(ctx, outsider.ID))
	outsiderKey := newKey(outsider.ID)
	parent, err := store.CreateApp(ctx, state.App{AccountID: account, Slug: "open-fastapi", Type: state.AppTypeApp,
		Status: state.AppActive, RAMMB: 128, Visibility: api.AppVisibilityPublic})
	must(err)
	const pr = 52
	slug, err := api.PRPreviewSlug(parent.Slug, pr)
	must(err)
	preview, err := store.CreateApp(ctx, state.App{AccountID: account, Slug: slug, Type: state.AppTypeApp,
		Status: state.AppActive, RAMMB: 128, PreviewOfSlug: parent.Slug, PreviewPrNumber: pr,
		PreviewPrState: state.PreviewPrStateOpen, RequireAuthn: true})
	must(err)
	must(store.UpsertGitHubInstall(ctx, state.GitHubInstall{AccountID: account, InstallationID: 77, DefaultBranch: "main",
		SealedToken: []byte("isolated-preview-fixture"), AuditGithubLogin: "fixture"}))
	must(store.UpsertGithubInstallBinding(ctx, state.GitHubBinding{AppID: parent.ID, AccountID: account,
		BindingID: "exact-preview", InstallID: 77, RepoID: 8, OwnerID: 6, RepoFullName: "octo/private-open-fastapi", ProductionBranch: "main"}))
	set := state.PRPreviewSet{InstallationID: 77, RepoFullName: "octo/private-open-fastapi", PRNumber: pr,
		RootAppID: preview.ID, MemberAppIDs: []string{preview.ID}}
	var guestCalls atomic.Int32
	var failCatalog atomic.Bool
	var nextPreview atomic.Pointer[state.App]
	var stagedTarget atomic.Pointer[state.Deployment]
	var stagedPredecessor atomic.Pointer[state.Deployment]
	var stagedCalls atomic.Int32
	var repairStagedID atomic.Pointer[string]
	var wrongStagedIdentity atomic.Bool
	gateway := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var check api.DeploymentResponseCheckRequest
		id := r.URL.Query().Get("deployment_id")
		next := nextPreview.Load()
		if err := json.NewDecoder(r.Body).Decode(&check); err != nil || check.Path != "/catalog" ||
			check.AppID != preview.ID && check.AppID != parent.ID && (next == nil || check.AppID != next.ID) ||
			!api.ValidDeploymentResponseCheckID(id) {
			t.Errorf("wrong preview response target: %+v (%v)", check, err)
			w.WriteHeader(http.StatusBadRequest)
			return
		}
		if check.AppID == parent.ID {
			target, predecessor := stagedTarget.Load(), stagedPredecessor.Load()
			if target == nil || predecessor == nil || id != target.ID || check.Trace {
				t.Errorf("wrong staged response target: %s %+v", id, check)
				w.WriteHeader(http.StatusBadRequest)
				return
			}
			if repair := repairStagedID.Load(); repair != nil && *repair == id {
				d, err := store.DeploymentByID(r.Context(), id)
				if err != nil || d.TrafficPercent != 0 {
					t.Errorf("repair staging probed a release with traffic: %+v (%v)", d, err)
					w.WriteHeader(http.StatusBadRequest)
					return
				}
			} else if _, err := store.UpdateDeploymentTraffic(r.Context(), target.ID, 100, predecessor.ID); !errors.Is(err, state.ErrStagedPreviewRouteRequired) {
				t.Errorf("in-flight request did not hold the candidate at zero traffic: %v", err)
				w.WriteHeader(http.StatusBadRequest)
				return
			}
			stagedCalls.Add(1)
		} else {
			guestCalls.Add(1)
		}
		method := check.Method
		if method == "" {
			method = http.MethodGet
		}
		req, err := http.NewRequestWithContext(r.Context(), method, fastAPI+"/"+id+check.Path, nil)
		if err != nil {
			t.Error(err)
			w.WriteHeader(http.StatusBadGateway)
			return
		}
		credential := "private-preview"
		if failCatalog.Load() {
			credential = "production-unavailable"
		}
		req.Header.Set("X-Fixture-Authorization", credential)
		response, err := http.DefaultClient.Do(req)
		if err != nil {
			t.Error(err)
			w.WriteHeader(http.StatusBadGateway)
			return
		}
		defer response.Body.Close()
		body, err := io.ReadAll(io.LimitReader(response.Body, api.DeploymentResponseCheckMaxBodyBytes))
		if err != nil {
			t.Error(err)
			w.WriteHeader(http.StatusBadGateway)
			return
		}
		out := api.DeploymentResponseCheckResult{AppID: check.AppID,
			DeploymentID: response.Header.Get(api.DeploymentIDHeader), HTTPStatus: response.StatusCode,
			Scope: api.DefaultEnvScope, ProjectID: check.ProjectID, InstanceID: id, Method: method, Body: string(body)}
		if check.AppID == parent.ID && wrongStagedIdentity.Load() {
			out.DeploymentID = stagedPredecessor.Load().ID
		}
		if check.Trace {
			out.Trace = &api.DeploymentResponseCheckTrace{RequestID: wire.NewRequestID(), TraceID: wire.NewTraceID(),
				FinishedAt: time.Now().UTC(), LatencyMS: 1}
			if log := response.Header.Get("X-Fixture-Runtime-Log"); log != "" {
				for _, line := range []struct{ trace, message string }{
					{out.Trace.TraceID, log},
					{wire.NewTraceID(), "different request runtime log"},
				} {
					if _, err := store.InsertLogEvent(r.Context(), state.LogEvent{
						OccurredAt: out.Trace.FinishedAt, AccountID: account, AppID: check.AppID, DeploymentID: id,
						TraceID: line.trace, Source: state.LogEventSourceRuntime, SourceEventID: line.trace,
						Level: "error", Message: line.message,
					}); err != nil {
						t.Error(err)
						w.WriteHeader(http.StatusBadGateway)
						return
					}
				}
			}
		}
		_ = json.NewEncoder(w).Encode(out)
	}))
	t.Cleanup(gateway.Close)
	(*e.S()).WithGatewaydControlURL(gateway.URL)

	deploy := func(set state.PRPreviewSet, commit, logLine string) (state.Deployment, state.Build) {
		t.Helper()
		set.CommitSHA = commit
		must(store.PutPRPreviewSet(ctx, set))
		dep, err := store.CreateDeployment(ctx, state.Deployment{AppID: set.RootAppID, PRNumber: set.PRNumber,
			Kind: state.DeploymentKindPreview, CommitSHA: commit, TrafficPercent: 100, TrafficPercentExplicit: true})
		must(err)
		build, err := store.CreateBuild(ctx, dep.ID, dep.Kind, 1, "")
		must(err)
		must(store.UpdateBuildStatus(ctx, build.ID, state.BuildRunning, "", true, false))
		must(store.UpdateBuildStatus(ctx, build.ID, state.BuildSucceeded, "", false, true))
		_, err = store.AppendDeploymentLog(ctx, dep.ID, "build", logLine)
		must(err)
		must(store.MarkDeploymentLive(ctx, dep.ID))
		return dep, build
	}
	verify := func(slug string, deployment state.Deployment) api.PreviewVerificationResponse {
		t.Helper()
		proof, err := admin.VerifyPreview(ctx, slug, api.PreviewVerificationRequest{ParentApp: parent.Slug,
			CommitSHA: deployment.CommitSHA, DeploymentID: deployment.ID, Path: "/catalog"})
		must(err)
		if !proof.Matches(slug, deployment.CommitSHA, deployment.ID) || proof.HTTPStatus != http.StatusOK || proof.CheckedPath != "/catalog" {
			t.Fatalf("verification did not come from the selected private deployment: %+v", proof)
		}
		return proof
	}
	bridge := httptest.NewUnstartedServer(nil)
	t.Cleanup(bridge.Close)
	mcpURL := "https://" + bridge.Listener.Addr().String() + "/mcp"
	bridge.Config.Handler, err = mcpmanagement.NewHTTPHandler(mcpmanagement.HTTPOptions{
		APIBase: customer.URL, ResourceURL: mcpURL, RedirectURIs: []string{"http://127.0.0.1/callback"},
		Hosted: true, AgentKeys: true, AllowWrites: true,
		Toolsets: []string{mcpmanagement.ToolsetCore, mcpmanagement.ToolsetDiagnose},
	})
	must(err)
	bridge.StartTLS()
	connectHosted := func(token string) *mcp.ClientSession {
		t.Helper()
		client := *bridge.Client()
		client.Transport = releasePreviewBearer{base: client.Transport, token: token}
		session, err := mcp.NewClient(&mcp.Implementation{Name: "exact-preview-fixture", Version: "1"}, nil).Connect(ctx,
			&mcp.StreamableClientTransport{Endpoint: mcpURL, HTTPClient: &client, DisableStandaloneSSE: true},
			&mcp.ClientSessionOptions{ProtocolVersion: api.MCPProtocolVersion})
		must(err)
		return session
	}
	callMCP := func(token, tool string, args map[string]any) ([]byte, bool) {
		t.Helper()
		session := connectHosted(token)
		defer func() { _ = session.Close() }()
		response, err := session.CallTool(ctx, &mcp.CallToolParams{Name: tool, Arguments: args})
		if err != nil && strings.Contains(err.Error(), "unknown tool") && token == ownerKey && tool == "gregale_check_preview_route_staged" {
			// Hosted read-only connections may hide mutation tools entirely.
			return []byte("null"), true
		}
		must(err)
		raw, err := json.Marshal(response.StructuredContent)
		must(err)
		return raw, response.IsError
	}
	openListed := func(session *mcp.ClientSession, link string) []byte {
		t.Helper()
		catalog, err := session.ListTools(ctx, nil)
		must(err)
		at := slices.IndexFunc(catalog.Tools, func(tool *mcp.Tool) bool { return tool.Title == "Open release" })
		if at < 0 {
			t.Fatal("fresh connection has no release URL entry point")
		}
		result, err := session.CallTool(ctx, &mcp.CallToolParams{
			Name: catalog.Tools[at].Name, Arguments: map[string]string{"url": link},
		})
		must(err)
		raw, err := json.Marshal(result.StructuredContent)
		must(err)
		if result.IsError {
			t.Fatalf("MCP could not open the release link: %s", raw)
		}
		return raw
	}
	openMCP := func(token, link string) []byte {
		t.Helper()
		session := connectHosted(token)
		defer func() { _ = session.Close() }()
		return openListed(session, link)
	}
	newCLIAt := func(base, token string, args ...string) *exec.Cmd {
		t.Helper()
		cmd := exec.CommandContext(ctx, cli, append([]string{"--non-interactive", "--json"}, args...)...)
		cmd.Dir = t.TempDir()
		cmd.Env = append(os.Environ(), "GREGALE_API_URL="+base, "GREGALE_TOKEN="+token, "XDG_STATE_HOME="+t.TempDir())
		return cmd
	}
	newCLI := func(token string, args ...string) *exec.Cmd {
		return newCLIAt(customer.URL, token, args...)
	}
	callCLI := func(token string, args ...string) ([]byte, error) {
		return newCLI(token, args...).CombinedOutput()
	}
	countCatalogRequests := func() int32 {
		t.Helper()
		req, err := http.NewRequestWithContext(ctx, http.MethodGet, fastAPI+"/fixture/catalog-requests", nil)
		must(err)
		response, err := http.DefaultClient.Do(req)
		must(err)
		defer response.Body.Close()
		var count struct {
			Count int32 `json:"count"`
		}
		must(json.NewDecoder(response.Body).Decode(&count))
		if response.StatusCode != http.StatusOK {
			t.Fatalf("could not count catalog requests: HTTP %d", response.StatusCode)
		}
		return count.Count
	}

	if canaryScenario == "" {
		failedCommit := strings.Repeat("f", 40)
		failedSet := set
		failedSet.CommitSHA = failedCommit
		must(store.PutPRPreviewSet(ctx, failedSet))
		failed, err := store.CreateDeployment(ctx, state.Deployment{
			AppID: preview.ID, PRNumber: pr, Kind: state.DeploymentKindPreview, CommitSHA: failedCommit,
		})
		must(err)
		build, err := store.CreateBuild(ctx, failed.ID, failed.Kind, 1, "")
		must(err)
		const failureLog = "FastAPI fixture could not install a build dependency"
		must(store.UpdateBuildStatus(ctx, build.ID, state.BuildRunning, "", true, false))
		must(store.UpdateBuildStatus(ctx, build.ID, state.BuildFailed, state.FailureUserError, false, true))
		_, err = store.AppendDeploymentLog(ctx, failed.ID, "build", failureLog)
		must(err)
		_, err = store.SetDeploymentFailed(ctx, failed.ID, api.CodeDeployFailed, failureLog)
		must(err)
		link := api.PreviewDeploymentReviewURL("gregale.dev", slug, failed.ID)
		hosted := openMCP(ownerKey, link)
		local, err := mcp.NewClient(&mcp.Implementation{Name: "local-release-fixture", Version: "1"}, nil).Connect(ctx,
			&mcp.CommandTransport{Command: newCLI(ownerKey, "mcp", "serve")}, nil)
		must(err)
		localResult := openListed(local, link)
		must(local.Close())

		var got, localGot api.ReleaseRebuildLookup
		must(json.Unmarshal(hosted, &got))
		must(json.Unmarshal(localResult, &localGot))
		p := got.Preview
		if p == nil || !reflect.DeepEqual(got, localGot) || p.DeploymentID != failed.ID || p.CommitSHA != failedCommit ||
			p.Status != string(state.DeployFailed) || p.BuildID != build.ID || p.BuildStatus != string(state.BuildFailed) ||
			p.BuildLogs == nil || !slices.Contains(p.BuildLogs.Lines, failureLog) || guestCalls.Load() != 0 {
			t.Fatalf("fresh MCP sessions did not diagnose the exact failed preview: hosted %s, local %s", hosted, localResult)
		}
		t.Log("Fresh hosted and local MCP catalogs opened the failed FastAPI deployment URL and returned its exact commit, build and failure log")
	}

	const firstLog, secondLog = "FastAPI build for preview A", "FastAPI build for preview B"
	first, firstBuild := deploy(set, strings.Repeat("a", 40), firstLog)
	firstProof := verify(slug, first)
	link := firstProof.ReviewURL
	liveCard := openMCP(writerKey, link)
	readOnlyCard := openMCP(ownerKey, link)
	var action struct {
		Inspect struct {
			Tool      string         `json:"tool"`
			Arguments map[string]any `json:"arguments"`
		} `json:"inspect_preview"`
	}
	must(json.Unmarshal(liveCard, &action))
	if action.Inspect.Tool != "gregale_inspect_preview" || action.Inspect.Arguments["url"] != link ||
		bytes.Contains(readOnlyCard, []byte(`"inspect_preview"`)) || guestCalls.Load() != 1 {
		t.Fatalf("opening the link did not present a permission-gated action without a probe: writer %s; reader %s", liveCard, readOnlyCard)
	}
	t.Logf("Preview route live snapshot: %s", liveCard)
	t.Logf("Preview route reader snapshot: %s", readOnlyCard)
	action.Inspect.Arguments["path"], action.Inspect.Arguments["method"], action.Inspect.Arguments["trace"] = "/catalog", "GET", true
	cliArgs := []string{"preview", "request", link, "--path", "/catalog", "--trace"}
	cliBody, err := callCLI(writerKey, cliArgs...)
	if err != nil {
		t.Fatalf("CLI could not request the exact dashboard preview: %s (%v)", cliBody, err)
	}
	mcpBody, failed := callMCP(writerKey, action.Inspect.Tool, action.Inspect.Arguments)
	if failed {
		t.Fatalf("hosted MCP could not request the exact dashboard preview: %s", mcpBody)
	}
	t.Logf("Preview route result snapshot: %s", mcpBody)
	var tracedRequests []api.PreviewRequestLookup
	for _, raw := range [][]byte{cliBody, mcpBody} {
		var result api.PreviewURLInspectionResult
		must(json.Unmarshal(raw, &result))
		var payload struct {
			Release string `json:"release"`
		}
		must(json.Unmarshal([]byte(result.Body), &payload))
		if result.DeploymentID != first.ID || result.CommitSHA != first.CommitSHA || result.Path != "/catalog" ||
			result.HTTPStatus != http.StatusOK || payload.Release != first.ID || result.Recheck.DeploymentID != first.ID ||
			result.Trace == nil || result.Trace.Status != "captured" || result.Trace.Lookup == nil ||
			result.Trace.Lookup.DeploymentID != first.ID {
			t.Fatalf("private response or trace did not come from preview A: %s", raw)
		}
		tracedRequests = append(tracedRequests, *result.Trace.Lookup)
	}
	if tracedRequests[0].RequestID == tracedRequests[1].RequestID || guestCalls.Load() != 3 {
		t.Fatal("the CLI and MCP checks did not each send one request to A")
	}
	for _, tc := range []struct {
		token  string
		url    string
		status int
	}{
		{ownerKey, link, http.StatusForbidden},
		{writerKey, strings.Replace(link, "https://gregale.dev/", "https://untrusted.example.test/", 1), http.StatusBadRequest},
		{writerKey, strings.Replace(link, "/"+slug+"/", "/pr-53-open-fastapi/", 1), http.StatusNotFound},
	} {
		_, err := api.NewClient(customer.URL, tc.token).InspectPreviewURL(ctx, api.PreviewURLInspection{URL: tc.url, Path: "/catalog"})
		var failure *api.APIError
		if !errors.As(err, &failure) || failure.Problem.Status != tc.status || guestCalls.Load() != 3 {
			t.Fatalf("dashboard route request wanted HTTP %d before probing, got %v with %d probes", tc.status, err, guestCalls.Load())
		}
	}

	failCatalog.Store(true)
	failedRequest, rejected := callMCP(writerKey, action.Inspect.Tool, action.Inspect.Arguments)
	failCatalog.Store(false)
	var captured api.PreviewURLInspectionResult
	must(json.Unmarshal(failedRequest, &captured))
	if rejected || captured.HTTPStatus != http.StatusServiceUnavailable || captured.DeploymentID != first.ID ||
		captured.CommitSHA != first.CommitSHA || !strings.Contains(captured.Body, first.ID) ||
		captured.Trace == nil || captured.Trace.Lookup == nil || captured.Trace.Status != "captured" {
		t.Fatalf("private FastAPI failure did not come from the selected release: %s", failedRequest)
	}
	evidenceLink := captured.Trace.EvidenceURL
	host, capturedLookup, err := api.ParsePreviewRequestEvidenceURL(evidenceLink)
	must(err)
	if host != "gregale.dev" || capturedLookup != *captured.Trace.Lookup || capturedLookup.DeploymentID != first.ID ||
		capturedLookup.RequestID != captured.Trace.RequestID || strings.Contains(evidenceLink, "/catalog") {
		t.Fatalf("captured link did not identify only the exact request: %s", evidenceLink)
	}
	t.Logf("Preview evidence link capture snapshot: %s", failedRequest)

	// Emulate a receipt written before per-deployment evidence was added.
	// A's proof must survive B replacing the current PR-level result.
	if _, err := (*e.Pool()).Exec(ctx, "update deployments set stage_state=stage_state-'preview_verification' where id=$1", first.ID); err != nil {
		t.Fatal(err)
	}
	second, secondBuild := deploy(set, strings.Repeat("b", 40), secondLog)
	must(store.MarkDeploymentSuperseded(ctx, first.ID))
	secondProof := verify(slug, second)
	beforeStale := guestCalls.Load()
	if beforeStale != 5 {
		t.Fatalf("expected five private GET requests, got %d", beforeStale)
	}
	beforeEvidence := countCatalogRequests()
	cliStale, err := callCLI(writerKey, cliArgs...)
	if err == nil || !bytes.Contains(cliStale, []byte("preview_request_unavailable")) {
		t.Fatalf("CLI did not stop at the retired release: %s (%v)", cliStale, err)
	}
	mcpStale, failed := callMCP(writerKey, action.Inspect.Tool, action.Inspect.Arguments)
	if !failed || !bytes.Contains(mcpStale, []byte("preview_request_unavailable")) {
		t.Fatalf("MCP did not stop at the retired release: %s", mcpStale)
	}
	t.Logf("Preview route retired snapshot: %s", mcpStale)
	_, err = admin.InspectPreviewURL(ctx, api.PreviewURLInspection{URL: link, Path: "/catalog"})
	var staleFailure *api.APIError
	if !errors.As(err, &staleFailure) || staleFailure.Problem.Status != http.StatusConflict || guestCalls.Load() != beforeStale {
		t.Fatalf("request to retired A did not stop before the gateway: %v with %d probes", err, guestCalls.Load())
	}
	for _, lookup := range tracedRequests {
		evidence, err := admin.GetPreviewRequestEvidence(ctx, lookup)
		must(err)
		if evidence.DeploymentID != first.ID || evidence.CommitSHA != first.CommitSHA || evidence.HTTPStatus != http.StatusOK {
			t.Fatalf("retained request evidence did not identify A: %+v", evidence)
		}
	}
	const evidenceTool = "gregale_get_preview_request_evidence"
	readEvidence := func(raw []byte) api.PreviewRequestEvidence {
		t.Helper()
		var evidence api.PreviewRequestEvidence
		must(json.Unmarshal(raw, &evidence))
		if evidence.PreviewRequestLookup != capturedLookup || evidence.TraceID != captured.Trace.TraceID ||
			evidence.CommitSHA != first.CommitSHA || evidence.HTTPStatus != http.StatusServiceUnavailable ||
			evidence.LogsStatus != "available" || len(evidence.Logs) != 1 ||
			!strings.Contains(evidence.Logs[0].Message, "Catalog unavailable") || strings.Contains(evidence.Logs[0].Message, "private@example.test") {
			t.Fatalf("wrong retained evidence: %s", raw)
		}
		return evidence
	}
	fromCLI, err := callCLI(ownerKey, "preview", "trace", evidenceLink)
	must(err)
	fromMCP, rejected := callMCP(ownerKey, evidenceTool, map[string]any{"url": evidenceLink})
	if rejected || !reflect.DeepEqual(readEvidence(fromCLI), readEvidence(fromMCP)) {
		t.Fatalf("fresh clients disagree on the original failure: CLI %s MCP %s", fromCLI, fromMCP)
	}
	pageRequest := func(target, accountID string) *httptest.ResponseRecorder {
		t.Helper()
		req := httptest.NewRequest(http.MethodGet, target, nil)
		req.Header.Set("Accept", "text/html")
		if accountID != "" {
			cookie, err := (*e.S()).IssueDashboardSession(req, accountID, false)
			must(err)
			req.AddCookie(&http.Cookie{Name: apidserver.SessionCookie, Value: cookie})
		}
		rec := httptest.NewRecorder()
		(*e.H()).ServeHTTP(rec, req)
		return rec
	}
	page := pageRequest(evidenceLink, account)
	html := page.Body.String()
	if page.Code != http.StatusOK || page.Header().Get("Cache-Control") != "no-store" ||
		!strings.Contains(html, "HTTP 503") || !strings.Contains(html, first.ID) || !strings.Contains(html, first.CommitSHA) ||
		!strings.Contains(html, captured.Trace.RequestID) || !strings.Contains(html, captured.Trace.TraceID) ||
		!strings.Contains(html, "Catalog unavailable") || !strings.Contains(html, "&lt;b&gt;Fixture log&lt;/b&gt;") ||
		strings.Contains(html, "private@example.test") || strings.Contains(html, "<b>Fixture log</b>") ||
		strings.Contains(html, second.ID) || strings.Contains(html, "different request runtime log") {
		t.Fatalf("signed-in dashboard returned incorrect evidence, status %d: %s", page.Code, html)
	}
	unauthorized := pageRequest(evidenceLink, outsider.ID)
	if (unauthorized.Code != http.StatusForbidden && unauthorized.Code != http.StatusNotFound) ||
		strings.Contains(unauthorized.Body.String(), "Catalog unavailable") {
		t.Fatalf("unrelated dashboard session read evidence: HTTP %d", unauthorized.Code)
	}
	linkURL, err := url.Parse(evidenceLink)
	must(err)
	signIn := pageRequest(evidenceLink, "")
	redirect, err := url.Parse(signIn.Header().Get("Location"))
	must(err)
	if signIn.Code != http.StatusFound || redirect.Query().Get("next") != linkURL.RequestURI() {
		t.Fatalf("sign-in lost the evidence link: %s", redirect)
	}
	if denied, err := callCLI(outsiderKey, "preview", "trace", evidenceLink); err == nil || bytes.Contains(denied, []byte("Catalog unavailable")) {
		t.Fatalf("unrelated CLI session read evidence: %s (%v)", denied, err)
	}
	if denied, rejected := callMCP(outsiderKey, evidenceTool, map[string]any{"url": evidenceLink}); !rejected || bytes.Contains(denied, []byte("Catalog unavailable")) {
		t.Fatalf("unrelated MCP session read evidence: %s", denied)
	}
	// An MCP connection can read the app and still lack its diagnostic consent.
	withoutConsent, err := mcpmanagement.NewServer(api.NewClient(customer.URL, ownerKey), mcpmanagement.Options{
		APIBase: customer.URL, Token: ownerKey, Toolsets: []string{mcpmanagement.ToolsetDiagnose},
		AllowedApps: map[string]string{parent.Slug: parent.ID}, Environments: &mcpmanagement.EnvironmentConsent{},
	})
	must(err)
	clientTransport, serverTransport := mcp.NewInMemoryTransports()
	serverSession, err := withoutConsent.Connect(ctx, serverTransport, nil)
	must(err)
	defer func() { _ = serverSession.Close() }()
	limited, err := mcp.NewClient(&mcp.Implementation{Name: "preview-without-diagnostic-consent", Version: "1"}, nil).Connect(ctx, clientTransport, nil)
	must(err)
	defer func() { _ = limited.Close() }()
	denied, err := limited.CallTool(ctx, &mcp.CallToolParams{Name: evidenceTool, Arguments: map[string]any{"url": evidenceLink}})
	must(err)
	deniedBody, err := json.Marshal(denied.StructuredContent)
	must(err)
	if !denied.IsError || !bytes.Contains(deniedBody, []byte("request_access_denied")) || bytes.Contains(deniedBody, []byte("Catalog unavailable")) {
		t.Fatalf("an MCP connection without diagnostic consent read evidence: %s", deniedBody)
	}
	for _, tc := range []struct {
		link       string
		allowedIDs []string
		status     int
	}{
		{strings.Replace(evidenceLink, first.ID, second.ID, 1), nil, http.StatusNotFound},
		{strings.Replace(evidenceLink, "https://gregale.dev/", "https://elsewhere.example.test/", 1), nil, http.StatusBadRequest},
		{evidenceLink, []string{preview.ID}, http.StatusForbidden},
	} {
		_, err := admin.GetPreviewRequestEvidenceByURL(ctx, api.PreviewRequestURLLookup{URL: tc.link, AllowedAppIDs: tc.allowedIDs})
		var failure *api.APIError
		if !errors.As(err, &failure) || failure.Problem.Status != tc.status {
			t.Fatalf("modified or unconsented evidence link wanted HTTP %d: %v", tc.status, err)
		}
	}
	if guestCalls.Load() != beforeStale {
		t.Fatalf("reading the retained failure sent another application request: %d", guestCalls.Load()-beforeStale)
	}
	if after := countCatalogRequests(); after != beforeEvidence {
		t.Fatalf("FastAPI handled %d new catalog requests while reopening evidence", after-beforeEvidence)
	}
	t.Log("FastAPI preview A HTTP 503 and redacted runtime log reopened in fresh CLI, hosted MCP, and the signed-in dashboard after B, with zero extra app requests")

	for _, tc := range []struct {
		deployment state.Deployment
		build      state.Build
		proof      api.PreviewVerificationResponse
		status     state.DeploymentStatus
		buildLog   string
	}{
		{first, firstBuild, firstProof, state.DeploySuperseded, firstLog},
		{second, secondBuild, secondProof, state.DeployLive, secondLog},
	} {
		cliRaw, err := callCLI(ownerKey, "release", "open", tc.proof.ReviewURL)
		if err != nil {
			t.Fatalf("CLI could not open the link: %s (%v)", cliRaw, err)
		}
		mcpRaw := openMCP(ownerKey, tc.proof.ReviewURL)
		var mcpResult, cliResult api.ReleaseRebuildLookup
		must(json.Unmarshal(mcpRaw, &mcpResult))
		must(json.Unmarshal(cliRaw, &cliResult))
		got := mcpResult.Preview
		if got == nil || !reflect.DeepEqual(mcpResult, cliResult) ||
			got.DeploymentID != tc.deployment.ID || got.CommitSHA != tc.deployment.CommitSHA ||
			got.BuildID != tc.build.ID || got.BuildStatus != string(state.BuildSucceeded) || got.Status != string(tc.status) ||
			!reflect.DeepEqual(got.Verification, &tc.proof) || got.BuildLogs == nil ||
			!reflect.DeepEqual(got.BuildLogs.Lines, []string{tc.buildLog}) {
			t.Fatalf("surfaces did not show the same exact preview: CLI %s; MCP %s", cliRaw, mcpRaw)
		}
		t.Logf("Exact preview %s snapshot: %s", tc.status, mcpRaw)
	}
	narrowed, err := admin.ResolveReleaseRebuild(ctx, firstProof.ReviewURL, "", []string{outsider.ID})
	must(err)
	if narrowed.Preview != nil || len(narrowed.Choices) != 0 {
		t.Fatalf("the preview escaped the app selection: %+v", narrowed)
	}
	wrongSlug := strings.Replace(firstProof.ReviewURL, "/"+slug+"/", "/pr-53-open-fastapi/", 1)
	wrong, err := admin.ResolveReleaseRebuild(ctx, wrongSlug, "", nil)
	must(err)
	if wrong.Preview != nil || len(wrong.Choices) != 0 {
		t.Fatalf("a mismatched preview slug returned a release: %+v", wrong)
	}
	deniedCLI, err := callCLI(outsiderKey, "release", "open", firstProof.ReviewURL)
	if err == nil {
		t.Fatalf("the unrelated CLI account was allowed to open the preview: %s", deniedCLI)
	}
	for _, raw := range [][]byte{deniedCLI, openMCP(outsiderKey, firstProof.ReviewURL)} {
		var denied struct {
			api.ReleaseRebuildLookup
			Status string `json:"status"`
		}
		must(json.Unmarshal(raw, &denied))
		if denied.Status != "not_found" || denied.Preview != nil || len(denied.Choices) != 0 ||
			strings.Contains(string(raw), first.CommitSHA) || strings.Contains(string(raw), firstLog) {
			t.Fatalf("the unrelated account received preview details: %s", raw)
		}
	}
	if guestCalls.Load() != beforeStale {
		t.Fatalf("opening a preview sent another application request: %d", guestCalls.Load())
	}

	const verifyRouteTool, comparisonTool = "gregale_verify_preview_route", "gregale_get_preview_route_comparison"
	targetRelease := secondProof.ReviewURL
	routeRequest := api.PreviewRouteVerification{EvidenceURL: evidenceLink, TargetURL: targetRelease, Path: "/catalog"}
	wrongRoute := routeRequest
	wrongRoute.Path = "/different"
	_, err = admin.VerifyPreviewRoute(ctx, wrongRoute)
	var different *api.APIError
	if !errors.As(err, &different) || different.Problem.Code != "preview_route_comparison_unavailable" || guestCalls.Load() != beforeStale {
		t.Fatalf("a different path reached the application: %v", err)
	}
	_, err = api.NewClient(customer.URL, ownerKey).VerifyPreviewRoute(ctx, routeRequest)
	if !errors.As(err, &different) || different.Problem.Status != http.StatusForbidden || guestCalls.Load() != beforeStale {
		t.Fatalf("a read-only connection ran the verification: %v", err)
	}
	comparisonRaw, rejected := callMCP(writerKey, verifyRouteTool, map[string]any{
		"evidence_url": evidenceLink, "target_url": targetRelease, "path": "/catalog",
	})
	var comparison api.PreviewRouteComparison
	must(json.Unmarshal(comparisonRaw, &comparison))
	if rejected || !comparison.Recovered || comparison.Before.PreviewRequestLookup != capturedLookup ||
		comparison.Before.HTTPStatus != http.StatusServiceUnavailable || comparison.Before.EvidenceURL != evidenceLink ||
		comparison.After.HTTPStatus != http.StatusOK || comparison.After.DeploymentID != second.ID ||
		comparison.Before.CommitSHA != first.CommitSHA || comparison.After.CommitSHA != second.CommitSHA ||
		guestCalls.Load() != beforeStale+1 || countCatalogRequests() != beforeEvidence+1 {
		t.Fatalf("comparison did not make one exact request to B: %s", comparisonRaw)
	}
	t.Logf("Preview route comparison target snapshot: %s", targetRelease)
	t.Logf("Preview route comparison result snapshot: %s", comparisonRaw)
	t.Logf("Preview route comparison retired release snapshot: %s", openMCP(writerKey, link))

	checkStore := githubd.NewPGWebhookDeliveryStore(*e.Pool())
	checkName := "gregale-preview / " + githubscope.Tag(githubscope.WithAccount(ctx, account))
	must(checkStore.SaveCheckRunID(ctx, "octo/private-open-fastapi", second.CommitSHA, checkName, 701))
	review := pageRequest(comparison.ComparisonURL, account)
	csrf := regexp.MustCompile(`name="csrf_token" value="([^"]+)"`).FindStringSubmatch(review.Body.String())
	if review.Code != http.StatusOK || len(csrf) != 2 || !strings.Contains(review.Body.String(), "Publish comparison to PR") {
		t.Fatalf("signed-in comparison did not expose publication approval: HTTP %d", review.Code)
	}
	approve := func(token string) *httptest.ResponseRecorder {
		t.Helper()
		req := httptest.NewRequest(http.MethodPost, comparison.ComparisonURL, strings.NewReader(url.Values{"csrf_token": {token}}.Encode()))
		req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
		session, err := (*e.S()).IssueDashboardSession(req, account, false)
		must(err)
		req.AddCookie(&http.Cookie{Name: apidserver.SessionCookie, Value: session})
		for _, cookie := range review.Result().Cookies() {
			req.AddCookie(cookie)
		}
		rec := httptest.NewRecorder()
		(*e.H()).ServeHTTP(rec, req)
		return rec
	}
	if invalid := approve("invalid"); invalid.Code != http.StatusBadRequest {
		t.Fatalf("publication accepted invalid CSRF: HTTP %d", invalid.Code)
	}
	if queued := approve(csrf[1]); queued.Code != http.StatusSeeOther {
		t.Fatalf("publication approval wanted a redirect, got HTTP %d %s", queued.Code, queued.Body.String())
	}
	queued, err := admin.GetPreviewRouteComparison(ctx, comparison.ComparisonURL, nil)
	must(err)
	if queued.Publication == nil || queued.Publication.Status != "queued" {
		t.Fatalf("approved comparison did not report its queue receipt: %+v", queued.Publication)
	}
	const stagedTool = "gregale_check_preview_route_staged"
	mergeSHA := strings.Repeat("d", 40)
	var repairFixture *savedPreviewRepairFixture
	if canaryScenario == "regression" {
		repairFixture = newSavedPreviewRepairFixture(t, set.RepoFullName)
		mergeSHA = repairFixture.failedCommit
	}
	_, err = store.RecordPreviewProductionMerge(ctx, state.PreviewProductionMerge{
		AppID: parent.ID, PreviewSlug: preview.Slug, InstallationID: set.InstallationID, RepositoryID: 8,
		Repository: set.RepoFullName, Branch: "main", PRNumber: pr, HeadSHA: second.CommitSHA, MergeSHA: mergeSHA,
	})
	must(err)
	waiting, err := admin.GetPreviewRouteComparison(ctx, comparison.ComparisonURL, nil)
	must(err)
	if waiting.Production == nil || waiting.Production.MergeCommitSHA != mergeSHA || waiting.Production.DeploymentID != "" {
		t.Fatalf("comparison lost the confirmed squash merge: %+v", waiting.Production)
	}
	baseSource := state.Deployment{AppID: parent.ID, Scope: api.DefaultEnvScope, CommitSHA: first.CommitSHA,
		RootfsKey: "fixture/rootfs.ext4", Kind: state.DeploymentKindImage, TrafficPercent: 100, TrafficPercentExplicit: true}
	if repairFixture != nil {
		baseSource.Kind, baseSource.CommitSHA = state.DeploymentKindGitHub, repairFixture.passingCommit
		baseSource.SourceURL = "github://" + set.RepoFullName + "@" + repairFixture.passingCommit
		baseSource.GitHubInstallationID, baseSource.GitHubSourceRef = set.InstallationID, "main"
	}
	base, err := store.CreateDeployment(ctx, baseSource)
	must(err)
	baseRootfs := "fixture/" + base.ID + ".ext4"
	must(store.SetDeploymentRootfs(ctx, base.ID, baseRootfs, baseRootfs, 4096))
	(*e.S()).WithRollbackArtifactVerifier(releasePreviewArtifactFixture{key: baseRootfs})
	must(store.MarkDeploymentLive(ctx, base.ID))
	stage := func(commit string) state.Deployment {
		t.Helper()
		raw, err := json.Marshal(state.StageState{StagedResponsePath: "/healthz", StagedPredecessorID: base.ID})
		must(err)
		d, err := store.CreateDeployment(ctx, state.Deployment{AppID: parent.ID, Scope: api.DefaultEnvScope, Kind: state.DeploymentKindGitHub,
			CommitSHA: commit, SourceURL: "github://" + set.RepoFullName + "@" + commit, GitHubInstallationID: set.InstallationID,
			GitHubSourceRef: "main", StageState: raw, RootfsKey: "fixture/rootfs.ext4", TrafficPercentExplicit: true})
		must(err)
		must(store.MarkDeploymentLive(ctx, d.ID))
		health, err := http.NewRequestWithContext(ctx, http.MethodGet, fastAPI+"/"+d.ID+"/healthz", nil)
		must(err)
		health.Header.Set("X-Fixture-Authorization", "private-preview")
		healthy, err := http.DefaultClient.Do(health)
		must(err)
		must(healthy.Body.Close())
		if healthy.StatusCode != http.StatusOK || healthy.Header.Get(api.DeploymentIDHeader) != d.ID {
			t.Fatalf("default health check did not answer on the candidate: HTTP %d", healthy.StatusCode)
		}
		receipt, err := apihostingreceipt.Encode(apihostingreceipt.Receipt{
			SchemaVersion: apihostingreceipt.SchemaVersion, AppID: parent.ID, DeploymentID: d.ID,
			Profile: frameworkprofile.Profile{Version: frameworkprofile.Version},
			Smoke: apihostingreceipt.SmokeResult{Status: apihostingreceipt.SmokeVerified, Path: "/healthz", DeploymentID: d.ID,
				StatusCode: healthy.StatusCode, Verification: apihostingreceipt.VerificationHTTPHealth, Authentication: apihostingreceipt.AuthenticationPlatformChallenge},
		})
		must(err)
		_, err = store.UpsertDeploymentHostingReceipt(ctx, d.ID, receipt)
		must(err)
		return d
	}
	candidate := stage(mergeSHA)
	stagedTarget.Store(&candidate)
	stagedPredecessor.Store(&base)
	catalogBeforeStage := countCatalogRequests()
	req := api.StagedPreviewRouteRequest{URL: comparison.ComparisonURL, Path: "/healthz", DeploymentID: candidate.ID}
	if _, err := admin.CheckStagedPreviewRoute(ctx, req); !errors.As(err, &different) || different.Problem.Status != http.StatusConflict {
		t.Fatalf("a different GET was accepted: %v", err)
	}
	req.Path = "/catalog"
	req.DeploymentID = base.ID
	if _, err := admin.CheckStagedPreviewRoute(ctx, req); !errors.As(err, &different) || different.Problem.Status != http.StatusConflict {
		t.Fatalf("the serving predecessor accepted the staged GET: %v", err)
	}
	if countCatalogRequests() != catalogBeforeStage {
		t.Fatal("an unconfirmed route or deployment reached FastAPI")
	}
	mcpArgs := map[string]any{"url": comparison.ComparisonURL, "path": "/catalog", "deployment_id": candidate.ID}
	if out, rejected := callMCP(ownerKey, stagedTool, mcpArgs); !rejected {
		t.Fatalf("read-only MCP connection ran the staged check: %s", out)
	}
	checkPage := pageRequest(comparison.ComparisonURL, account)
	if checkPage.Code != http.StatusOK || !strings.Contains(checkPage.Body.String(), "Check route on staged release") ||
		!strings.Contains(checkPage.Body.String(), candidate.ID) || strings.Contains(checkPage.Body.String(), "Review promotion") {
		t.Fatalf("staged route confirmation is unavailable: HTTP %d %s", checkPage.Code, checkPage.Body.String())
	}
	failCatalog.Store(true)
	stagedCSRF := regexp.MustCompile(`name="csrf_token" value="([^"]+)"`).FindStringSubmatch(checkPage.Body.String())
	if len(stagedCSRF) != 2 {
		t.Fatal("staged route confirmation has no CSRF token")
	}
	postStaged := func(token string) *httptest.ResponseRecorder {
		t.Helper()
		form := url.Values{"intent": {"check-staged-route"}, "deployment_id": {candidate.ID}, "path": {"/catalog"}, "csrf_token": {token}}
		req := httptest.NewRequest(http.MethodPost, comparison.ComparisonURL, strings.NewReader(form.Encode()))
		req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
		session, err := (*e.S()).IssueDashboardSession(req, account, false)
		must(err)
		req.AddCookie(&http.Cookie{Name: apidserver.SessionCookie, Value: session})
		for _, cookie := range checkPage.Result().Cookies() {
			req.AddCookie(cookie)
		}
		rec := httptest.NewRecorder()
		(*e.H()).ServeHTTP(rec, req)
		return rec
	}
	if invalid := postStaged("invalid"); invalid.Code != http.StatusBadRequest || stagedCalls.Load() != 0 {
		t.Fatalf("staged route accepted an invalid CSRF token: HTTP %d", invalid.Code)
	}
	if checked := postStaged(stagedCSRF[1]); checked.Code != http.StatusSeeOther || stagedCalls.Load() != 1 {
		t.Fatalf("staged route form did not check once and redirect: HTTP %d %s", checked.Code, checked.Body.String())
	}
	cliChecked, cliErr := callCLI(writerKey, "preview", "compare-route", comparison.ComparisonURL, "--check-staged", candidate.ID, "--path", "/catalog")
	var stageComparison api.PreviewRouteComparison
	must(json.Unmarshal(cliChecked, &stageComparison))
	if cliErr == nil || stageComparison.Production == nil || stageComparison.Production.Check == nil ||
		stageComparison.Production.Check.Status != api.StagedPreviewRouteFailed || stageComparison.Production.Check.HTTPStatus != http.StatusServiceUnavailable ||
		stageComparison.Production.PromotionReviewURL != "" {
		t.Fatalf("CLI did not hold promotion after HTTP 503: %s (%v)", cliChecked, cliErr)
	}
	if _, err := admin.PatchDeploymentTrafficIfServing(ctx, candidate.ID, 100, base.ID); !errors.As(err, &different) ||
		different.Problem.Code != "staged_preview_route_required" {
		t.Fatalf("production accepted a release with a failed catalog check: %v", err)
	}
	traffic, err := store.ReadReleaseReview(ctx, parent.ID, api.DefaultEnvScope)
	must(err)
	if !reflect.DeepEqual(traffic.ServingDeploymentIDs, []string{base.ID}) {
		t.Fatalf("production traffic changed after HTTP 503: %+v", traffic)
	}
	failedPage := pageRequest(comparison.ComparisonURL, account)
	if !strings.Contains(failedPage.Body.String(), "Route returned HTTP 503. Promotion is held.") ||
		strings.Contains(failedPage.Body.String(), "Review promotion") {
		t.Fatalf("the saved dashboard did not show a held release: %s", failedPage.Body.String())
	}
	failCatalog.Store(false)
	wrongStagedIdentity.Store(true)
	wrongIdentity, rejected := callMCP(writerKey, stagedTool, mcpArgs)
	must(json.Unmarshal(wrongIdentity, &stageComparison))
	if rejected || stageComparison.Production == nil || stageComparison.Production.Check == nil ||
		stageComparison.Production.Check.Status != api.StagedPreviewRouteUnavailable ||
		stageComparison.Production.PromotionReviewURL != "" {
		t.Fatalf("a response from a different release was accepted: %s", wrongIdentity)
	}
	wrongStagedIdentity.Store(false)
	passed, rejected := callMCP(writerKey, stagedTool, mcpArgs)
	must(json.Unmarshal(passed, &stageComparison))
	production := stageComparison.Production
	if rejected || production == nil || production.Check == nil || production.Check.Status != api.StagedPreviewRoutePassed ||
		production.Check.HTTPStatus != http.StatusOK || production.MergeCommitSHA != mergeSHA || production.DeploymentID != candidate.ID ||
		!strings.HasSuffix(production.PromotionReviewURL, api.ReleaseDashboardPath(candidate.ID)) || strings.Contains(string(passed), "/catalog") ||
		strings.Contains(string(passed), "Catalog ready") {
		t.Fatalf("hosted MCP lost the exact passing staged release: %s", passed)
	}
	fresh, err := callCLI(ownerKey, "preview", "compare-route", comparison.ComparisonURL)
	must(err)
	must(json.Unmarshal(fresh, &stageComparison))
	freshMCP, rejected := callMCP(ownerKey, comparisonTool, map[string]any{"url": comparison.ComparisonURL})
	var saved api.PreviewRouteComparison
	must(json.Unmarshal(freshMCP, &saved))
	passedPage := pageRequest(comparison.ComparisonURL, account)
	promotionPage := pageRequest(production.PromotionReviewURL, account)
	if rejected || !reflect.DeepEqual(production, saved.Production) || !reflect.DeepEqual(production, stageComparison.Production) ||
		!strings.Contains(passedPage.Body.String(), "Review promotion") || promotionPage.Code != http.StatusOK || stagedCalls.Load() != 4 ||
		countCatalogRequests() != catalogBeforeStage+4 {
		t.Fatalf("a fresh session lost the retained production check or sent another GET: %s", freshMCP)
	}
	resolved, err := store.DeploymentByID(ctx, candidate.ID)
	must(err)
	native := apihostingreceipt.StagedDeploymentResponse(api.DeploymentResponse{ID: resolved.ID, AppID: resolved.AppID,
		Status: string(resolved.Status), StageState: resolved.StageState, APIHostingReceipt: resolved.APIHostingReceipt})
	if native == nil || native.Path != "/healthz" || native.Status != "verified" || native.HTTPStatus != http.StatusOK {
		t.Fatal("checking the original route overwrote the configured health receipt")
	}
	if canaryScenario != "" {
		callRolloutCLI := func(args ...string) ([]byte, error) {
			out, err := newCLI(*e.Key(), args...).Output()
			var exit *exec.ExitError
			if errors.As(err, &exit) {
				out = append(out, exit.Stderr...)
			}
			return out, err
		}
		if !strings.Contains(passedPage.Body.String(), "Start balanced rollout at 1%") {
			t.Fatal("saved comparison did not expose balanced rollout review")
		}
		must(store.StampSafeReleaseWorkerLease(ctx, 10*time.Minute))
		decoy := true
		var failedRequestID, failedRuntimeLog string
		pathProbe := func(probeCtx context.Context, id, path string, capture bool) (routeprobe.ServingResult, error) {
			credential := "production"
			if id == candidate.ID && canaryScenario == "regression" {
				credential = "production-unavailable"
			}
			req, err := http.NewRequestWithContext(probeCtx, http.MethodGet, fastAPI+"/"+id+path, nil)
			if err != nil {
				return routeprobe.ServingResult{}, err
			}
			req.Header.Set("X-Fixture-Authorization", credential)
			observed, err := http.DefaultClient.Do(req)
			if err != nil {
				return routeprobe.ServingResult{}, err
			}
			defer observed.Body.Close()
			result := routeprobe.ServingResult{URL: "https://" + parent.Slug + ".gregale.app" + path,
				DeploymentID: observed.Header.Get(api.DeploymentIDHeader), HTTPStatus: observed.StatusCode}
			if capture && result.DeploymentID == id && result.HTTPStatus == http.StatusServiceUnavailable {
				failedRequestID = wire.NewRequestID()
				failedRuntimeLog = observed.Header.Get("X-Fixture-Runtime-Log")
				result.RequestID = failedRequestID
			}
			return result, nil
		}
		(*e.S()).WithRouteProbes(savedPreviewCanaryProbe{status: func(probeCtx context.Context, expected, path string) (int, bool, error) {
			id := expected
			if expected == candidate.ID && decoy {
				id = base.ID
				decoy = false
			}
			result, err := pathProbe(probeCtx, id, path, false)
			return result.HTTPStatus, result.DeploymentID == expected, err
		}, comparison: func(probeCtx context.Context, id, path string) (routeprobe.ServingResult, error) {
			return pathProbe(probeCtx, id, path, true)
		}})
		servingProbe := func(probeCtx context.Context, _, _, path string) (routeprobe.ServingResult, error) {
			current, err := store.ReadReleaseReview(probeCtx, parent.ID, api.DefaultEnvScope)
			if err != nil {
				return routeprobe.ServingResult{}, fmt.Errorf("read current release: %w", err)
			}
			if len(current.ServingDeploymentIDs) != 1 {
				return routeprobe.ServingResult{}, fmt.Errorf("expected one serving deployment, got %+v", current)
			}
			return pathProbe(probeCtx, current.ServingDeploymentIDs[0], path, false)
		}
		planArgs := map[string]any{"app": parent.Slug, "reason": "Canary the checked catalog route",
			"preview_comparison_url": comparison.ComparisonURL, "preview_route_path": "/catalog", "rollout": "balanced"}
		if plan, rejected := callMCP(writerKey, "gregale_plan_promotion", planArgs); rejected || !strings.Contains(string(plan), "1%") ||
			!strings.Contains(string(plan), candidate.ID) {
			t.Fatalf("MCP could not review the 1%% rollout: %s", plan)
		}
		args := []string{"release", "traffic", "promote", "--from-preview-comparison", comparison.ComparisonURL, "--path", "/catalog", "--rollout", "balanced", "--yes"}
		var started api.PreviewRouteComparison
		if canaryScenario == "regression" {
			committed := make(chan string, 1)
			interrupted := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				if r.Method != http.MethodPatch || r.URL.Path != "/v1/deployments/"+candidate.ID+"/traffic" {
					(*e.H()).ServeHTTP(w, r)
					return
				}
				rec := httptest.NewRecorder()
				(*e.H()).ServeHTTP(rec, r)
				if rec.Code != http.StatusOK {
					t.Errorf("start failed with HTTP %d: %s", rec.Code, rec.Body.String())
					w.WriteHeader(rec.Code)
					return
				}
				committed <- r.Header.Get(api.DeploymentPromotionAttemptHeader)
				<-r.Context().Done()
			}))
			defer interrupted.Close()
			cmd := newCLIAt(interrupted.URL, *e.Key(), args...)
			must(cmd.Start())
			stopped := make(chan error, 1)
			go func() { stopped <- cmd.Wait() }()
			var pendingAttempt string
			select {
			case pendingAttempt = <-committed:
				must(cmd.Process.Kill())
				<-stopped
			case err := <-stopped:
				t.Fatalf("issuing CLI exited before the rollout committed: %v", err)
			case <-time.After(20 * time.Second):
				_ = cmd.Process.Kill()
				<-stopped
				t.Fatal("issuing CLI did not reach the committed rollout")
			}
			recovered, err := callRolloutCLI("rollouts", "status", parent.Slug)
			must(err)
			var discovered api.ActiveProductionRollout
			must(json.Unmarshal(recovered, &discovered))
			if discovered.PromotionAttemptID != pendingAttempt || discovered.DeploymentID != candidate.ID ||
				discovered.Comparison == nil || discovered.Comparison.PreviewComparisonURL != comparison.ComparisonURL {
				t.Fatalf("app-only status did not recover the disconnected rollout: %s", recovered)
			}
			started, err = admin.GetPreviewRouteComparison(ctx, comparison.ComparisonURL, nil)
			must(err)
		} else {
			out, err := callRolloutCLI(args...)
			if err != nil {
				t.Fatalf("CLI could not start the balanced rollout: %s (%v)", out, err)
			}
			must(json.Unmarshal(out, &started))
		}
		active := started.Production
		if active == nil || active.SavedRollout == nil || active.Promotion == nil || active.SavedRollout.Rollout.TrafficPercent != 1 ||
			active.DeploymentID != candidate.ID || active.Promotion.ExpectedServingDeploymentID != base.ID ||
			active.SavedRollout.Rollout.Check == nil || active.SavedRollout.Rollout.Check.Status != api.PromotionServingPending {
			t.Fatalf("start did not preserve the exact 1%% canary and its predecessor: %+v", active)
		}
		attempt := active.Promotion.AttemptID
		type toolReference struct {
			Tool      string         `json:"tool"`
			Arguments map[string]any `json:"arguments"`
		}
		type activeMCPResult struct {
			api.ActiveProductionRollout
			Lookup            *toolReference `json:"lookup"`
			AdvancePlan       *toolReference `json:"advance_plan"`
			AbortPlan         *toolReference `json:"abort_plan"`
			LastOutcomeLookup *toolReference `json:"last_outcome_lookup"`
		}
		readActiveMCP := func(key string) activeMCPResult {
			t.Helper()
			raw, denied := callMCP(key, "gregale_get_active_rollout", map[string]any{"app": parent.Slug})
			if denied {
				t.Fatalf("hosted MCP could not discover the rollout from its app: %s", raw)
			}
			var found activeMCPResult
			must(json.Unmarshal(raw, &found))
			return found
		}
		found := readActiveMCP(writerKey)
		if found.PromotionAttemptID != attempt || found.DeploymentID != candidate.ID ||
			found.Comparison == nil || !found.Comparison.SavedPreview || found.Comparison.Path != "/catalog" ||
			found.Comparison.Rollout == nil || found.Comparison.Rollout.TrafficPercent != 1 ||
			found.Lookup == nil || found.Lookup.Tool != comparisonTool || found.Lookup.Arguments["url"] != comparison.ComparisonURL ||
			found.AbortPlan == nil || found.AbortPlan.Arguments["preview_comparison_url"] != comparison.ComparisonURL || found.AdvancePlan != nil {
			t.Fatalf("app-only MCP status lost the saved route, hold or controls: %+v", found)
		}
		appPageURL := "https://gregale.dev/dashboard/apps/" + parent.Slug
		appPage := pageRequest(appPageURL, account)
		if html := appPage.Body.String(); appPage.Code != http.StatusOK || !strings.Contains(html, "Active production rollout") ||
			!strings.Contains(html, "Review saved preview rollout") || !strings.Contains(html, candidate.ID) || !strings.Contains(html, "1%") {
			t.Fatalf("dashboard did not show the active saved rollout: HTTP %d %s", appPage.Code, html)
		}
		var watchResult chan error
		var watchOutput bytes.Buffer
		if canaryScenario == "regression" {
			pinned := make(chan struct{}, 1)
			watchAPI := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				if r.URL.Path == "/v1/deployments/"+candidate.ID+"/timeline" {
					select {
					case pinned <- struct{}{}:
					default:
					}
				}
				(*e.H()).ServeHTTP(w, r)
			}))
			t.Cleanup(watchAPI.Close)
			watch := newCLIAt(watchAPI.URL, *e.Key(), "rollouts", "status", parent.Slug, "--wait")
			watch.Stdout, watch.Stderr = &watchOutput, &watchOutput
			must(watch.Start())
			t.Cleanup(func() { _ = watch.Process.Kill() })
			watchResult = make(chan error, 1)
			go func() { watchResult <- watch.Wait() }()
			select {
			case <-pinned:
			case err := <-watchResult:
				t.Fatalf("wait stopped before following the selected release: %v %s", err, watchOutput.String())
			case <-time.After(15 * time.Second):
				t.Fatal("app-only wait did not follow the selected release")
			}
		}
		runVerifier := func() {
			t.Helper()
			_, err := (*e.Pool()).Exec(ctx, "update deployment_promotion_receipts set production_verify_after = clock_timestamp() where app_id=$1 and attempt_id=$2", parent.ID, attempt)
			must(err)
			(*e.S()).RunReleaseRouteCheckPass(ctx, servingProbe)
		}
		runVerifier()
		_, err = admin.AdvanceCanary(ctx, candidate.ID, 0)
		if decoy || !errors.As(err, &different) || different.Problem.Code != "comparison_canary_held" {
			t.Fatalf("HTTP 200 from the predecessor advanced or skipped the candidate check: %v", err)
		}
		runVerifier()
		latest, err := admin.GetPreviewRouteComparison(ctx, comparison.ComparisonURL, nil)
		must(err)
		check := latest.Production.SavedRollout.Rollout.Check
		if check == nil || check.Candidate == nil || check.Candidate.ObservedDeploymentID != candidate.ID ||
			check.Predecessor == nil || check.Predecessor.ObservedDeploymentID != base.ID {
			t.Fatalf("lost the attributed canary observations: %+v", check)
		}
		var delivery *savedPreviewDeliveryFixture
		var abortCheckGeneration int64
		if canaryScenario == "regression" {
			if check.Candidate.HTTPStatus != http.StatusServiceUnavailable || latest.Production.SavedRollout.Rollout.TrafficPercent != 1 ||
				check.Candidate.RequestID != failedRequestID || !api.ValidPromotionServingRequestID(failedRequestID) || failedRuntimeLog == "" {
				t.Fatalf("candidate failure was not retained at the canary gate: %+v", check)
			}
			delivery = newSavedPreviewDeliveryFixture(t, *e.Pool(), parent, set.RepoFullName)
			runVerifier()
			abortCheckGeneration = delivery.syncCheck(t, parent.Slug, candidate.ID, base.ID, attempt, false)
		} else {
			ref := readActiveMCP(writerKey).AdvancePlan
			if ref == nil || ref.Tool != "gregale_plan_canary_advance" || ref.Arguments["preview_comparison_url"] != comparison.ComparisonURL {
				t.Fatalf("app-only status did not offer the passing stage for review: %+v", ref)
			}
			plan, denied := callMCP(writerKey, ref.Tool, ref.Arguments)
			if denied || !strings.Contains(string(plan), candidate.ID) {
				t.Fatalf("the saved rollout could not review a passing stage: %s", plan)
			}
			page := pageRequest(comparison.ComparisonURL, account)
			csrf := regexp.MustCompile(`name="csrf_token" value="([^"]+)"`).FindStringSubmatch(page.Body.String())
			if page.Code != http.StatusOK || len(csrf) != 2 || !strings.Contains(page.Body.String(), "Approve next stage at 10%") {
				t.Fatalf("the dashboard did not show the reviewed 10%% stage: HTTP %d", page.Code)
			}
			form := url.Values{"intent": {"advance-saved-rollout"}, "attempt_id": {attempt}, "check_id": {active.CheckID},
				"step": {"0"}, "csrf_token": {csrf[1]}}
			approve := httptest.NewRequest(http.MethodPost, comparison.ComparisonURL, strings.NewReader(form.Encode()))
			approve.Header.Set("Content-Type", "application/x-www-form-urlencoded")
			session, err := (*e.S()).IssueDashboardSession(approve, account, false)
			must(err)
			approve.AddCookie(&http.Cookie{Name: apidserver.SessionCookie, Value: session})
			for _, cookie := range page.Result().Cookies() {
				approve.AddCookie(cookie)
			}
			accepted := httptest.NewRecorder()
			(*e.H()).ServeHTTP(accepted, approve)
			if accepted.Code != http.StatusSeeOther {
				t.Fatalf("dashboard stage approval failed: HTTP %d %s", accepted.Code, accepted.Body.String())
			}
			control := []string{"rollouts", "recover", parent.Slug, "--from-preview-comparison", comparison.ComparisonURL,
				"--action", "advance", "--expected-step", "0", "--yes"}
			advance, err := callRolloutCLI(control...)
			if err != nil {
				t.Fatalf("saved preview advance failed: %s (%v)", advance, err)
			}
			var receipt, replay struct {
				Receipt api.ComparisonCanaryAdvanceReceipt `json:"receipt"`
			}
			must(json.Unmarshal(advance, &receipt))
			repeated, err := callRolloutCLI(control...)
			if err != nil {
				t.Fatalf("retry did not reopen the stage receipt: %s (%v)", repeated, err)
			}
			must(json.Unmarshal(repeated, &replay))
			if !reflect.DeepEqual(receipt, replay) || receipt.Receipt.NextTrafficPercent != 10 {
				t.Fatalf("retry changed the accepted stage receipt: %s", repeated)
			}
			abort, err := callRolloutCLI("rollouts", "recover", parent.Slug, "--from-preview-comparison",
				comparison.ComparisonURL, "--action", "abort", "--yes")
			if err != nil || !strings.Contains(string(abort), base.ID) {
				t.Fatalf("saved preview abort did not restore its pinned predecessor: %s (%v)", abort, err)
			}
		}
		runVerifier()
		if delivery != nil && delivery.syncCheck(t, parent.Slug, candidate.ID, base.ID, attempt, true) <= abortCheckGeneration {
			t.Fatal("the restoration receipt did not wake the same GitHub production check")
		}
		raw, denied := callMCP(ownerKey, comparisonTool, map[string]any{"url": comparison.ComparisonURL})
		var restored api.PreviewRouteComparison
		must(json.Unmarshal(raw, &restored))
		p := restored.Production
		if denied || p == nil || p.Promotion == nil || p.Promotion.AttemptID != attempt || p.SavedRollout == nil ||
			p.SavedRollout.Rollout.Status != "aborted" || p.SavedRollout.Rollout.TrafficPercent != 0 ||
			p.SavedRollout.Rollout.Check == nil || p.SavedRollout.Rollout.Check.Restoration == nil || !p.SavedRollout.Rollout.Check.Restoration.VerifiesExpectedDeployment() ||
			p.SavedRollout.Rollout.Check.Restoration.ObservedDeploymentID != base.ID {
			t.Fatalf("fresh MCP did not recover the verified restoration: %s", raw)
		}
		pg := pageRequest(comparison.ComparisonURL, account)
		if pg.Code != http.StatusOK || !strings.Contains(pg.Body.String(), "Restoration verified") || !strings.Contains(pg.Body.String(), base.ID) {
			t.Fatalf("saved page lost the verified predecessor: HTTP %d", pg.Code)
		}
		if canaryScenario == "regression" {
			select {
			case err := <-watchResult:
				if err != nil {
					t.Fatalf("app-only wait failed: %v %s", err, watchOutput.String())
				}
			case <-time.After(15 * time.Second):
				t.Fatal("app-only wait did not finish after exact restoration")
			}
			var watched api.ActiveProductionRollout
			must(json.Unmarshal(watchOutput.Bytes(), &watched))
			if watched.PromotionAttemptID != attempt || watched.Status != api.ReleaseGitHubCheckAborted ||
				watched.Comparison == nil || watched.Comparison.Rollout == nil || watched.Comparison.Rollout.Check == nil ||
				watched.Comparison.Rollout.Check.Restoration == nil ||
				!watched.Comparison.Rollout.Check.Restoration.VerifiesExpectedDeployment() ||
				watched.Comparison.Rollout.Check.Restoration.ObservedDeploymentID != base.ID {
				t.Fatalf("app-only wait lost the original attempt or exact restoration: %s", watchOutput.String())
			}
			var savedTransition, replayTransition bool
			must((*e.Pool()).QueryRow(ctx, `
				SELECT EXISTS (SELECT 1 FROM saved_preview_rollout_transitions WHERE app_id = $1 AND attempt_id = $2),
				       EXISTS (SELECT 1 FROM comparison_rollout_transitions WHERE app_id = $1 AND attempt_id = $2)
			`, parent.ID, attempt).Scan(&savedTransition, &replayTransition))
			if !savedTransition || replayTransition {
				t.Fatal("saved history entered the replay table used by older control planes")
			}
			recordTelemetry := func(requestID, message string) {
				t.Helper()
				trace := wire.NewTraceID()
				now := time.Now().UTC().Truncate(time.Microsecond)
				must(store.RecordRequestIDJournal(ctx, state.RequestIDJournalEntry{ID: uuid.NewString(),
					AccountID: account, AppID: parent.ID, RequestID: requestID, TraceID: trace, ReceivedAt: now, ExpiresAt: now.Add(24 * time.Hour),
				}))
				must(store.InsertRequestTelemetryBatchWithLogEvents(ctx, []state.RequestTelemetryInsert{{
					EventID: uuid.NewString(), PublicRequestID: requestID,
					Params: sqlc.InsertRequestTelemetryParams{
						AccountID:    pgtype.UUID{Bytes: uuid.MustParse(account), Valid: true},
						AppID:        pgtype.UUID{Bytes: uuid.MustParse(parent.ID), Valid: true},
						DeploymentID: pgtype.UUID{Bytes: uuid.MustParse(candidate.ID), Valid: true},
						ReceivedAt:   pgtype.Timestamptz{Time: now, Valid: true}, DeploymentPinned: true,
						Count: 1, Route: "GET /catalog", Method: "GET", Status: http.StatusServiceUnavailable,
						UaFamily: "go", ReferrerHost: "__none__", Country: "__unknown__",
						GuestRuntime: "python313", GuestOutcome: "http_error", GuestErrorClass: "http_5xx", FlagEvidenceJson: "[]",
						TraceID: pgtype.Text{String: trace, Valid: true},
					},
				}}))
				_, err := (*e.Pool()).Exec(ctx, `UPDATE request_telemetry SET spans_summary=$3
					WHERE app_id=$1 AND trace_id=$2`, parent.ID, trace,
					`[{"span_id":"0123456789abcdef","name":"catalog lookup","kind":"server","duration_nanos":1000000,"status":"error"}]`)
				must(err)
				_, err = store.InsertLogEvent(ctx, state.LogEvent{
					OccurredAt: now, Source: state.LogEventSourceRuntime, SourceEventID: trace,
					AccountID: account, AppID: parent.ID, DeploymentID: candidate.ID, TraceID: trace, Level: "error", Message: message,
				})
				must(err)
			}
			historyOptions := api.ProductionRolloutHistoryOptions{AttemptID: attempt}
			readInvestigation := func() *api.ProductionRolloutInvestigation {
				t.Helper()
				history, err := admin.ListProductionRolloutOutcomes(ctx, parent.Slug, historyOptions)
				must(err)
				if len(history.Items) != 1 || history.Items[0].Investigation == nil {
					t.Fatalf("saved abort did not create an investigation: %+v", history)
				}
				return history.Items[0].Investigation
			}
			pending := readInvestigation()
			if pending.Status != "pending" {
				t.Fatalf("expected a pending investigation: %+v", pending)
			}
			// A different real 503 from the same route and deployment cannot
			// complete the investigation while the exact telemetry is in flight.
			other, err := pathProbe(ctx, candidate.ID, "/catalog", false)
			must(err)
			if other.HTTPStatus != http.StatusServiceUnavailable || other.DeploymentID != candidate.ID {
				t.Fatalf("fixture did not produce a second exact 503: %+v", other)
			}
			recordTelemetry(wire.NewRequestID(), "another catalog request")
			(*e.S()).RunRolloutInvestigationPass(ctx)
			stillPending := readInvestigation()
			if stillPending.ID != pending.ID || stillPending.Status != "pending" {
				t.Fatalf("another 503 satisfied the investigation: %+v", stillPending)
			}
			var outboxCount int
			must((*e.Pool()).QueryRow(ctx, "SELECT count(*) FROM app_webhook_deliveries WHERE webhook_id=$1", delivery.hook.ID).Scan(&outboxCount))
			if outboxCount != 0 {
				t.Fatal("a pending investigation sent a ready notification")
			}
			recordTelemetry(failedRequestID, failedRuntimeLog)
			_, err = (*e.Pool()).Exec(ctx, `UPDATE saved_preview_rollout_investigations SET collect_after=clock_timestamp() - interval '1 second'
				WHERE app_id=$1 AND attempt_id=$2`, parent.ID, attempt)
			must(err)
			(*e.S()).RunRolloutInvestigationPass(ctx)
			(*e.S()).RunRolloutInvestigationPass(ctx)
			completed := readInvestigation()
			if completed.ID != pending.ID || completed.Status != "complete" || completed.Telemetry == nil ||
				completed.Telemetry.Status != "available" || completed.Telemetry.LogCount != 1 || completed.Telemetry.SpanCount != 1 ||
				!strings.Contains(completed.Telemetry.EvidencePath, "/"+failedRequestID+"/evidence") ||
				completed.LastPassing == nil || completed.LastPassing.HTTPStatus != http.StatusOK ||
				completed.LastPassing.DiffPath != "/v1/deployments/"+candidate.ID+"/diff?against="+base.ID {
				t.Fatalf("investigation lost the failed request or same-route release evidence: %+v", completed)
			}
			evidence, err := admin.GetAppDebugRequestEvidence(ctx, parent.Slug, failedRequestID)
			must(err)
			if evidence.Request.RequestID != failedRequestID || evidence.Request.DeploymentID != candidate.ID ||
				evidence.Request.Status != http.StatusServiceUnavailable || len(evidence.Spans) != 1 ||
				len(evidence.Logs) != 1 || !strings.Contains(evidence.Logs[0].Message, "Catalog unavailable") ||
				strings.Contains(evidence.Logs[0].Message, "private@example.test") {
				t.Fatalf("debugger resolved a different FastAPI request: %+v", evidence)
			}
			firstDelivery, _ := delivery.receiveOnce(t, state.AppWebhookDeliveryPending)

			// Start another saved preview rollout through the same guarded CLI path.
			const nextPR = 53
			nextSlug, err := api.PRPreviewSlug(parent.Slug, nextPR)
			must(err)
			child, err := store.CreateApp(ctx, state.App{AccountID: account, Slug: nextSlug, Type: state.AppTypeApp,
				Status: state.AppActive, RAMMB: 128, PreviewOfSlug: parent.Slug, PreviewPrNumber: nextPR,
				PreviewPrState: state.PreviewPrStateOpen, RequireAuthn: true})
			must(err)
			nextPreview.Store(&child)
			nextSet := state.PRPreviewSet{InstallationID: set.InstallationID, RepoFullName: set.RepoFullName, PRNumber: nextPR,
				RootAppID: child.ID, MemberAppIDs: []string{child.ID}}
			before, _ := deploy(nextSet, strings.Repeat("e", 40), "New preview before")
			beforeProof := verify(nextSlug, before)
			failCatalog.Store(true)
			newFailure, err := admin.InspectPreviewURL(ctx, api.PreviewURLInspection{URL: beforeProof.ReviewURL, Path: "/catalog", Trace: true})
			failCatalog.Store(false)
			must(err)
			if newFailure.Trace == nil || newFailure.Trace.EvidenceURL == "" || newFailure.HTTPStatus != http.StatusServiceUnavailable {
				t.Fatalf("second private preview did not save a failure: %+v", newFailure)
			}
			after, _ := deploy(nextSet, strings.Repeat("f", 40), "New preview after")
			must(store.MarkDeploymentSuperseded(ctx, before.ID))
			afterProof := verify(nextSlug, after)
			nextComparison, err := admin.VerifyPreviewRoute(ctx, api.PreviewRouteVerification{
				EvidenceURL: newFailure.Trace.EvidenceURL, TargetURL: afterProof.ReviewURL, Path: "/catalog",
			})
			must(err)
			nextMerge := strings.Repeat("9", 40)
			_, err = store.RecordPreviewProductionMerge(ctx, state.PreviewProductionMerge{
				AppID: parent.ID, PreviewSlug: child.Slug, InstallationID: set.InstallationID, RepositoryID: 8,
				Repository: set.RepoFullName, Branch: "main", PRNumber: nextPR, HeadSHA: after.CommitSHA, MergeSHA: nextMerge,
			})
			must(err)
			nextCandidate := stage(nextMerge)
			stagedTarget.Store(&nextCandidate)
			_, err = admin.CheckStagedPreviewRoute(ctx, api.StagedPreviewRouteRequest{
				URL: nextComparison.ComparisonURL, Path: "/catalog", DeploymentID: nextCandidate.ID,
			})
			must(err)
			nextStart, err := callRolloutCLI("release", "traffic", "promote", "--from-preview-comparison", nextComparison.ComparisonURL,
				"--path", "/catalog", "--rollout", "balanced", "--yes")
			if err != nil {
				t.Fatalf("newer rollout did not start: %v %s", err, nextStart)
			}
			current := readActiveMCP(ownerKey)
			if current.DeploymentID != nextCandidate.ID || current.PromotionAttemptID == attempt ||
				current.LastOutcome == nil || current.LastOutcome.PromotionAttemptID != attempt ||
				current.LastOutcomeLookup == nil || current.LastOutcomeLookup.Tool != "gregale_list_rollout_outcomes" ||
				current.LastOutcomeLookup.Arguments["attempt_id"] != attempt || current.AbortPlan != nil {
				t.Fatalf("new active rollout displaced the old attempt or exposed a write action: %+v", current)
			}
			delivery.syncCheck(t, parent.Slug, candidate.ID, base.ID, attempt, true)
			event := delivery.retry(t, firstDelivery)
			if event.EventID != completed.ID || event.InvestigationID != completed.ID || event.Status != "complete" ||
				event.PromotionAttemptID != attempt || event.DeploymentID != candidate.ID || event.PredecessorDeploymentID != base.ID ||
				event.CandidateHTTPStatus != http.StatusServiceUnavailable || event.Restoration == nil ||
				event.Restoration.HTTPStatus != http.StatusOK || event.Restoration.ObservedDeploymentID != base.ID ||
				event.HistoryPath != api.ProductionRolloutAttemptPath(parent.Slug, attempt) || event.RepairLookup == nil ||
				event.RepairLookup.Tool != "gregale_get_promotion_repair" || event.RepairLookup.Arguments.App != parent.Slug ||
				event.RepairLookup.Arguments.PromotionAttemptID != attempt ||
				bytes.Contains(firstDelivery.body, []byte(failedRequestID)) || bytes.Contains(firstDelivery.body, []byte(failedRuntimeLog)) {
				t.Fatalf("webhook lost the original investigation or exposed private evidence: %+v", event)
			}
			repairFromEvent, rejected := callMCP(ownerKey, event.RepairLookup.Tool, map[string]any{
				"app": event.RepairLookup.Arguments.App, "promotion_attempt_id": event.RepairLookup.Arguments.PromotionAttemptID,
			})
			if rejected || !bytes.Contains(repairFromEvent, []byte(failedRequestID)) || !bytes.Contains(repairFromEvent, []byte(candidate.ID)) {
				t.Fatalf("webhook could not reopen its exact repair through MCP: %s", repairFromEvent)
			}
			t.Logf("GitHub kept one check and webhook retry kept event %s for the original canary after %s started.", event.EventID, current.PromotionAttemptID)
			historyMCP, denied := callMCP(ownerKey, current.LastOutcomeLookup.Tool, current.LastOutcomeLookup.Arguments)
			var references struct {
				Items []struct {
					RequestEvidence *toolReference `json:"request_evidence"`
				} `json:"items"`
			}
			must(json.Unmarshal(historyMCP, &references))
			if len(references.Items) != 1 || references.Items[0].RequestEvidence == nil ||
				references.Items[0].RequestEvidence.Tool != "gregale_get_request_evidence" ||
				references.Items[0].RequestEvidence.Arguments["app"] != parent.Slug ||
				references.Items[0].RequestEvidence.Arguments["request_id"] != failedRequestID {
				t.Fatalf("MCP did not offer the exact failed request: %s", historyMCP)
			}
			historyCLI, err := callRolloutCLI("rollouts", "history", parent.Slug, "--attempt", attempt)
			must(err)
			var savedItem api.ProductionRolloutHistoryEntry
			for _, raw := range [][]byte{historyCLI, historyMCP} {
				var history api.ProductionRolloutHistory
				must(json.Unmarshal(raw, &history))
				if denied || len(history.Items) != 1 {
					t.Fatalf("exact saved rollout history was not returned: %s", raw)
				}
				row := history.Items[0]
				if !row.SavedPreview || row.PromotionAttemptID != attempt || row.Status != api.ReleaseGitHubCheckAborted || row.Path != "/catalog" ||
					row.PreviewComparisonURL != comparison.ComparisonURL || row.DeploymentID != candidate.ID ||
					row.CandidateFailure == nil || row.CandidateFailure.HTTPStatus != http.StatusServiceUnavailable || row.CandidateFailure.ObservedDeploymentID != candidate.ID ||
					row.CandidateFailure.RequestID != failedRequestID || !reflect.DeepEqual(row.Investigation, completed) ||
					row.Verification == nil || row.Verification.HTTPStatus != http.StatusOK || row.Verification.ObservedDeploymentID != base.ID ||
					history.CurrentTraffic == nil || len(history.CurrentTraffic.Deployments) != 2 {
					t.Fatalf("history lost the original 503, restoration, or current split: %s", raw)
				}
				if savedItem.PromotionAttemptID != "" && !reflect.DeepEqual(savedItem, row) {
					t.Fatalf("CLI and MCP disagreed on the original rollout attempt: %s", raw)
				}
				savedItem = row
			}
			attemptPath, _, _ := strings.Cut(savedItem.AttemptPath, "#")
			attemptPage := pageRequest("https://gregale.dev"+attemptPath, account)
			_, panel, found := strings.Cut(attemptPage.Body.String(), `<section id="production-rollout-history"`)
			panel, _, closed := strings.Cut(panel, "</section>")
			if attemptPage.Code != http.StatusOK || !found || !closed || strings.Count(panel, "<article>") != 1 ||
				!strings.Contains(panel, attempt) ||
				!strings.Contains(panel, "Candidate GET <code>/catalog</code> returned HTTP 503 from <code>"+candidate.ID+"</code>") ||
				!strings.Contains(panel, "Restored predecessor GET <code>/catalog</code> returned HTTP 200 from <code>"+base.ID+"</code>") ||
				!strings.Contains(panel, "Inspect the failed request") || !strings.Contains(panel, failedRequestID) ||
				!strings.Contains(panel, "1 log line and 1 trace span") ||
				!strings.Contains(panel, "1% of production traffic to <code>"+nextCandidate.ID+"</code>") {
				t.Fatalf("dashboard history lost the original responses or newer traffic: HTTP %d %s", attemptPage.Code, panel)
			}
			t.Logf("After disconnect, app-only status followed %s. With newer rollout %s at 1%%, exact history retained GET /catalog HTTP 503 from %s and HTTP 200 from restored %s.",
				attempt, current.PromotionAttemptID, candidate.ID, base.ID)
			t.Logf("The CLI, dashboard, and MCP reopened investigation %s with the log and trace from exact failed FastAPI request %s.", completed.ID, failedRequestID)
			(*e.S()).UseRepairGitHubFixture(repairFixture, repairFixture)
			(*e.S()).UseRepairPatchFixture(func(ctx context.Context, plan state.PromotionRepairPatchPlan, input api.PromotionRepairPatchRequest) (repairpatch.Result, error) {
				return runSavedPreviewPatchFixture(ctx, plan, input, repairFixture.source)
			})
			repairJobs := githubrepair.NewStore(*e.Pool())
			advanceRepair := func() { (*e.S()).RunGitHubRepairRequestPass(ctx, repairJobs) }
			githubRun := startGitHubRepairFixture(t, *e.Pool(), repairFixture, pr, parent.ID, attempt, advanceRepair)
			repairFixture.check(t, savedPreviewRepairSurfaces{
				App: parent, AttemptID: attempt, FailedDeploymentID: candidate.ID, FailedRequestID: failedRequestID,
				WriterKey: writerKey, ReaderKey: ownerKey, OutsiderKey: outsiderKey, History: historyMCP,
				CLI: func(token string, args ...string) ([]byte, error) {
					raw, err := newCLI(token, args...).Output()
					var exit *exec.ExitError
					if errors.As(err, &exit) {
						err = fmt.Errorf("%w: %s", err, exit.Stderr)
					}
					return raw, err
				},
				MCP: callMCP,
				ApproveInDashboard: func(review api.PromotionRepairSubmission, surfaces savedPreviewRepairSurfaces) api.PromotionRepairSubmission {
					return repairFixture.checkDashboardDraft(ctx, t, review, savedItem.AttemptPath, account, outsider.ID, *e.H(), (*e.S()).IssueDashboardSession,
						surfaces, func() { (*e.S()).RunPromotionRepairPatchPass(ctx) }, func() { advanceGitHubRepairFixture(t, *e.Pool(), ctx, advanceRepair) })
				},
				ValidatePatch: func(patch, commit, tree string) {
					repairFixture.verifyHostedPatch(t, savedPreviewRepairSurfaces{
						App: parent, AttemptID: attempt, WriterKey: writerKey, ReaderKey: ownerKey, OutsiderKey: outsiderKey,
						PassingDeploymentID: base.ID, FailedRequestID: failedRequestID,
						MCP: callMCP, CLI: func(token string, args ...string) ([]byte, error) { return newCLI(token, args...).Output() },
					}, patch, commit, tree, githubRun, func(id string) {
						claim, err := store.ClaimPromotionRepairPatch(ctx)
						must(err)
						if claim.Plan.ID != id {
							t.Fatalf("leased a different repair validation: %+v", claim)
						}
						(*e.S()).RunPromotionRepairPatchPass(ctx)
						_, err = (*e.Pool()).Exec(ctx, "UPDATE promotion_repair_patch_runs SET lease_until=clock_timestamp() WHERE app_id=$1 AND attempt_id=$2 AND id=$3", parent.ID, attempt, id)
						must(err)
						(*e.S()).RunPromotionRepairPatchPass(ctx)
						advanceGitHubRepairFixture(t, *e.Pool(), ctx, advanceRepair)
						if reply := repairFixture.reply.Load(); reply == nil || repairFixture.replyCreates.Load() != 1 ||
							!strings.Contains(*reply, "ready for draft review") || !strings.Contains(*reply, attemptPath) {
							t.Fatalf("the same GitHub reply did not link to the signed-in review: %v", reply)
						}
					})
				},
				Dashboard:           func() string { return pageRequest("https://gregale.dev"+attemptPath, account).Body.String() },
				RunVerificationPass: func() { (*e.S()).RunPromotionRepairPreviewPass(ctx) },
				VerifyAutomatically: func(deploy state.Deployment) {
					readGeneration := func() int64 {
						var generation int64
						must((*e.Pool()).QueryRow(ctx, "SELECT generation FROM github_check_updates WHERE deployment_id=$1", deploy.ID).Scan(&generation))
						return generation
					}
					generation := readGeneration()
					// Simulate a worker stopping after it took the durable lease.
					claims, err := store.ClaimPromotionRepairPreviews(ctx, 1)
					must(err)
					if len(claims) != 1 || claims[0].AttemptID != attempt || claims[0].DeploymentID != deploy.ID {
						t.Fatalf("the approved draft did not queue the exact repair: %+v", claims)
					}
					(*e.S()).RunPromotionRepairPreviewPass(ctx)
					if readGeneration() != generation {
						t.Fatal("a live lease was processed twice")
					}
					_, err = (*e.Pool()).Exec(ctx, "UPDATE deployment_promotion_receipts SET repair_preview_verify_after=clock_timestamp() WHERE app_id=$1 AND attempt_id=$2", parent.ID, attempt)
					must(err)
					(*e.S()).RunPromotionRepairPreviewPass(ctx)
					(*e.S()).RunPromotionRepairPreviewPass(ctx)
					persisted, err := store.DeploymentByID(ctx, deploy.ID)
					must(err)
					proof := persisted.PromotionRepairPreviewProof()
					if proof == nil || proof.AttemptID != attempt || !proof.Response.Verified || proof.Response.HTTPStatus != http.StatusOK ||
						proof.Response.DeploymentID != deploy.ID || readGeneration() != generation+1 {
						t.Fatalf("the resumed worker did not record and queue the exact repair once: %+v", proof)
					}
					advanceGitHubRepairFixture(t, *e.Pool(), ctx, advanceRepair)
					reply := repairFixture.reply.Load()
					if reply == nil || !strings.Contains(*reply, deploy.ID) || !strings.Contains(*reply, "returned HTTP 200") ||
						repairFixture.replyCreates.Load() != 1 {
						t.Fatalf("the original GitHub reply did not record the exact private preview: %v", reply)
					}
					t.Logf("The original merged PR's single reply linked to the approved private preview deployment %s and reported HTTP 200.", deploy.ID)
				},
				Preview: func(pr int, commit string) (state.App, state.Deployment) {
					repairSlug, err := api.PRPreviewSlug(parent.Slug, pr)
					must(err)
					child, err := store.CreateApp(ctx, state.App{AccountID: account, Slug: repairSlug, Type: state.AppTypeApp,
						Status: state.AppActive, RAMMB: 128, PreviewOfSlug: parent.Slug, PreviewPrNumber: pr,
						PreviewPrState: state.PreviewPrStateOpen, RequireAuthn: true})
					must(err)
					nextPreview.Store(&child)
					d, _ := deploy(state.PRPreviewSet{InstallationID: set.InstallationID, RepoFullName: set.RepoFullName, PRNumber: pr,
						RootAppID: child.ID, MemberAppIDs: []string{child.ID}}, commit, "Private repair preview")
					return child, d
				},
				Replace: func(child state.App, before state.Deployment, commit string) state.Deployment {
					d, _ := deploy(state.PRPreviewSet{InstallationID: set.InstallationID, RepoFullName: set.RepoFullName,
						PRNumber: child.PreviewPrNumber, RootAppID: child.ID, MemberAppIDs: []string{child.ID}}, commit, "Replacement private repair preview")
					must(store.MarkDeploymentSuperseded(ctx, before.ID))
					return d
				},
				CompleteProduction: func(child state.App, preview state.Deployment, surfaces savedPreviewRepairSurfaces) {
					raw, err := callRolloutCLI("rollouts", "recover", parent.Slug, "--from-preview-comparison",
						nextComparison.ComparisonURL, "--action", "abort", "--yes")
					if err != nil || !bytes.Contains(raw, []byte(base.ID)) {
						t.Fatalf("could not restore the serving predecessor before reviewing the repair: %s (%v)", raw, err)
					}
					review, err := store.ReadReleaseReview(ctx, parent.ID, api.DefaultEnvScope)
					must(err)
					if !reflect.DeepEqual(review.ServingDeploymentIDs, []string{base.ID}) {
						t.Fatalf("the preceding rollout did not leave one serving predecessor: %+v", review)
					}
					verified, err := store.DeploymentByID(ctx, preview.ID)
					must(err)
					if proof := verified.PromotionRepairPreviewProof(); proof == nil || !proof.Response.Verified || proof.Response.DeploymentID != preview.ID {
						t.Fatalf("missing the exact private proof before merging the repair: %+v", proof)
					}
					merge := strings.Repeat("5", 40)
					_, err = store.RecordPreviewProductionMerge(ctx, state.PreviewProductionMerge{
						AppID: parent.ID, PreviewSlug: child.Slug, Repository: set.RepoFullName, Branch: "main", HeadSHA: preview.CommitSHA,
						MergeSHA: merge, InstallationID: set.InstallationID, RepositoryID: 8, PRNumber: child.PreviewPrNumber,
					})
					must(err)
					must(store.ClosePRPreviewSet(ctx, set.InstallationID, set.RepoFullName, child.PreviewPrNumber))
					now := time.Now()
					closed, err := store.ClosePRPreview(ctx, child.ID, now.Add(state.PRPreviewClosedGrace))
					must(err)
					_, err = store.ClaimPreviewTeardown(ctx, closed, now.Add(state.PRPreviewClosedGrace+time.Minute))
					must(err)
					_, err = store.SoftDeleteAppCascade(ctx, child.ID)
					must(err)
					_, err = store.SetPreviewPrState(ctx, child.ID, state.PreviewPrStateTornDown)
					must(err)
					if _, err := store.PRPreviewEnvironmentByRoot(ctx, child.ID); !errors.Is(err, state.ErrNotFound) {
						t.Fatalf("the private preview was not retired: %v", err)
					}
					advanceGitHubRepairFixture(t, *e.Pool(), ctx, advanceRepair)
					if reply := repairFixture.reply.Load(); reply == nil || !strings.Contains(*reply, "Waiting for its exact staged production deployment") {
						t.Fatalf("the original reply did not follow the recorded repair merge: %v", reply)
					}

					deployment := stage(merge)
					repairStagedID.Store(&deployment.ID)
					stagedTarget.Store(&deployment)
					repairFixture.checkProductionPromotion(ctx, t, savedItem.AttemptPath, account, outsider.ID, deployment, base, surfaces,
						store, *e.Pool(), *e.H(), (*e.S()).IssueDashboardSession,
						func() { advanceGitHubRepairFixture(t, *e.Pool(), ctx, advanceRepair) },
						func(promotion string) {
							_, err := (*e.Pool()).Exec(ctx, "update deployment_promotion_receipts set production_verify_after=clock_timestamp() where app_id=$1 and attempt_id=$2", parent.ID, promotion)
							must(err)
							(*e.S()).RunReleaseRouteCheckPass(ctx, servingProbe)
						})
				},
			})
			_, err = (*e.Pool()).Exec(ctx, `UPDATE saved_preview_rollout_investigations
				SET evidence=jsonb_set(evidence, '{telemetry,expires_at}', to_jsonb(clock_timestamp() - interval '1 second'))
				WHERE app_id=$1 AND attempt_id=$2`, parent.ID, attempt)
			must(err)
			expired := readInvestigation()
			if expired.ID != completed.ID || expired.Status != "partial" || expired.Telemetry == nil ||
				expired.Telemetry.Status != "expired" || expired.Telemetry.EvidencePath != "" || expired.Telemetry.DashboardPath != "" {
				t.Fatalf("expired investigation still offered request telemetry: %+v", expired)
			}
		}
		if canaryScenario == "advance_and_abort" {
			history, err := admin.ListProductionRolloutOutcomes(ctx, parent.Slug, api.ProductionRolloutHistoryOptions{AttemptID: attempt})
			must(err)
			if len(history.Items) != 1 || history.Items[0].Investigation != nil {
				t.Fatalf("manual abort without a failed candidate generated an investigation: %+v", history)
			}
			if _, err := admin.GetPromotionRepairFailure(ctx, parent.Slug, parent.ID, attempt); err == nil {
				t.Fatal("a manual abort without a failed candidate could start a repair")
			}
		}
		t.Logf("Balanced rollout %s reopened after %s. The exact predecessor %s answered GET /catalog with HTTP 200.", attempt, canaryScenario, base.ID)
		return
	}

	planArgs := map[string]any{"app": parent.Slug, "reason": "Promote the checked catalog route",
		"preview_comparison_url": comparison.ComparisonURL, "preview_route_path": "/catalog"}
	if plan, denied := callMCP(writerKey, "gregale_plan_promotion", planArgs); denied ||
		!strings.Contains(string(plan), candidate.ID) || !strings.Contains(string(plan), base.ID) {
		t.Fatalf("hosted MCP did not review the exact candidate and predecessor: %s", plan)
	}
	snapshot, err := admin.GetAppReleaseReview(ctx, parent.Slug)
	must(err)
	wrongSelection, err := stageComparison.StagedPromotion("/healthz")
	must(err)
	incorrectAttempt, err := api.NewDeploymentPromotionAttemptID()
	must(err)
	_, err = admin.PatchDeploymentTrafficReviewedWithPreviewRoute(api.ContextWithDeploymentPromotionAttempt(ctx, incorrectAttempt),
		candidate.ID, base.ID, snapshot, wrongSelection)
	if !errors.As(err, &different) || different.Problem.Code != "staged_preview_route_required" {
		t.Fatalf("promotion accepted a substituted path: %v", err)
	}
	if !strings.Contains(passedPage.Body.String(), "Promote and verify route") {
		t.Fatal("the signed-in comparison has no route-aware promotion form")
	}

	// Disconnect the CLI only after the real API handler commits the traffic
	// change. The normal verification worker has not started yet.
	cutover := make(chan string, 1)
	var writes atomic.Int32
	interrupted := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodPatch || r.URL.Path != "/v1/deployments/"+candidate.ID+"/traffic" {
			(*e.H()).ServeHTTP(w, r)
			return
		}
		writes.Add(1)
		rec := httptest.NewRecorder()
		(*e.H()).ServeHTTP(rec, r)
		if rec.Code != http.StatusOK {
			t.Errorf("guarded catalog promotion failed: HTTP %d %s", rec.Code, rec.Body.String())
			w.WriteHeader(rec.Code)
			return
		}
		cutover <- r.Header.Get(api.DeploymentPromotionAttemptHeader)
		<-r.Context().Done()
	}))
	t.Cleanup(interrupted.Close)
	cliCtx, stopCLI := context.WithTimeout(ctx, 20*time.Second)
	defer stopCLI()
	command := exec.CommandContext(cliCtx, cli, "--non-interactive", "--json", "release", "traffic", "promote",
		"--from-preview-comparison", comparison.ComparisonURL, "--path", "/catalog", "--yes")
	command.Dir = t.TempDir()
	command.Env = append(os.Environ(), "GREGALE_API_URL="+interrupted.URL, "GREGALE_TOKEN="+*e.Key(), "XDG_STATE_HOME="+t.TempDir())
	var commandOutput bytes.Buffer
	command.Stdout, command.Stderr = &commandOutput, &commandOutput
	must(command.Start())
	process := make(chan error, 1)
	go func() { process <- command.Wait() }()
	var attemptID string
	select {
	case attemptID = <-cutover:
		stopCLI()
		<-process
	case err := <-process:
		t.Fatalf("promotion CLI stopped before the cutover: %v %s", err, commandOutput.String())
	case <-cliCtx.Done():
		<-process
		t.Fatalf("promotion CLI did not reach the cutover: %s", commandOutput.String())
	}
	promotion, err := admin.GetDeploymentPromotionReceipt(ctx, parent.Slug, attemptID)
	must(err)
	if promotion.DeploymentID != candidate.ID || promotion.ExpectedServingDeploymentID != base.ID ||
		promotion.ServingVerification == nil || promotion.ServingVerification.StagedPreviewCheckID != production.CheckID ||
		promotion.ServingVerification.Production.Status != api.PromotionServingPending {
		t.Fatalf("lost the reviewed production receipt after the disconnect: %+v", promotion)
	}

	// A healthy response from the previous release must leave the exact check
	// pending. A later response from the promoted release proves its failure.
	decoy := true
	probe := func(checkCtx context.Context, app, _, path string) (routeprobe.ServingResult, error) {
		review, err := store.ReadReleaseReview(checkCtx, parent.ID, api.DefaultEnvScope)
		if err != nil || app != parent.Slug || path != "/catalog" || len(review.ServingDeploymentIDs) != 1 {
			t.Errorf("wrong serving route %s%s: %+v (%v)", app, path, review, err)
			return routeprobe.ServingResult{}, fmt.Errorf("wrong production route")
		}
		id := review.ServingDeploymentIDs[0]
		if decoy {
			id = base.ID
		}
		req, err := http.NewRequestWithContext(checkCtx, http.MethodGet, fastAPI+"/"+id+path, nil)
		if err != nil {
			return routeprobe.ServingResult{}, err
		}
		credential := "production"
		if id == candidate.ID {
			credential = "production-unavailable"
		}
		req.Header.Set("X-Fixture-Authorization", credential)
		observed, err := http.DefaultClient.Do(req)
		if err != nil {
			return routeprobe.ServingResult{}, err
		}
		defer observed.Body.Close()
		return routeprobe.ServingResult{URL: "https://" + app + ".gregale.app" + path,
			DeploymentID: observed.Header.Get(api.DeploymentIDHeader), HTTPStatus: observed.StatusCode}, nil
	}
	(*e.S()).RunReleaseRouteCheckPass(ctx, probe)
	pending, err := admin.VerifyDeploymentPromotion(ctx, parent.Slug, attemptID, api.PromotionServingVerificationRequest{})
	must(err)
	if pending.Status != api.PromotionServingPending {
		t.Fatalf("accepted a 200 from the wrong deployment: %+v", pending)
	}
	decoy = false
	_, err = (*e.Pool()).Exec(ctx, "update deployment_promotion_receipts set production_verify_after = clock_timestamp() where app_id=$1 and attempt_id=$2", parent.ID, attemptID)
	must(err)
	(*e.S()).RunReleaseRouteCheckPass(ctx, probe)
	out, resumeErr := callCLI(*e.Key(), "release", "traffic", "verify", "--app", parent.Slug, "--attempt", attemptID)
	var resumed struct {
		Verification api.PromotionServingVerification `json:"serving_verification"`
		Rollback     string                           `json:"rollback_command"`
	}
	must(json.Unmarshal(out, &resumed))
	if resumeErr == nil || resumed.Verification.Status != api.PromotionServingFailed ||
		resumed.Verification.HTTPStatus != http.StatusServiceUnavailable || resumed.Verification.ObservedDeploymentID != candidate.ID ||
		resumed.Verification.ProductionVerificationPath() != "/catalog" || !strings.Contains(resumed.Rollback, attemptID) || writes.Load() != 1 {
		t.Fatalf("fresh CLI did not recover the exact serving failure: %s (%v)", out, resumeErr)
	}
	failedMCP, rejectedReceipt := callMCP(ownerKey, comparisonTool, map[string]any{"url": comparison.ComparisonURL})
	must(json.Unmarshal(failedMCP, &saved))
	if rejectedReceipt || saved.Production == nil || saved.Production.Promotion == nil || saved.Production.Promotion.AttemptID != attemptID ||
		saved.Production.Promotion.RollbackVerificationPath() != "/catalog" {
		t.Fatalf("fresh hosted MCP did not recover the route failure: %s", failedMCP)
	}
	rollbackPage := pageRequest(comparison.ComparisonURL, account)
	form := func(name string) string {
		parts := regexp.MustCompile(`name="` + name + `" value="([^"]+)"`).FindStringSubmatch(rollbackPage.Body.String())
		if len(parts) != 2 {
			t.Fatalf("rollback review did not bind %s", name)
		}
		return parts[1]
	}
	if !strings.Contains(rollbackPage.Body.String(), "Roll back and verify route") {
		t.Fatal("saved comparison did not offer checked rollback")
	}
	values := url.Values{"intent": {"rollback-staged-route"}, "promotion_attempt_id": {attemptID}, "predecessor_id": {base.ID},
		"attempt_id": {form("attempt_id")}, "csrf_token": {form("csrf_token")}}
	rollbackRequest := httptest.NewRequest(http.MethodPost, comparison.ComparisonURL, strings.NewReader(values.Encode()))
	rollbackRequest.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	session, err := (*e.S()).IssueDashboardSession(rollbackRequest, account, false)
	must(err)
	rollbackRequest.AddCookie(&http.Cookie{Name: apidserver.SessionCookie, Value: session})
	for _, cookie := range rollbackPage.Result().Cookies() {
		rollbackRequest.AddCookie(cookie)
	}
	response := httptest.NewRecorder()
	(*e.H()).ServeHTTP(response, rollbackRequest)
	if response.Code != http.StatusSeeOther {
		t.Fatalf("checked rollback was refused: HTTP %d %s", response.Code, response.Body.String())
	}
	// The local fixture stands in for the artifact primer. Route verification
	// still runs through the normal durable worker and the real FastAPI app.
	accepted, err := admin.GetRollbackOperation(ctx, parent.Slug, values.Get("attempt_id"))
	must(err)
	if accepted.Status == "preparing" {
		must(store.MarkDeploymentLive(ctx, base.ID))
		accepted, err = admin.GetRollbackOperation(ctx, parent.Slug, accepted.ID)
		must(err)
	}
	if accepted.Status == "ready" {
		accepted, err = store.CommitCheckedRollback(ctx, accepted)
		must(err)
	}
	if accepted.Status != "complete" {
		t.Fatalf("rollback did not commit the reviewed predecessor: %+v", accepted)
	}
	(*e.S()).RunReleaseRouteCheckPass(ctx, probe)
	restored, err := admin.GetPreviewRouteComparison(ctx, comparison.ComparisonURL, nil)
	must(err)
	if restored.Production == nil || restored.Production.Rollback == nil || restored.Production.Rollback.TargetDeploymentID != base.ID ||
		restored.Production.Rollback.ServingVerification == nil || !restored.Production.Rollback.ServingVerification.VerifiesExpectedDeployment() ||
		restored.Production.Rollback.ServingVerification.ObservedDeploymentID != base.ID ||
		restored.Production.Rollback.ServingVerification.ProductionVerificationPath() != "/catalog" {
		t.Fatalf("checked rollback did not verify the pinned predecessor on the original route: %+v", restored.Production)
	}
	t.Logf("Recovered interrupted promotion %s, attributed /catalog HTTP 503 to %s, and verified /catalog HTTP 200 from restored predecessor %s.", attemptID, candidate.ID, base.ID)

	replacement := stage(mergeSHA)
	afterRetry, err := admin.GetPreviewRouteComparison(ctx, comparison.ComparisonURL, nil)
	must(err)
	if afterRetry.Production == nil || afterRetry.Production.DeploymentID != candidate.ID ||
		afterRetry.Production.CanCheck || afterRetry.Production.PromotionReviewURL != "" {
		t.Fatalf("replacement %s became the original promotion candidate: %+v", replacement.ID, afterRetry.Production)
	}
	comparison.Production = afterRetry.Production
	t.Logf("FastAPI /healthz passed on staged squash merge %s (%s). /catalog returned 503, then 200 after one rejected response identity. The predecessor %s kept traffic.", mergeSHA, candidate.ID, base.ID)

	third, _ := deploy(set, strings.Repeat("c", 40), "FastAPI build for preview C")
	must(store.MarkDeploymentSuperseded(ctx, second.ID))
	comparison.Publication = &api.PreviewRoutePublication{Status: "superseded"}
	for _, reopened := range []struct {
		name string
		read func() []byte
	}{
		{"CLI", func() []byte {
			out, err := callCLI(ownerKey, "preview", "compare-route", comparison.ComparisonURL)
			if err != nil {
				t.Fatalf("CLI could not reopen the comparison: %s (%v)", out, err)
			}
			return out
		}},
		{"hosted MCP", func() []byte {
			out, rejected := callMCP(ownerKey, comparisonTool, map[string]any{"url": comparison.ComparisonURL})
			if rejected {
				t.Fatalf("MCP could not reopen the comparison: %s", out)
			}
			return out
		}},
	} {
		var result api.PreviewRouteComparison
		must(json.Unmarshal(reopened.read(), &result))
		if !reflect.DeepEqual(comparison, result) {
			t.Fatalf("%s did not reopen the same pair after C: %+v", reopened.name, result)
		}
	}
	comparisonPage := pageRequest(comparison.ComparisonURL, account)
	body := comparisonPage.Body.String()
	if comparisonPage.Code != http.StatusOK || !strings.Contains(body, "HTTP 503") || !strings.Contains(body, "HTTP 200") ||
		!strings.Contains(body, first.CommitSHA) || !strings.Contains(body, second.CommitSHA) ||
		!strings.Contains(body, comparison.Before.RequestID) || !strings.Contains(body, comparison.After.RequestID) ||
		!strings.Contains(body, "PR moved on") || strings.Contains(body, "Publish comparison to PR") ||
		strings.Contains(body, third.ID) || strings.Contains(body, "/catalog") {
		t.Fatalf("dashboard did not show the original pair: HTTP %d %s", comparisonPage.Code, body)
	}
	forbiddenPage := pageRequest(comparison.ComparisonURL, outsider.ID)
	if forbiddenPage.Code != http.StatusNotFound && forbiddenPage.Code != http.StatusForbidden {
		t.Fatalf("unrelated session opened the comparison: %d", forbiddenPage.Code)
	}
	limitedResult, err := limited.CallTool(ctx, &mcp.CallToolParams{Name: comparisonTool, Arguments: map[string]any{"url": comparison.ComparisonURL}})
	must(err)
	if !limitedResult.IsError {
		t.Fatal("MCP connection without diagnostics consent opened the comparison")
	}
	swapped := strings.Replace(comparison.ComparisonURL, second.ID, third.ID, 1)
	_, err = admin.GetPreviewRouteComparison(ctx, swapped, nil)
	if !errors.As(err, &different) || different.Problem.Status != http.StatusNotFound {
		t.Fatalf("a new deployment matched an old request: %v", err)
	}
	if countCatalogRequests() != beforeEvidence+8 || guestCalls.Load() != beforeStale+1 {
		t.Fatal("reopening the route comparison sent another application request")
	}
	t.Log("FastAPI returned 503 on preview A and 200 on preview B. All three surfaces reopened the exact comparison after C with zero new requests.")
}

type releasePreviewBearer struct {
	base  http.RoundTripper
	token string
}

func (b releasePreviewBearer) RoundTrip(r *http.Request) (*http.Response, error) {
	request := r.Clone(r.Context())
	request.Header.Set("Authorization", "Bearer "+b.token)
	return b.base.RoundTrip(request)
}

type releasePreviewArtifactFixture struct{ key string }

func (f releasePreviewArtifactFixture) CheckPresent(_ context.Context, key, signature string) error {
	if key != f.key || signature != "sigs/"+f.key+".sig" {
		return fmt.Errorf("unexpected rollback fixture artifact %q", key)
	}
	return nil
}

type savedPreviewCanaryProbe struct {
	status     func(context.Context, string, string) (int, bool, error)
	comparison func(context.Context, string, string) (routeprobe.ServingResult, error)
}

func (savedPreviewCanaryProbe) Configured() bool { return true }

func (savedPreviewCanaryProbe) Probe(context.Context, string, string, string, string, string) (routeprobe.Outcome, error) {
	return routeprobe.Unattributed, nil
}

func (p savedPreviewCanaryProbe) ProbeStatus(ctx context.Context, _, id, token, method, path string) (int, bool, error) {
	if token == "" || method != http.MethodGet || path != "/catalog" {
		return 0, false, fmt.Errorf("unexpected saved rollout challenge for %s %s", method, path)
	}
	return p.status(ctx, id, path)
}

func (p savedPreviewCanaryProbe) ProbeComparison(ctx context.Context, _, id, token, path string) (routeprobe.ServingResult, error) {
	if token == "" || path != "/catalog" {
		return routeprobe.ServingResult{}, fmt.Errorf("unexpected saved rollout confirmation challenge for GET %s", path)
	}
	return p.comparison(ctx, id, path)
}
