package mcpmanagement

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"reflect"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/modelcontextprotocol/go-sdk/mcp"
	"github.com/onebox-faas/faas/pkg/api"
)

func TestPreviewReviewMCPAppsDiscoveryAndFallback(t *testing.T) {
	const app, slug, repo = "alpha", "pr-42-alpha", "octo/api"
	const rootID, parentID = "preview-app-id", "parent-app-id"
	const pullRequestURL = "https://github.com/Octo/API/pull/42/files?diff=split#changed-file"
	const firstID, nextID = "11111111-1111-4111-8111-111111111111", "22222222-2222-4222-8222-222222222222"
	firstHead, nextHead := strings.Repeat("a", 40), strings.Repeat("b", 40)
	logs := "https://gregale.dev/dashboard/apps/" + slug + "?deployment=" + firstID + "&tab=Deployments"
	member := api.PreviewEnvironmentMemberResponse{AppID: rootID, Slug: slug, DeploymentID: firstID, DeploymentStatus: "failed"}
	preview := api.AppResponse{ID: rootID, Slug: slug, PreviewOfSlug: app, PreviewPRNumber: 42}
	var advanced atomic.Bool
	var logReads atomic.Int32
	backend := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodGet {
			t.Errorf("preview review sent %s", r.Method)
		}
		var result any
		switch r.URL.Path {
		case "/v1/apps/" + app:
			result = api.AppResponse{Slug: app, ID: parentID}
		case "/v1/preview/" + slug:
			result = api.PreviewResourceResponse{App: preview, LatestDeployment: &api.DeploymentResponse{ID: "stale-deployment"}}
		case "/v1/deployments/" + firstID:
			result = api.DeploymentResponse{ID: firstID, AppID: rootID, CommitSHA: firstHead, PRNumber: 42,
				Kind: "preview", Status: "failed", Scope: api.DefaultEnvScope}
		case "/v1/deployments/" + firstID + "/logs":
			logReads.Add(1)
			if r.URL.Query().Get("follow") != "0" {
				t.Error("preview evidence must request a bounded log snapshot")
			}
			w.Header().Set("Content-Type", "text/event-stream")
			_, _ = w.Write([]byte("event: log\ndata: {\"line\":\"FastAPI build failed\",\"stream\":\"stderr\"}\n\nevent: end\ndata: {}\n\n"))
			return
		case "/v1/preview/" + slug + "/environment":
			env := api.PreviewEnvironmentStatusResponse{RootSlug: slug, RepoFullName: repo, PRNumber: 42,
				CommitSHA: firstHead, Phase: "failed", Members: []api.PreviewEnvironmentMemberResponse{member},
				Diagnosis: &api.PreviewEnvironmentDiagnosis{CommitSHA: firstHead, Phase: "failed", VerificationStatus: "pending",
					Failure: &api.PreviewEnvironmentFailure{Stage: "image_build", ParentApp: app, DeploymentID: firstID,
						CommitSHA: firstHead, LogsURL: logs}, NextAction: "Inspect the exact build logs."}}
			if advanced.Load() {
				env.CommitSHA, env.Phase = nextHead, "live"
				env.Members[0].DeploymentID, env.Members[0].DeploymentStatus = nextID, "live"
				env.Diagnosis = &api.PreviewEnvironmentDiagnosis{CommitSHA: nextHead, Phase: "live", VerificationStatus: "verified",
					Verification: &api.PreviewVerificationResponse{RootSlug: slug, CommitSHA: nextHead, DeploymentID: nextID,
						HTTPStatus: 200, Verified: true, CheckedAt: time.Now(), ReviewURL: api.PreviewDeploymentReviewURL("gregale.dev", slug, nextID)}}
			}
			env.Reproduction = &api.PreviewReproductionPlan{PreviewSlug: slug, ParentApp: app, RepoFullName: repo, PRNumber: 42,
				CommitSHA: env.CommitSHA, SourceRoot: ".", DeploymentID: env.Members[0].DeploymentID, Command: "untrusted command"}
			result = env
		default:
			t.Errorf("unexpected request %s", r.URL.Path)
			http.NotFound(w, r)
			return
		}
		_ = json.NewEncoder(w).Encode(result)
	}))
	t.Cleanup(backend.Close)
	server, err := NewServer(api.NewClient(backend.URL, "fixture"), Options{APIBase: backend.URL,
		AllowedApps: map[string]string{app: parentID}})
	if err != nil {
		t.Fatal(err)
	}
	remote := httptest.NewServer(mcp.NewStreamableHTTPHandler(func(*http.Request) *mcp.Server { return server },
		&mcp.StreamableHTTPOptions{Stateless: true, JSONResponse: true}))
	t.Cleanup(remote.Close)
	ctx, cancel := context.WithTimeout(t.Context(), 20*time.Second)
	defer cancel()
	connect := func(caps *mcp.ClientCapabilities) *mcp.ClientSession {
		t.Helper()
		client := mcp.NewClient(&mcp.Implementation{Name: "preview-review-test", Version: "1"},
			&mcp.ClientOptions{Capabilities: caps})
		session, err := client.Connect(ctx, &mcp.StreamableClientTransport{Endpoint: remote.URL, DisableStandaloneSSE: true},
			&mcp.ClientSessionOptions{ProtocolVersion: "2026-07-28"})
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { _ = session.Close() })
		return session
	}
	ui := connect(&mcp.ClientCapabilities{Extensions: map[string]any{
		mcpAppExtension: map[string]any{"mimeTypes": []string{mcpAppMIMEType}},
	}})
	textOnly := connect(&mcp.ClientCapabilities{})
	for _, test := range []struct {
		session *mcp.ClientSession
		app     bool
	}{{ui, true}, {textOnly, false}} {
		page, err := test.session.ListTools(ctx, nil)
		if err != nil {
			t.Fatal(err)
		}
		wanted := map[string]string{previewReviewTool: previewReviewURI, getDeploymentRebuildTool: rebuildWatchURI, getGitHubPushReleaseTool: githubPushWatchURI}
		for _, tool := range page.Tools {
			if uri, ok := wanted[tool.Name]; ok {
				meta, _ := tool.Meta["ui"].(map[string]any)
				if (meta["resourceUri"] == uri) != test.app || !tool.Annotations.ReadOnlyHint {
					t.Fatalf("discovery for %s, app=%t: %v", tool.Name, test.app, tool.Meta)
				}
				delete(wanted, tool.Name)
			}
		}
		if len(wanted) != 0 {
			t.Fatalf("the default catalog omitted tools: %v", wanted)
		}
	}
	resource, err := ui.ReadResource(ctx, &mcp.ReadResourceParams{URI: previewReviewURI})
	if err != nil || len(resource.Contents) != 1 || resource.Contents[0].MIMEType != mcpAppMIMEType ||
		!strings.Contains(resource.Contents[0].Text, "Switch to current release") || strings.Contains(resource.Contents[0].Text, firstID) {
		t.Fatalf("preview card resource unavailable or contains request data: %v", err)
	}
	rebuild, err := ui.ReadResource(ctx, &mcp.ReadResourceParams{URI: rebuildWatchURI})
	if err != nil || len(rebuild.Contents) != 1 || rebuild.Contents[0].MIMEType != mcpAppMIMEType ||
		!strings.Contains(rebuild.Contents[0].Text, "gregale_get_deployment_rebuild") {
		t.Fatalf("rebuild watch card unavailable: %v", err)
	}
	release, err := ui.ReadResource(ctx, &mcp.ReadResourceParams{URI: githubPushWatchURI})
	if err != nil || len(release.Contents) != 1 || release.Contents[0].MIMEType != mcpAppMIMEType ||
		!strings.Contains(release.Contents[0].Text, getGitHubPushReleaseTool) ||
		!strings.Contains(release.Contents[0].Text, `name="gregale-dashboard-host" content="gregale.dev"`) {
		t.Fatalf("production release card unavailable: %v", err)
	}
	read := func(session *mcp.ClientSession, args previewArgs) previewReview {
		t.Helper()
		result, err := session.CallTool(ctx, &mcp.CallToolParams{Name: previewReviewTool, Arguments: args})
		if err != nil || result.IsError || len(result.Content) != 1 {
			t.Fatalf("review read = %v, %v", result, err)
		}
		body, err := json.Marshal(result.StructuredContent)
		text, ok := result.Content[0].(*mcp.TextContent)
		var view, fallback struct {
			Review previewReview `json:"preview_review"`
		}
		if err != nil || !ok || json.Unmarshal(body, &view) != nil || json.Unmarshal([]byte(text.Text), &fallback) != nil ||
			!reflect.DeepEqual(view, fallback) || args.PullRequestURL != "" && strings.Contains(string(body), "stale-deployment") {
			t.Fatalf("structured and text review diverged: %s, %v", body, err)
		}
		return view.Review
	}
	first := read(ui, previewArgs{PullRequestURL: pullRequestURL})
	if first.CommitSHA != firstHead || first.DeploymentID != firstID || first.BuildLogsURL != logs ||
		first.FailureStage != "image_build" || first.NextAction != "Inspect the exact build logs." ||
		first.ReviewURL != "" || strings.Contains(first.ReproductionCommand, "untrusted command") {
		t.Fatalf("failed preview review = %+v", first)
	}
	if first.FailureLookup == nil || first.FailureLookup.CommitSHA != firstHead || first.FailureLookup.DeploymentID != firstID {
		t.Fatalf("build failure lookup = %+v", first.FailureLookup)
	}
	advanced.Store(true)
	next := read(textOnly, previewArgs{PullRequestURL: pullRequestURL})
	if next.CommitSHA != nextHead || next.DeploymentID != nextID || next.VerificationStatus != "verified" ||
		next.HTTPStatus != http.StatusOK || !strings.Contains(next.ReproductionCommand, nextHead) || next.ReviewURL == "" || next.BuildLogsURL != "" {
		t.Fatalf("verified preview review = %+v", next)
	}
	read(textOnly, previewArgs{App: app, Preview: slug})
	callTool(t, ctx, ui, previewReviewTool, previewArgs{App: "unauthorized", Preview: slug}, true)
	mismatch := *first.FailureLookup
	mismatch.CommitSHA = nextHead
	callTool(t, ctx, textOnly, previewReviewTool, previewArgs{App: app, Preview: slug, FailureEvidence: &mismatch}, true)
	callTool(t, ctx, textOnly, previewReviewTool, previewArgs{App: "unauthorized", Preview: slug, FailureEvidence: first.FailureLookup}, true)
	if logReads.Load() != 0 {
		t.Fatal("the bridge read build logs without an authorized exact lookup")
	}
	result, err := textOnly.CallTool(ctx, &mcp.CallToolParams{Name: previewReviewTool,
		Arguments: previewArgs{App: app, Preview: slug, FailureEvidence: first.FailureLookup}})
	if err != nil || result.IsError || len(result.Content) != 1 {
		t.Fatalf("historical failure read = %v, %v", result, err)
	}
	raw, err := json.Marshal(result.StructuredContent)
	var view, fallback struct {
		Evidence previewFailureEvidence `json:"preview_failure_evidence"`
	}
	plain, ok := result.Content[0].(*mcp.TextContent)
	if err != nil || !ok || json.Unmarshal(raw, &view) != nil || json.Unmarshal([]byte(plain.Text), &fallback) != nil ||
		!reflect.DeepEqual(view, fallback) || view.Evidence.previewFailureLookup != *first.FailureLookup ||
		len(view.Evidence.BuildLog) != 1 || view.Evidence.BuildLog[0].Line != "FastAPI build failed" || logReads.Load() != 1 {
		t.Fatalf("historical build evidence or text fallback = %s, %v", raw, err)
	}
}

func TestPreviewReviewRejectsStaleEvidence(t *testing.T) {
	head := strings.Repeat("a", 40)
	const slug, deployment = "pr-42-alpha", "11111111-1111-4111-8111-111111111111"
	app := api.AppResponse{ID: "root", Slug: slug, PreviewOfSlug: "alpha", PreviewPRNumber: 42}
	env := api.PreviewEnvironmentStatusResponse{RootSlug: slug, RepoFullName: "octo/api", PRNumber: 42, CommitSHA: head, Phase: "live",
		Members: []api.PreviewEnvironmentMemberResponse{{AppID: app.ID, Slug: slug, DeploymentID: deployment}}}
	proof := api.PreviewVerificationResponse{RootSlug: slug, CommitSHA: head, DeploymentID: deployment,
		HTTPStatus: 200, Verified: true, CheckedAt: time.Now(),
		ReviewURL: api.PreviewDeploymentReviewURL("gregale.dev", slug, deployment) + "?token=redact"}
	diagnosis := &api.PreviewEnvironmentDiagnosis{CommitSHA: head, Phase: "live", VerificationStatus: "verified", Verification: &proof,
		Failure: &api.PreviewEnvironmentFailure{ParentApp: "alpha", CommitSHA: head, Stage: "image_build",
			DeploymentID: "22222222-2222-4222-8222-222222222222"}}
	env.BrowserCheck = &api.PreviewBrowserCheck{CommitSHA: head, DeploymentID: deployment,
		WorkflowRunID: "101", Outcome: api.PreviewBrowserCheckFailed, FirstFailure: "FastAPI renders docs"}
	view := projectPreviewReview(app, &env, diagnosis, nil)
	if view.BrowserCheck == nil || view.BrowserRunURL != "https://github.com/octo/api/actions/runs/101" {
		t.Fatalf("preview review omitted browser failure: %+v", view)
	}
	if view.ReviewURL != "" || view.BuildLogsURL != "" || view.FailureStage != "" {
		t.Fatalf("preview review exposed an unrelated action: %+v", view)
	}
	proof.CommitSHA = strings.Repeat("b", 40)
	env.BrowserCheck.DeploymentID = "22222222-2222-4222-8222-222222222222"
	view = projectPreviewReview(app, &env, diagnosis, nil)
	if view.VerificationStatus != "" || view.HTTPStatus != 0 || view.BrowserCheck != nil || view.BrowserRunURL != "" {
		t.Fatalf("preview review exposed stale verification: %+v", view)
	}
	env.Members = append(env.Members, api.PreviewEnvironmentMemberResponse{AppID: "other"})
	if view := projectPreviewReview(app, &env, diagnosis, nil); view != nil {
		t.Fatalf("multi-workload review without root proof should use the normal result: %+v", view)
	}
	proof.CommitSHA = head
	proof.ReviewURL = api.PreviewVerificationReviewURL("gregale.dev", slug, deployment, head)
	view = projectPreviewReview(app, &env, diagnosis, nil)
	if view == nil || view.VerificationStatus != "verified" || view.ReviewURL != proof.ReviewURL || view.BrowserCheck != nil {
		t.Fatalf("reused root review lost its exact proof: %+v", view)
	}
	proof.ReviewURL = api.PreviewVerificationReviewURL("gregale.dev", slug, deployment, strings.Repeat("b", 40))
	if view := projectPreviewReview(app, &env, diagnosis, nil); view == nil || view.ReviewURL != "" {
		t.Fatalf("reused root review accepted a link for another head: %+v", view)
	}
}
