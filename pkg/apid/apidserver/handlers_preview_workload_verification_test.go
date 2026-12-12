package apidserver

import (
	"archive/tar"
	"compress/gzip"
	"context"
	"encoding/json"
	"fmt"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/modelcontextprotocol/go-sdk/mcp"
	githubdpb "github.com/onebox-faas/faas/api/proto/onebox/faas/githubd/v1"
	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/apihostingreceipt"
	"github.com/onebox-faas/faas/pkg/frameworkprofile"
	"github.com/onebox-faas/faas/pkg/imaged"
	"github.com/onebox-faas/faas/pkg/mcpmanagement"
	"github.com/onebox-faas/faas/pkg/platformflags"
	"github.com/onebox-faas/faas/pkg/session"
	"github.com/onebox-faas/faas/pkg/state"
	"github.com/onebox-faas/faas/pkg/verifycontract"
	"github.com/onebox-faas/faas/pkg/wire"
)

func TestPrivateMultiWorkloadPreviewResponseChecks(t *testing.T) {
	ctx := t.Context()
	must := func(err error) {
		t.Helper()
		if err != nil {
			t.Fatal(err)
		}
	}
	store := state.NewMemStore()
	owner, err := store.CreateAccount(ctx, "multi-workload-http@example.com", api.PlanPro)
	must(err)
	createPreview := func(slug string) state.App {
		t.Helper()
		parent, err := store.CreateApp(ctx, state.App{AccountID: owner.ID, Slug: slug, Type: state.AppTypeApp, Status: state.AppActive})
		must(err)
		preview, err := store.CreateApp(ctx, state.App{AccountID: owner.ID, Slug: "pr-42-" + slug, Type: state.AppTypeApp,
			Status: state.AppActive, PreviewOfSlug: parent.Slug, PreviewPrNumber: 42,
			PreviewPrState: state.PreviewPrStateOpen, RequireAuthn: true, RootDir: slug})
		must(err)
		return preview
	}
	web, backend := createPreview("web"), createPreview("api")
	head, next := strings.Repeat("a", 40), strings.Repeat("b", 40)
	set := state.PRPreviewSet{InstallationID: 77, RepoFullName: "octo/shop", PRNumber: 42,
		CommitSHA: head, RootAppID: web.ID, MemberAppIDs: []string{web.ID, backend.ID}}
	must(store.PutPRPreviewSet(ctx, set))
	dir := t.TempDir()
	archive := filepath.Join(dir, "source.tar.gz")
	file, err := os.Create(archive)
	must(err)
	zip := gzip.NewWriter(file)
	tarball := tar.NewWriter(zip)
	digests := make(map[string]string)
	for _, app := range []state.App{web, backend} {
		checkPath := "/ready"
		if app.ID == web.ID {
			checkPath = "/web-ready"
		}
		contractYAML := fmt.Sprintf("version: 1\npreview_response_check: ready\nchecks:\n  - name: ready\n    http: {path: %s}\n", checkPath)
		contract, err := verifycontract.ParseYAML([]byte(contractYAML))
		must(err)
		canonical, digest, err := contract.Canonical()
		must(err)
		digests[app.ID] = digest
		_, err = store.PutAppVerificationContract(ctx, state.VerificationContract{AppID: app.ID,
			AccountID: owner.ID, Contract: canonical, SHA256: digest, CheckCount: 1}, nil)
		must(err)
		must(tarball.WriteHeader(&tar.Header{Name: "repo/" + app.RootDir + "/gregale.verify.yaml", Mode: 0600, Size: int64(len(contractYAML))}))
		_, err = tarball.Write([]byte(contractYAML))
		must(err)
	}
	must(tarball.Close())
	must(zip.Close())
	must(file.Close())

	bridge := githubdBridge{store: store}
	candidate := func(app state.App) state.Deployment {
		t.Helper()
		pinned, err := bridge.previewResponseContract(ctx, app, &githubdpb.EnqueueBuildRequest{
			DeliveryId: "preview:" + set.CommitSHA, CommitSha: set.CommitSHA, RepoFullName: set.RepoFullName,
			PullRequestNumber: int32(set.PRNumber), SourcePath: archive,
		})
		must(err)
		digest := digests[app.ID]
		if pinned != digest {
			t.Fatalf("%s contract digest = %q, want %q", app.Slug, pinned, digest)
		}
		stages, err := json.Marshal(state.StageState{PreviewResponseContractSHA: pinned})
		must(err)
		dep, err := store.CreateDeployment(ctx, state.Deployment{AppID: app.ID, Kind: state.DeploymentKindPreview,
			PRNumber: set.PRNumber, CommitSHA: set.CommitSHA, Scope: api.DefaultEnvScope, StageState: stages,
			OverrideHealthcheck: json.RawMessage(`{"path":"/healthz"}`)})
		must(err)
		must(store.UpdateDeploymentStatus(ctx, dep.ID, state.DeploySnapshotting, ""))
		return dep
	}
	frontend, failed := candidate(web), candidate(backend)
	fastAPIOrigin := os.Getenv("GREGALE_TEST_NATIVE_PREVIEW_FASTAPI_URL")
	webOrigin := os.Getenv("GREGALE_TEST_WORKLOAD_HTTP_WEB_URL")
	gateway := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		token := r.Header.Get(apihostingreceipt.PlatformSmokeTokenHeader)
		deployment := r.Header.Get(apihostingreceipt.PlatformSmokeDeploymentHeader)
		checkPath := "/ready"
		if deployment == frontend.ID {
			checkPath = "/web-ready"
		}
		if token == "" || deployment == "" || r.Method != http.MethodGet || (r.URL.Path != checkPath && r.URL.Path != "/healthz") {
			t.Errorf("unexpected verification probe for %s: %s %s", deployment, r.Method, r.URL.Path)
			w.WriteHeader(http.StatusForbidden)
			return
		}
		w.Header().Set(apihostingreceipt.ServedDeploymentHeader, deployment)
		w.Header().Set(apihostingreceipt.ServedResponseHeader, apihostingreceipt.CandidateResponseProof(deployment, token))
		if r.URL.Path == "/healthz" {
			w.WriteHeader(http.StatusOK)
			return
		}
		id := wire.NewRequestID()
		traceparent := r.Header.Get("Traceparent")
		code := http.StatusOK
		if deployment == failed.ID {
			code = http.StatusServiceUnavailable
		}
		origin, logPath := fastAPIOrigin, os.Getenv("GREGALE_TEST_NATIVE_PREVIEW_LOG")
		if deployment == frontend.ID {
			origin, logPath = webOrigin, os.Getenv("GREGALE_TEST_WORKLOAD_HTTP_WEB_LOG")
		}
		if origin != "" {
			trace := strings.Split(traceparent, "-")
			if len(trace) != 4 {
				t.Error("candidate request did not include a valid traceparent")
				w.WriteHeader(http.StatusBadRequest)
				return
			}
			req, err := http.NewRequestWithContext(r.Context(), http.MethodGet, fmt.Sprintf("%s/native/%s%s/%d", origin, deployment, checkPath, code), nil)
			if err == nil {
				req.Header.Set("X-Fixture-Authorization", "private-preview")
				req.Header.Set("Traceparent", traceparent)
				req.Header.Set(api.RequestIDHeader, id)
				var response *http.Response
				response, err = http.DefaultClient.Do(req)
				if err == nil {
					_ = response.Body.Close()
					log, logErr := os.ReadFile(logPath)
					if logErr != nil || response.StatusCode != code || !strings.Contains(string(log), id+" "+trace[1]+" "+deployment) {
						err = fmt.Errorf("workload did not return HTTP %d for deployment %s", code, deployment)
					}
				}
			}
			if err != nil {
				t.Error(err)
				w.WriteHeader(http.StatusBadGateway)
				return
			}
		}
		w.Header().Set(api.RequestIDHeader, id)
		w.WriteHeader(code)
	}))
	t.Cleanup(gateway.Close)
	verifier := imaged.ContractVerification{Store: store, Released: func(platformflags.Subject) bool { return true },
		Verifier: apihostingreceipt.Verifier{BaseURL: gateway.URL, Authorize: func(context.Context, string, string, time.Time) error { return nil }}}
	finish := func(app state.App, dep state.Deployment, wantStatus string) state.Deployment {
		t.Helper()
		smoke, err := imaged.ApplyVerificationContract(ctx, verifier, app, dep, apihostingreceipt.SmokeResult{
			Status: apihostingreceipt.SmokeVerified, DeploymentID: dep.ID, Authentication: apihostingreceipt.AuthenticationPlatformChallenge,
		})
		must(err)
		if smoke.Status != wantStatus || smoke.PreviewResponseCheck == nil {
			t.Fatalf("unexpected %s check: %+v", app.Slug, smoke)
		}
		raw, err := apihostingreceipt.Encode(apihostingreceipt.Receipt{SchemaVersion: apihostingreceipt.SchemaVersion,
			DeploymentID: dep.ID, AppID: app.ID, Profile: frameworkprofile.Profile{Version: "1"},
			Source: apihostingreceipt.Source{Kind: "preview", CommitSHA: dep.CommitSHA}, Smoke: smoke})
		must(err)
		if wantStatus == apihostingreceipt.SmokeFailed {
			changed, err := store.FailDeploymentWithHostingReceipt(ctx, dep.ID, raw, api.CodeDeploymentVerificationContractFailed, "response failed")
			must(err)
			if !changed {
				t.Fatal("backend failure was not committed")
			}
		} else {
			_, err := store.UpsertDeploymentHostingReceipt(ctx, dep.ID, raw)
			must(err)
			must(store.UpdateDeploymentStatus(ctx, dep.ID, state.DeployLive, ""))
		}
		dep, err = store.DeploymentByID(ctx, dep.ID)
		must(err)
		return dep
	}
	frontend = finish(web, frontend, apihostingreceipt.SmokeVerified)

	sessions, err := session.NewEphemeralManager(sessionCookieLifetime)
	must(err)
	server := newServerWithDeps(store, slog.New(slog.NewTextHandler(t.Output(), &slog.HandlerOptions{Level: slog.LevelError})), "gregale.dev",
		noopNotifier{}, "", noopMailer{}, stubGithubdClient{}, sessions, nil, time.Minute, "")
	customer := httptest.NewServer(server.handler())
	t.Cleanup(customer.Close)
	token, hash, err := api.GenerateAPIKey()
	must(err)
	_, err = store.CreateAPIKey(ctx, owner.ID, hash, "workload-http", []string{api.ScopeAgent, api.ScopeAppsRead})
	must(err)
	client := api.NewClient(customer.URL, token)

	// The selected frontend is live, but the exact PR environment still
	// depends on the backend. This fixture has no browser check.
	selected := frontend
	selected.StageState = json.RawMessage(`{"history":[{"name":"readiness","status":"completed"}]}`)
	if readiness, err := server.releasePreviewReadiness(ctx, selected); err != nil || readiness != api.PreviewReadinessPending {
		t.Fatalf("the commit follower ignored the pending sibling: %s (%v)", readiness, err)
	}
	failed = finish(backend, failed, apihostingreceipt.SmokeFailed)
	status, err := client.GetPreviewEnvironmentStatus(ctx, web.Slug)
	must(err)
	checks := status.Diagnosis.WorkloadVerifications
	if status.Ready || status.Phase != "failed" || status.Diagnosis.VerificationStatus != api.PreviewVerificationFailed ||
		len(checks) != 2 || checks[0].DeploymentID != frontend.ID || checks[0].Result == nil || !checks[0].Result.Verified ||
		checks[0].ContractSHA256 != digests[web.ID] || checks[0].Result.CheckedPath != "/web-ready" ||
		checks[1].DeploymentID != failed.ID || checks[1].Status != api.PreviewVerificationFailed ||
		checks[1].ContractSHA256 != digests[backend.ID] || checks[1].Result == nil || checks[1].Result.HTTPStatus != 503 || checks[1].Result.Diagnostics == nil {
		t.Fatalf("failed workload did not block the PR: %+v", status.Diagnosis)
	}
	if readiness, err := server.releasePreviewReadiness(ctx, selected); err != nil || readiness != api.PreviewReadinessFailed {
		t.Fatalf("the commit follower ignored the failed sibling: %s (%v)", readiness, err)
	}
	if got := checks[0].Result.ReviewURL; got != api.PreviewDeploymentReviewURL("api.gregale.dev", web.Slug, frontend.ID) {
		t.Fatalf("verified workload dashboard link = %q", got)
	}
	if got := checks[1].Result.Diagnostics.URL; got != api.PreviewFailureDiagnosticsURL("api.gregale.dev", backend.Slug, failed.ID) {
		t.Fatalf("failed workload dashboard link = %q", got)
	}
	lookup := checks[1].Result.Diagnostics.Lookup
	if cli := os.Getenv("GREGALE_TEST_WORKLOAD_HTTP_CLI"); cli != "" {
		cmd := exec.CommandContext(ctx, cli, "--non-interactive", "--json", "preview", "wait", web.Slug, "--commit", head)
		cmd.Env = append(os.Environ(), "GREGALE_API_URL="+customer.URL, "GREGALE_TOKEN="+token)
		out, err := cmd.Output()
		var view struct {
			Environment *api.PreviewEnvironmentStatusResponse `json:"environment"`
		}
		if err == nil || json.Unmarshal(out, &view) != nil || view.Environment == nil || view.Environment.Ready ||
			!strings.Contains(string(out), lookup.RequestID) {
			t.Fatalf("preview wait did not report the failed exact workload: %s (%v)", out, err)
		}
	}

	mcpServer := httptest.NewUnstartedServer(nil)
	t.Cleanup(mcpServer.Close)
	mcpURL := "https://" + mcpServer.Listener.Addr().String() + "/mcp"
	mcpServer.Config.Handler, err = mcpmanagement.NewHTTPHandler(mcpmanagement.HTTPOptions{
		APIBase: customer.URL, ResourceURL: mcpURL, RedirectURIs: []string{"http://127.0.0.1/callback"},
		Hosted: true, AgentKeys: true, AgentKeyToolsetSelection: true, Toolsets: []string{mcpmanagement.ToolsetCore, mcpmanagement.ToolsetDiagnose},
	})
	must(err)
	mcpServer.StartTLS()
	call := func(name string, args, output any) {
		t.Helper()
		httpClient := *mcpServer.Client()
		httpClient.Transport = previewInspectionBearer{base: httpClient.Transport, token: token, toolsets: "core,diagnose"}
		conn, err := mcp.NewClient(&mcp.Implementation{Name: "multi-workload-http-test", Version: "1"}, nil).
			Connect(ctx, &mcp.StreamableClientTransport{Endpoint: mcpURL, HTTPClient: &httpClient, DisableStandaloneSSE: true},
				&mcp.ClientSessionOptions{ProtocolVersion: api.MCPProtocolVersion})
		must(err)
		defer conn.Close()
		result, err := conn.CallTool(ctx, &mcp.CallToolParams{Name: name, Arguments: args})
		must(err)
		raw, err := json.Marshal(result.StructuredContent)
		must(err)
		if result.IsError || json.Unmarshal(raw, output) != nil {
			t.Fatalf("%s returned %s", name, raw)
		}
	}
	var projected struct {
		Diagnosis *api.PreviewEnvironmentDiagnosis `json:"diagnosis"`
	}
	call("gregale_get_preview", map[string]any{"app": web.PreviewOfSlug, "pr_number": set.PRNumber}, &projected)
	if projected.Diagnosis == nil || len(projected.Diagnosis.WorkloadVerifications) != 2 ||
		projected.Diagnosis.WorkloadVerifications[1].Result.Diagnostics == nil ||
		projected.Diagnosis.WorkloadVerifications[1].Result.Diagnostics.Lookup != lookup {
		t.Fatalf("hosted MCP lost the exact backend lookup: %+v", projected.Diagnosis)
	}

	set.CommitSHA = next
	must(store.PutPRPreviewSet(ctx, set))
	must(store.PinPRPreviewMembers(ctx, state.PRPreviewHead{InstallationID: set.InstallationID, RepoFullName: set.RepoFullName,
		PRNumber: set.PRNumber, CommitSHA: next}, map[string]string{web.ID: head}))
	fixed := finish(backend, candidate(backend), apihostingreceipt.SmokeVerified)
	status, err = client.GetPreviewEnvironmentStatus(ctx, web.Slug)
	must(err)
	checks = status.Diagnosis.WorkloadVerifications
	if !status.Ready || status.Diagnosis.VerificationStatus != api.PreviewVerificationVerified ||
		len(checks) != 2 || checks[0].CommitSHA != head || checks[0].DeploymentID != frontend.ID ||
		checks[1].CommitSHA != next || checks[1].DeploymentID != fixed.ID || checks[1].Result == nil || checks[1].Result.HTTPStatus != 200 {
		t.Fatalf("replacement did not clear the check for the exact selected releases: %+v", status.Diagnosis)
	}
	if readiness, err := server.releasePreviewReadiness(ctx, selected); err != nil || readiness != api.PreviewReadinessSuperseded {
		t.Fatalf("the older frontend watch used the newer head's readiness: %s (%v)", readiness, err)
	}
	selectedBackend := fixed
	selectedBackend.StageState = selected.StageState
	if readiness, err := server.releasePreviewReadiness(ctx, selectedBackend); err != nil || readiness != api.PreviewReadinessReady {
		t.Fatalf("the current head did not use its pinned frontend: %s (%v)", readiness, err)
	}
	if file := os.Getenv("GREGALE_TEST_WORKLOAD_HTTP_RECEIPTS"); file != "" {
		raw, err := json.Marshal([]state.Deployment{frontend, failed, fixed})
		must(err)
		must(os.WriteFile(file, raw, 0600))
	}
	set.CommitSHA = strings.Repeat("c", 40)
	must(store.PutPRPreviewSet(ctx, set))
	var evidence api.PreviewRequestEvidence
	call("gregale_get_preview_request_evidence", lookup, &evidence)
	if evidence.PreviewRequestLookup != lookup || evidence.HTTPStatus != 503 || evidence.CommitSHA != head {
		t.Fatalf("fresh MCP session reopened the wrong response: %+v", evidence)
	}
	t.Logf("Workload %s failed at %s (HTTP 503), recovered at %s (HTTP 200), and reopened the original response after another push",
		backend.Slug, failed.ID, fixed.ID)
}
