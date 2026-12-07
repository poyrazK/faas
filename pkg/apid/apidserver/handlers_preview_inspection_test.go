package apidserver

import (
	"encoding/json"
	"errors"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"slices"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5/pgtype"
	"github.com/modelcontextprotocol/go-sdk/mcp"
	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/hostidentity"
	"github.com/onebox-faas/faas/pkg/mcpmanagement"
	"github.com/onebox-faas/faas/pkg/session"
	"github.com/onebox-faas/faas/pkg/state"
	"github.com/onebox-faas/faas/pkg/state/sqlc"
	"github.com/onebox-faas/faas/pkg/wire"
)

func TestPreviewInspectionPinsReleaseAcrossPRUpdate(t *testing.T) {
	t.Run("single app", func(t *testing.T) { testPreviewInspectionRace(t, false, false, false) })
	t.Run("project workloads", func(t *testing.T) { testPreviewInspectionRace(t, true, false, false) })
	t.Run("app-bound URL", func(t *testing.T) { testPreviewInspectionRace(t, false, true, false) })
	t.Run("project workload URL", func(t *testing.T) { testPreviewInspectionRace(t, true, true, false) })
}

func TestPreviewRequestTraceRetainsExactRelease(t *testing.T) {
	testPreviewInspectionRace(t, true, true, true)
}

func testPreviewInspectionRace(t *testing.T, multi, byURL, traced bool) {
	ctx := t.Context()
	must := func(err error) {
		t.Helper()
		if err != nil {
			t.Fatal(err)
		}
	}
	store := state.NewMemStore()
	owner, err := store.CreateAccount(ctx, "preview-inspection@example.com", api.PlanPro)
	must(err)
	const pr = 42
	const repo = "octo/shop"
	var projectID, workload string
	rootSlug, rootName := "shop-api", "api"
	if multi {
		project, err := store.CreateProject(ctx, state.Project{AccountID: owner.ID, Slug: "shop"})
		must(err)
		projectID, workload, rootSlug, rootName = project.ID, "api", "shop-web", "web"
	}
	createApp := func(slug, name string) state.App {
		t.Helper()
		app, err := store.CreateApp(ctx, state.App{AccountID: owner.ID, ProjectID: projectID,
			Slug: slug, WorkloadName: name, Type: state.AppTypeApp, Status: state.AppActive})
		must(err)
		return app
	}
	createPreview := func(app state.App) state.App {
		t.Helper()
		slug, err := api.PRPreviewSlug(app.Slug, pr)
		must(err)
		preview, err := store.CreateApp(ctx, state.App{AccountID: owner.ID, OrgID: app.OrgID, ProjectID: app.ProjectID,
			Slug: slug, WorkloadName: app.WorkloadName, Type: state.AppTypeApp, Status: state.AppActive,
			PreviewOfSlug: app.Slug, PreviewPrNumber: pr, PreviewPrState: state.PreviewPrStateOpen, RequireAuthn: true})
		must(err)
		return preview
	}
	parent := createApp(rootSlug, rootName)
	root := createPreview(parent)
	other := createApp("other-api", "other")
	workloadApp, app := parent, root
	head, next := strings.Repeat("a", 40), strings.Repeat("c", 40)
	releaseCommit := head
	members := []string{root.ID}
	if multi {
		workloadApp = createApp("shop-api", "api")
		app = createPreview(workloadApp)
		members = append(members, app.ID)
		releaseCommit = strings.Repeat("b", 40)
	}
	must(store.RecordGitHubBinding(ctx, parent.ID, 77, repo, "main"))
	set := state.PRPreviewSet{InstallationID: 77, RepoFullName: repo, PRNumber: pr,
		CommitSHA: head, RootAppID: root.ID, MemberAppIDs: members}
	must(store.PutPRPreviewSet(ctx, set))
	createRelease := func(preview state.App, sha string) (state.Deployment, error) {
		return store.CreateDeployment(ctx, state.Deployment{AppID: preview.ID, Kind: state.DeploymentKindPreview,
			CommitSHA: sha, PRNumber: pr, SourceURL: "github://" + repo + "@" + sha, Status: state.DeployLive})
	}
	first, err := createRelease(app, releaseCommit)
	must(err)
	if multi {
		_, err := createRelease(root, head)
		must(err)
		must(store.PinPRPreviewMembers(ctx, state.PRPreviewHead{InstallationID: 77, RepoFullName: repo, PRNumber: pr, CommitSHA: head},
			map[string]string{app.ID: releaseCommit}))
	}
	advanced := make(chan state.Deployment, 1)
	var calls atomic.Int32
	const path = "/ready?message=pinned"
	previewURL := "https://" + app.Slug + ".gregale.dev" + path
	advanceOn := int32(1)
	if byURL {
		// The CLI or SDK and hosted MCP read the same stable URL. Advance
		// during the second authorized request.
		advanceOn = 2
	}
	origin := os.Getenv("GREGALE_TEST_PREVIEW_FASTAPI_URL")
	const marker = "fastapi-readiness-failed"
	expectedStatus := http.StatusOK
	if traced {
		expectedStatus = http.StatusServiceUnavailable
	}
	gateway := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		call := calls.Add(1)
		var request api.DeploymentResponseCheckRequest
		if err := json.NewDecoder(r.Body).Decode(&request); err != nil || request.AppID != app.ID ||
			request.ProjectID != app.ProjectID || request.Path != path || r.URL.Query().Get("deployment_id") != first.ID || r.Header.Get("Authorization") != "" {
			t.Errorf("request lost its selected release or leaked credentials: %s %+v (%v)", r.URL, request, err)
			w.WriteHeader(http.StatusBadRequest)
			return
		}
		if call == advanceOn {
			// The guest starts responding after the PR and its ready release have moved.
			set.CommitSHA = next
			err := store.PutPRPreviewSet(ctx, set)
			var second state.Deployment
			if err == nil {
				second, err = createRelease(app, next)
			}
			if err == nil && multi {
				_, err = createRelease(root, next)
			}
			if err != nil {
				t.Error(err)
				w.WriteHeader(http.StatusBadGateway)
				return
			}
			advanced <- second
		}
		body := first.ID + " pinned"
		status := http.StatusOK
		var trace *api.DeploymentResponseCheckTrace
		if request.Trace {
			status = http.StatusServiceUnavailable
			trace = &api.DeploymentResponseCheckTrace{RequestID: wire.NewRequestID(), TraceID: wire.NewTraceID()}
		}
		if request.Method == http.MethodHead {
			body = ""
		}
		if origin != "" {
			method := http.MethodGet
			if request.Method != "" {
				method = request.Method
			}
			req, err := http.NewRequestWithContext(r.Context(), method, origin+"/releases/"+first.ID+path, nil)
			if err != nil {
				t.Error(err)
				w.WriteHeader(http.StatusBadGateway)
				return
			}
			req.Header.Set("X-Fixture-Authorization", "private-preview")
			if trace != nil {
				req.Header.Set(api.RequestIDHeader, trace.RequestID)
				req.Header.Set("Traceparent", "00-"+trace.TraceID+"-d4ba6a3ce929d0e0-01")
			}
			res, err := http.DefaultClient.Do(req)
			if err != nil {
				t.Error(err)
				w.WriteHeader(http.StatusBadGateway)
				return
			}
			defer res.Body.Close()
			data, err := io.ReadAll(io.LimitReader(res.Body, api.DeploymentResponseCheckMaxBodyBytes))
			if err != nil || res.StatusCode != status ||
				(method == http.MethodGet && (!strings.Contains(string(data), first.ID) || !strings.Contains(string(data), "pinned"))) ||
				(method == http.MethodHead && len(data) != 0) {
				t.Errorf("private FastAPI returned %d, %q, %v", res.StatusCode, data, err)
				w.WriteHeader(http.StatusBadGateway)
				return
			}
			body = string(data)
		}
		if trace != nil {
			if origin != "" {
				logPath := os.Getenv("GREGALE_TEST_PREVIEW_TRACE_LOG")
				logs, err := os.ReadFile(logPath)
				if err != nil || !slices.Contains(strings.Split(string(logs), "\n"), trace.RequestID+" "+trace.TraceID+" "+first.ID+" "+marker) {
					t.Errorf("FastAPI did not log the selected request and release: %v", err)
					w.WriteHeader(http.StatusBadGateway)
					return
				}
			}
			trace.FinishedAt = time.Now().UTC()
			for _, event := range []struct{ deployment, trace, message string }{
				{first.ID, trace.TraceID, marker},
				{first.ID, wire.NewTraceID(), "wrong-request-marker"},
				{uuid.NewString(), trace.TraceID, "wrong-release-marker"},
			} {
				_, err := store.InsertLogEvent(ctx, state.LogEvent{AccountID: owner.ID,
					AppID: app.ID, DeploymentID: event.deployment, TraceID: event.trace, OccurredAt: trace.FinishedAt,
					Source: state.LogEventSourceRuntime, SourceEventID: uuid.NewString(), Level: "error", Message: event.message})
				if err != nil {
					t.Error(err)
					w.WriteHeader(http.StatusBadGateway)
					return
				}
			}
		}
		_ = json.NewEncoder(w).Encode(api.DeploymentResponseCheckResult{AppID: app.ID, DeploymentID: first.ID,
			Scope: api.DefaultEnvScope, ProjectID: request.ProjectID, InstanceID: uuid.NewString(), Method: request.Method, HTTPStatus: status, Body: body, Trace: trace})
	}))
	t.Cleanup(gateway.Close)

	manager, err := session.NewEphemeralManager(sessionCookieLifetime)
	must(err)
	log := slog.New(slog.NewTextHandler(io.Discard, nil))
	customer := httptest.NewServer(newServerWithDeps(store, log, "gregale.dev", noopNotifier{}, "", noopMailer{}, stubGithubdClient{}, manager, nil, time.Minute, "").
		WithGatewaydControlURL(gateway.URL).handler())
	t.Cleanup(customer.Close)
	mint := func(appID string, optIn bool) string {
		t.Helper()
		token, hash, err := api.GenerateDeployToken()
		must(err)
		scopes := []string{api.ScopeAgent, api.ScopeAppsRead}
		if optIn {
			scopes = append(scopes, api.ScopePreviewsRequest)
		}
		_, err = store.CreateDeployToken(ctx, owner.ID, appID, hash, "preview-inspection", scopes, time.Now().Add(time.Hour))
		must(err)
		return token
	}
	inspectToken, metadataToken := mint(parent.ID, true), mint(parent.ID, false)
	boundToken := inspectToken
	if multi {
		token, hash, err := api.GenerateAPIKey()
		must(err)
		_, err = store.CreateAPIKey(ctx, owner.ID, hash, "project-preview-inspection",
			[]string{api.ScopeAgent, api.ScopeAppsRead, api.ScopeDeployWrite})
		must(err)
		inspectToken = token
	}
	inspect := api.PreviewInspection{PRNumber: pr, Path: path, Workload: workload}
	assertDenied := func(token, slug string, status int) {
		t.Helper()
		_, err := api.NewClient(customer.URL, token).InspectPreview(ctx, slug, inspect)
		var failure *api.APIError
		if !errors.As(err, &failure) || failure.Problem.Status != status || calls.Load() != 0 {
			t.Fatalf("expected HTTP %d before gateway, got %v with %d probes", status, err, calls.Load())
		}
	}
	assertDenied(metadataToken, parent.Slug, http.StatusForbidden)
	assertDenied(boundToken, other.Slug, http.StatusNotFound)
	if multi {
		assertDenied(boundToken, parent.Slug, http.StatusNotFound)
		inspect.AllowedWorkloadAppIDs = []string{parent.ID}
		assertDenied(inspectToken, parent.Slug, http.StatusForbidden)
		inspect.AllowedWorkloadAppIDs = []string{workloadApp.ID}
		assertDenied(inspectToken, parent.Slug, http.StatusForbidden)
		inspect.AllowedWorkloadAppIDs = nil
		inspect.Workload = "other"
		assertDenied(inspectToken, parent.Slug, http.StatusConflict)
	}

	var liveCallCount atomic.Int32
	var liveLookup api.PreviewRequestURLLookup
	liveTraceID := wire.NewTraceID()
	if traced {
		liveLookup = api.PreviewRequestURLLookup{URL: previewURL, RequestID: recordFailedPreviewPOST(t, store, app, first, liveTraceID, &liveCallCount)}
	}

	var cliLookup *api.PreviewRequestLookup
	if byURL {
		request := api.PreviewURLInspection{URL: previewURL, Trace: traced}
		assertRefused := func(token string, req api.PreviewURLInspection, status int) {
			t.Helper()
			_, err := api.NewClient(customer.URL, token).InspectPreviewURL(ctx, req)
			var failure *api.APIError
			if !errors.As(err, &failure) || failure.Problem.Status != status || calls.Load() != 0 {
				t.Fatalf("URL request expected HTTP %d before gateway, got %v with %d probes", status, err, calls.Load())
			}
		}
		assertRefused(metadataToken, request, http.StatusForbidden)
		assertRefused(inspectToken, api.PreviewURLInspection{
			URL: api.PreviewVerificationReviewURL("gregale.dev", app.Slug, first.ID, next), Path: path,
		}, http.StatusConflict)
		assertRefused(inspectToken, api.PreviewURLInspection{URL: "https://pr-42-shop-api.example.test" + path}, http.StatusBadRequest)
		if multi {
			assertRefused(boundToken, request, http.StatusNotFound)
		}
		var result api.PreviewURLInspectionResult
		if cli := os.Getenv("GREGALE_TEST_PREVIEW_REQUEST_CLI"); cli != "" {
			args := []string{"--non-interactive", "--json", "preview", "request", previewURL}
			if traced {
				args = append(args, "--trace")
			}
			cmd := exec.CommandContext(ctx, cli, args...)
			cmd.Dir = t.TempDir()
			cmd.Env = append(os.Environ(), "GREGALE_API_URL="+customer.URL, "GREGALE_TOKEN="+inspectToken)
			raw, err := cmd.CombinedOutput()
			if err != nil || json.Unmarshal(raw, &result) != nil {
				t.Fatalf("unlinked CLI preview request = %q (%v)", raw, err)
			}
		} else {
			got, err := api.NewClient(customer.URL, inspectToken).InspectPreviewURL(ctx, request)
			must(err)
			result = got
		}
		if traced {
			if result.Trace == nil || result.Trace.Lookup == nil || result.Trace.Status != "captured" || result.HTTPStatus != expectedStatus {
				t.Fatalf("CLI/SDK did not capture 503 evidence: %+v", result)
			}
			cliLookup = result.Trace.Lookup
		}
		if result.Recheck.App != parent.Slug || result.Recheck.DeploymentID != first.ID ||
			result.DeploymentID != first.ID || result.WorkloadAppID != workloadApp.ID ||
			result.PRHeadSHA != head || result.CommitSHA != releaseCommit || !strings.Contains(result.Body, first.ID) {
			t.Fatalf("stable URL returned wrong release: %+v", result)
		}
	}

	connect := func(token string) *mcp.ClientSession {
		t.Helper()
		bridge := httptest.NewUnstartedServer(nil)
		t.Cleanup(bridge.Close)
		endpoint := "https://" + bridge.Listener.Addr().String() + "/mcp"
		bridge.Config.Handler, err = mcpmanagement.NewHTTPHandler(mcpmanagement.HTTPOptions{
			APIBase: customer.URL, ResourceURL: endpoint, RedirectURIs: []string{"http://127.0.0.1/callback"},
			Hosted: true, AgentKeys: true, AllowWrites: true, AgentKeyToolsetSelection: true, Toolsets: []string{mcpmanagement.ToolsetCore, mcpmanagement.ToolsetDiagnose},
		})
		must(err)
		bridge.StartTLS()
		client := *bridge.Client()
		toolsets := ""
		if traced {
			toolsets = "core,diagnose"
		}
		client.Transport = previewInspectionBearer{base: client.Transport, token: token, toolsets: toolsets}
		conn, err := mcp.NewClient(&mcp.Implementation{Name: "preview-inspection", Version: "1"}, nil).
			Connect(ctx, &mcp.StreamableClientTransport{Endpoint: endpoint, HTTPClient: &client, DisableStandaloneSSE: true},
				&mcp.ClientSessionOptions{ProtocolVersion: api.MCPProtocolVersion})
		must(err)
		t.Cleanup(func() { _ = conn.Close() })
		return conn
	}
	const tool = "gregale_inspect_preview"
	callTool := func(conn *mcp.ClientSession, tool string, args any, out any) {
		t.Helper()
		result, err := conn.CallTool(ctx, &mcp.CallToolParams{Name: tool, Arguments: args})
		must(err)
		raw, err := json.Marshal(result)
		must(err)
		if strings.Contains(string(raw), inspectToken) {
			t.Fatal("hosted MCP returned the credential")
		}
		if result.IsError {
			t.Fatalf("hosted preview request failed: %s", raw)
		}
		payload, err := json.Marshal(result.StructuredContent)
		must(err)
		must(json.Unmarshal(payload, out))
	}
	call := func(conn *mcp.ClientSession, args map[string]any, out any) {
		t.Helper()
		callTool(conn, tool, args, out)
	}
	metadata := connect(metadataToken)
	list, err := metadata.ListTools(ctx, nil)
	must(err)
	for _, item := range list.Tools {
		if item.Name == tool {
			t.Fatal("metadata-only agent could discover request tool")
		}
	}
	firstSession := connect(inspectToken)
	args := map[string]any{"app": parent.Slug, "pr_number": pr, "path": path}
	if workload != "" {
		args["workload"] = workload
	}
	if byURL {
		args = map[string]any{"url": previewURL}
	}
	if traced {
		args["trace"] = true
	}
	if multi {
		// A broad API credential can reach both apps, while this connection
		// consented only to the root. The guest must not see a request.
		server, err := mcpmanagement.NewServer(api.NewClient(customer.URL, inspectToken), mcpmanagement.Options{
			APIBase: customer.URL, Token: inspectToken, AllowWrites: true,
			AllowedApps: map[string]string{parent.Slug: parent.ID},
		})
		must(err)
		clientTransport, serverTransport := mcp.NewInMemoryTransports()
		session, err := server.Connect(ctx, serverTransport, nil)
		must(err)
		t.Cleanup(func() { _ = session.Close() })
		restricted, err := mcp.NewClient(&mcp.Implementation{Name: "restricted-preview", Version: "1"}, nil).Connect(ctx, clientTransport, nil)
		must(err)
		t.Cleanup(func() { _ = restricted.Close() })
		refused, err := restricted.CallTool(ctx, &mcp.CallToolParams{Name: tool, Arguments: args})
		must(err)
		if !refused.IsError || calls.Load() != advanceOn-1 {
			t.Fatal("MCP connection without sibling consent reached the guest")
		}
		raw, err := json.Marshal(refused.StructuredContent)
		must(err)
		var problem struct {
			Status int `json:"status"`
		}
		must(json.Unmarshal(raw, &problem))
		if problem.Status != http.StatusForbidden {
			t.Fatalf("MCP sibling consent returned %s", raw)
		}
	}
	var evidence struct {
		api.PreviewInspectionResult
		Recheck map[string]any `json:"recheck"`
	}
	call(firstSession, args, &evidence)
	var second state.Deployment
	select {
	case second = <-advanced:
	default:
		t.Fatal("PR did not advance while the preview request was in flight")
	}
	if evidence.DeploymentID != first.ID || evidence.CommitSHA != releaseCommit || evidence.PRHeadSHA != head ||
		evidence.Workload != "api" || evidence.WorkloadAppID != workloadApp.ID || evidence.RootSlug != root.Slug ||
		evidence.Method != http.MethodGet ||
		evidence.HTTPStatus != expectedStatus || !strings.Contains(evidence.Body, first.ID) ||
		evidence.Recheck["deployment_id"] != first.ID || evidence.Recheck["workload"] != "api" || second.ID == "" || second.ID == first.ID {
		t.Fatalf("request lost release evidence after the PR advanced: %+v", evidence)
	}
	must(firstSession.Close())
	fresh := connect(inspectToken)
	evidence.Recheck["method"] = http.MethodHead
	var rechecked api.PreviewInspectionResult
	call(fresh, evidence.Recheck, &rechecked)
	if rechecked.DeploymentID != first.ID || rechecked.CommitSHA != releaseCommit || rechecked.PRHeadSHA != next ||
		rechecked.WorkloadAppID != workloadApp.ID || rechecked.Method != http.MethodHead ||
		rechecked.HTTPStatus != http.StatusOK || rechecked.Body != "" || rechecked.BodyTruncated {
		t.Fatalf("fresh bridge lost the pinned release: %+v", rechecked)
	}
	if byURL {
		deploymentHost := hostidentity.BuildDeploymentHost(hostidentity.DeploySuffix(), first.Revision, app.Slug)
		if deploymentHost == "" {
			t.Fatal("missing exact deployment hostname")
		}
		var exact api.PreviewURLInspectionResult
		call(fresh, map[string]any{"url": "https://" + deploymentHost + path, "method": "HEAD"}, &exact)
		if exact.DeploymentID != first.ID || exact.WorkloadAppID != workloadApp.ID || exact.CommitSHA != releaseCommit ||
			exact.PRHeadSHA != next || exact.Recheck.DeploymentID != first.ID || exact.Body != "" {
			t.Fatalf("exact URL moved to the new release: %+v", exact)
		}
	}

	if cli := os.Getenv("GREGALE_TEST_PREVIEW_REQUEST_CLI"); cli != "" {
		cmd := exec.CommandContext(ctx, cli, "--non-interactive", "--json", "preview", "request", path,
			"--app", parent.Slug, "--workload", "api", "--deployment", first.ID)
		cmd.Env = append(os.Environ(), "GREGALE_API_URL="+customer.URL, "GREGALE_TOKEN="+inspectToken)
		raw, err := cmd.CombinedOutput()
		var result api.PreviewInspectionResult
		if err != nil || json.Unmarshal(raw, &result) != nil ||
			result.DeploymentID != first.ID || result.CommitSHA != releaseCommit || result.PRHeadSHA != next || !strings.Contains(result.Body, first.ID) {
			t.Fatalf("CLI release evidence = %q (%v)", raw, err)
		}
	}
	must(store.MarkDeploymentSuperseded(ctx, first.ID))
	if traced {
		if evidence.Trace == nil || evidence.Trace.Lookup == nil || evidence.Trace.Status != "captured" ||
			cliLookup == nil || evidence.Trace.RequestID == cliLookup.RequestID {
			t.Fatalf("MCP and CLI did not capture distinct requests: %+v", evidence.Trace)
		}
		const evidenceTool = "gregale_get_preview_request_evidence"
		before := calls.Load()
		var retained api.PreviewRequestEvidence
		diagnostic := connect(inspectToken)
		callTool(diagnostic, evidenceTool, *evidence.Trace.Lookup, &retained)
		if retained.RequestID != evidence.Trace.RequestID || retained.TraceID != evidence.Trace.TraceID ||
			retained.DeploymentID != first.ID || retained.CommitSHA != releaseCommit || retained.HTTPStatus != http.StatusServiceUnavailable ||
			retained.LogsStatus != "available" || len(retained.Logs) != 1 || retained.Logs[0].Message != marker {
			t.Fatalf("fresh session returned wrong request evidence: %+v", retained)
		}
		lookup := *cliLookup
		client := api.NewClient(customer.URL, inspectToken)
		if cli := os.Getenv("GREGALE_TEST_PREVIEW_REQUEST_CLI"); cli != "" {
			cmd := exec.CommandContext(ctx, cli, "--non-interactive", "--json", "preview", "trace", lookup.RequestID,
				"--app", lookup.App, "--workload-app", lookup.WorkloadApp, "--deployment", lookup.DeploymentID)
			cmd.Env = append(os.Environ(), "GREGALE_API_URL="+customer.URL, "GREGALE_TOKEN="+inspectToken)
			raw, err := cmd.CombinedOutput()
			var observed api.PreviewRequestEvidence
			if err != nil || json.Unmarshal(raw, &observed) != nil || observed.PreviewRequestLookup != lookup || len(observed.Logs) != 1 || observed.Logs[0].Message != marker {
				t.Fatalf("CLI preview trace = %s (%v)", raw, err)
			}
		}
		lookup.DeploymentID = second.ID
		_, err := client.GetPreviewRequestEvidence(ctx, lookup)
		var failure *api.APIError
		if !errors.As(err, &failure) || failure.Problem.Status != http.StatusNotFound {
			t.Fatalf("replacement deployment matched the old request: %v", err)
		}
		refused, err := connect(boundToken).CallTool(ctx, &mcp.CallToolParams{Name: evidenceTool, Arguments: *cliLookup})
		if err == nil && !refused.IsError {
			t.Fatal("app-bound preview credential read diagnostic evidence")
		}
		limitedServer, err := mcpmanagement.NewServer(client, mcpmanagement.Options{
			APIBase: customer.URL, Token: inspectToken, Toolsets: []string{mcpmanagement.ToolsetDiagnose},
			AllowedApps:  map[string]string{parent.Slug: parent.ID, workloadApp.Slug: workloadApp.ID},
			Environments: &mcpmanagement.EnvironmentConsent{RequestReadApps: map[string]string{parent.Slug: parent.ID}},
		})
		must(err)
		clientTransport, serverTransport := mcp.NewInMemoryTransports()
		limitedSession, err := limitedServer.Connect(ctx, serverTransport, nil)
		must(err)
		t.Cleanup(func() { _ = limitedSession.Close() })
		limited, err := mcp.NewClient(&mcp.Implementation{Name: "limited-diagnostics", Version: "1"}, nil).Connect(ctx, clientTransport, nil)
		must(err)
		t.Cleanup(func() { _ = limited.Close() })
		refused, err = limited.CallTool(ctx, &mcp.CallToolParams{Name: evidenceTool, Arguments: *cliLookup})
		must(err)
		raw, err := json.Marshal(refused.StructuredContent)
		must(err)
		if !refused.IsError || !strings.Contains(string(raw), "request_access_denied") || strings.Contains(string(raw), marker) {
			t.Fatalf("connection without workload diagnostic consent returned %s", raw)
		}
		var live api.PreviewRequestEvidence
		callTool(diagnostic, evidenceTool, map[string]any{"url": liveLookup.URL, "request_id": liveLookup.RequestID}, &live)
		assertLiveEvidence := func(result api.PreviewRequestEvidence) {
			t.Helper()
			if result.RequestID != liveLookup.RequestID || result.TraceID != liveTraceID ||
				result.DeploymentID != first.ID || result.CommitSHA != releaseCommit || result.HTTPStatus != http.StatusServiceUnavailable ||
				result.Method != http.MethodPost || len(result.Logs) != 1 || result.Logs[0].Message != "fastapi-post-failed" {
				t.Fatalf("wrong retained live request: %+v", result)
			}
		}
		assertLiveEvidence(live)
		if cli := os.Getenv("GREGALE_TEST_PREVIEW_REQUEST_CLI"); cli != "" {
			cmd := exec.CommandContext(ctx, cli, "--non-interactive", "--json", "preview", "trace", liveLookup.RequestID, "--url", liveLookup.URL)
			cmd.Dir = t.TempDir()
			cmd.Env = append(os.Environ(), "GREGALE_API_URL="+customer.URL, "GREGALE_TOKEN="+inspectToken)
			raw, err := cmd.CombinedOutput()
			var result api.PreviewRequestEvidence
			if err != nil || json.Unmarshal(raw, &result) != nil {
				t.Fatalf("CLI trace by URL = %s (%v)", raw, err)
			}
			assertLiveEvidence(result)
		}
		successorURL := "https://" + hostidentity.BuildDeploymentHost(hostidentity.DeploySuffix(), second.Revision, app.Slug)
		for _, bad := range []struct {
			lookup api.PreviewRequestURLLookup
			status int
		}{
			{api.PreviewRequestURLLookup{URL: successorURL, RequestID: liveLookup.RequestID}, http.StatusNotFound},
			{api.PreviewRequestURLLookup{URL: liveLookup.URL, RequestID: liveTraceID}, http.StatusNotFound},
			{api.PreviewRequestURLLookup{URL: liveLookup.URL, RequestID: liveLookup.RequestID, AllowedAppIDs: []string{parent.ID}}, http.StatusForbidden},
		} {
			_, err := client.GetPreviewRequestEvidenceByURL(ctx, bad.lookup)
			if !errors.As(err, &failure) || failure.Problem.Status != bad.status {
				t.Fatalf("URL lookup expected HTTP %d, got %v", bad.status, err)
			}
		}
		if liveCallCount.Load() != 1 {
			t.Fatalf("live preview handled %d POSTs", liveCallCount.Load())
		}
		t.Logf("Live POST %s returned 503 on %s, matched %q after the PR advanced to %s", live.RequestID, live.DeploymentID, live.Logs[0].Message, second.ID)
		if calls.Load() != before {
			t.Fatal("preview diagnostics ran another guest request")
		}
		t.Logf("503 request %s on retained deployment %s matched %q after PR advanced to %s", retained.RequestID, first.ID, marker, second.ID)
	}
	t.Logf("GET and fresh MCP HEAD observed exact deployment %s at %s after PR advanced to %s", first.ID, releaseCommit, second.ID)
	before := calls.Load()
	_, err = api.NewClient(customer.URL, inspectToken).InspectPreview(ctx, parent.Slug,
		api.PreviewInspection{DeploymentID: first.ID, Path: path, Workload: workload})
	var failure *api.APIError
	if !errors.As(err, &failure) || failure.Problem.Status != http.StatusConflict || calls.Load() != before {
		t.Fatalf("retired deployment should fail without probing its successor: %v", err)
	}
}

type previewInspectionBearer struct {
	base     http.RoundTripper
	token    string
	toolsets string
}

func (tr previewInspectionBearer) RoundTrip(r *http.Request) (*http.Response, error) {
	request := r.Clone(r.Context())
	request.Header.Set("Authorization", "Bearer "+tr.token)
	if tr.toolsets != "" {
		request.Header.Set("Gregale-MCP-Toolsets", tr.toolsets)
	}
	return tr.base.RoundTrip(request)
}

func recordFailedPreviewPOST(t *testing.T, store *state.MemStore, app state.App, dep state.Deployment, traceID string, calls *atomic.Int32) string {
	t.Helper()
	ctx := t.Context()
	id := wire.NewRequestID()
	origin := os.Getenv("GREGALE_TEST_PREVIEW_LIVE_FASTAPI_URL")
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodPost || r.Header.Get("X-Fixture-Authorization") != "private-preview" {
			w.WriteHeader(http.StatusUnauthorized)
			return
		}
		calls.Add(1)
		status := http.StatusServiceUnavailable
		if origin != "" {
			req, err := http.NewRequestWithContext(r.Context(), r.Method, origin+"/releases/"+dep.ID+"/checkout", r.Body)
			if err != nil {
				t.Error(err)
				w.WriteHeader(http.StatusBadGateway)
				return
			}
			req.Header.Set("X-Fixture-Authorization", "private-preview")
			req.Header.Set(api.RequestIDHeader, id)
			req.Header.Set("Traceparent", "00-"+traceID+"-d4ba6a3ce929d0e0-01")
			res, err := http.DefaultClient.Do(req)
			if err != nil {
				t.Error(err)
				w.WriteHeader(http.StatusBadGateway)
				return
			}
			defer res.Body.Close()
			status = res.StatusCode
			raw, err := os.ReadFile(os.Getenv("GREGALE_TEST_PREVIEW_TRACE_LOG"))
			if err != nil || !strings.Contains(string(raw), id+" "+traceID+" "+dep.ID+" fastapi-post-failed") {
				t.Errorf("FastAPI did not log the POST correlation: %v", err)
				w.WriteHeader(http.StatusBadGateway)
				return
			}
		}
		now := time.Now().UTC()
		row := state.RequestTelemetryInsert{EventID: uuid.NewString(), PublicRequestID: id, Params: sqlc.InsertRequestTelemetryParams{
			AccountID: state.NewPgtypeUUID(uuid.MustParse(app.AccountID)), AppID: state.NewPgtypeUUID(uuid.MustParse(app.ID)),
			DeploymentID: state.NewPgtypeUUID(uuid.MustParse(dep.ID)), ReceivedAt: state.NewPgtypeTime(now),
			TraceID: pgtype.Text{String: traceID, Valid: true}, Route: "POST /checkout", Method: r.Method, Status: int32(status), Count: 1,
		}}
		event, err := row.LogEvent()
		if err == nil {
			// MemStore uses the original string encoding of its UUIDs.
			event.AccountID, event.AppID, event.DeploymentID = app.AccountID, app.ID, dep.ID
			_, err = store.InsertLogEvent(ctx, event)
		}
		if err == nil {
			_, err = store.InsertLogEvent(ctx, state.LogEvent{AccountID: app.AccountID, AppID: app.ID, DeploymentID: dep.ID,
				TraceID: traceID, OccurredAt: now, Source: state.LogEventSourceRuntime, SourceEventID: uuid.NewString(), Message: "fastapi-post-failed"})
		}
		if err != nil {
			t.Error(err)
			w.WriteHeader(http.StatusBadGateway)
			return
		}
		w.Header().Set(api.RequestIDHeader, id)
		w.WriteHeader(status)
	}))
	defer server.Close()
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, server.URL+"/checkout", strings.NewReader("checkout"))
	if err != nil {
		t.Fatal(err)
	}
	req.Header.Set("X-Fixture-Authorization", "private-preview")
	res, err := server.Client().Do(req)
	if err != nil {
		t.Fatal(err)
	}
	defer res.Body.Close()
	if res.StatusCode != http.StatusServiceUnavailable || api.ResponseRequestID(res.Header) != id {
		t.Fatalf("POST returned HTTP %d, request ID %q", res.StatusCode, api.ResponseRequestID(res.Header))
	}
	return id
}
