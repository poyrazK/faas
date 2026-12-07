package apidserver

import (
	"encoding/json"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"net/url"
	"regexp"
	"strings"
	"testing"
	"time"

	"github.com/modelcontextprotocol/go-sdk/mcp"
	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/mcpmanagement"
	"github.com/onebox-faas/faas/pkg/session"
	"github.com/onebox-faas/faas/pkg/state"
)

func TestPreviewFeedbackPinsOriginalAndResolvedRelease(t *testing.T) {
	ctx := t.Context()
	store := state.NewMemStore()
	owner, err := store.CreateAccount(ctx, "feedback-owner@example.test", api.PlanPro)
	if err != nil {
		t.Fatal(err)
	}
	outsider, err := store.CreateAccount(ctx, "feedback-outsider@example.test", api.PlanPro)
	if err != nil {
		t.Fatal(err)
	}
	createApp := func(app state.App) state.App {
		t.Helper()
		app.AccountID, app.Type, app.Status, app.RAMMB, app.MaxConcurrency = owner.ID, state.AppTypeApp, state.AppActive, 256, 1
		out, err := store.CreateApp(ctx, app)
		if err != nil {
			t.Fatal(err)
		}
		return out
	}
	parent := createApp(state.App{Slug: "feedback-fastapi"})
	preview := createApp(state.App{Slug: "pr-42-feedback-fastapi", PreviewOfSlug: parent.Slug, PreviewPrNumber: 42,
		PreviewPrState: state.PreviewPrStateOpen, RequireAuthn: true})
	set := state.PRPreviewSet{InstallationID: 77, RepoFullName: "octo/feedback-fastapi", PRNumber: 42,
		RootAppID: preview.ID, MemberAppIDs: []string{preview.ID}}
	publish := func(head string) state.Deployment {
		t.Helper()
		set.CommitSHA = head
		if err := store.PutPRPreviewSet(ctx, set); err != nil {
			t.Fatal(err)
		}
		dep, err := store.CreateDeployment(ctx, state.Deployment{AppID: preview.ID, Kind: state.DeploymentKindPreview,
			CommitSHA: head, PRNumber: 42, Status: state.DeployLive})
		if err != nil {
			t.Fatal(err)
		}
		return dep
	}
	first := publish(strings.Repeat("a", 40))
	manager, err := session.NewEphemeralManager(sessionCookieLifetime)
	if err != nil {
		t.Fatal(err)
	}
	actor := &http.Cookie{Name: sessionCookie, Value: issueDashboardTestCookie(t, store, manager, owner.ID)}
	unrelated := &http.Cookie{Name: sessionCookie, Value: issueDashboardTestCookie(t, store, manager, outsider.ID)}
	log := slog.New(slog.NewTextHandler(io.Discard, nil))
	handler := newServerWithDeps(store, log, "gregale.dev", noopNotifier{}, "", noopMailer{}, stubGithubdClient{},
		manager, nil, time.Minute, "").handler()
	detail := func(dep state.Deployment) string {
		return "/dashboard/apps/" + preview.Slug + "/deployments/" + dep.ID
	}
	get := func(dep state.Deployment, account *http.Cookie) *httptest.ResponseRecorder {
		t.Helper()
		req := httptest.NewRequest(http.MethodGet, detail(dep), nil)
		req.AddCookie(account)
		rec := httptest.NewRecorder()
		handler.ServeHTTP(rec, req)
		return rec
	}
	const note = "The /docs heading is clipped <script>review note</script>."
	post := func(dep state.Deployment, account, csrf *http.Cookie, action, threadID string) *httptest.ResponseRecorder {
		t.Helper()
		fields := url.Values{"thread_id": {threadID}, "operation": {action}, "path": {"/docs"}, "note": {note}}
		if csrf != nil {
			fields.Set("csrf_token", csrf.Value)
		}
		req := httptest.NewRequest(http.MethodPost, detail(dep)+"/preview-feedback", strings.NewReader(fields.Encode()))
		req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
		req.AddCookie(account)
		if csrf != nil {
			req.AddCookie(csrf)
		}
		rec := httptest.NewRecorder()
		handler.ServeHTTP(rec, req)
		return rec
	}
	page := get(first, actor)
	csrf := findDashboardCookie(page.Result().Cookies(), dashboardPreviewFeedbackCookie)
	match := regexp.MustCompile(`name="thread_id" value="([0-9a-f-]{36})"`).FindStringSubmatch(page.Body.String())
	if page.Code != 200 || csrf == nil || len(match) != 2 {
		t.Fatalf("original review form = %d, csrf = %t, id = %v", page.Code, csrf != nil, match)
	}
	threadID := match[1]
	if rec := post(first, unrelated, nil, "create", threadID); rec.Code != http.StatusNotFound {
		t.Fatalf("unrelated reviewer = %d", rec.Code)
	}
	if rec := post(first, actor, nil, "create", threadID); rec.Code != http.StatusBadRequest {
		t.Fatalf("create without CSRF = %d", rec.Code)
	}
	for range 2 {
		if rec := post(first, actor, csrf, "create", threadID); rec.Code != http.StatusSeeOther {
			t.Fatalf("post note = %d %s", rec.Code, rec.Body.String())
		}
	}
	shown := get(first, actor)
	if !strings.Contains(shown.Body.String(), "&lt;script&gt;review note&lt;/script&gt;") ||
		strings.Contains(shown.Body.String(), "<script>review note</script>") {
		t.Fatal("dashboard did not render the note as text")
	}
	fix := publish(strings.Repeat("b", 40))
	if rec := post(first, actor, csrf, "resolve", threadID); rec.Code != http.StatusConflict {
		t.Fatalf("stale resolution = %d", rec.Code)
	}

	customerAPI := httptest.NewServer(handler)
	t.Cleanup(customerAPI.Close)
	apiClient := func(scope string) *api.Client {
		t.Helper()
		plain, hash, err := api.GenerateAPIKey()
		if err != nil {
			t.Fatal(err)
		}
		if _, err := store.CreateAPIKey(ctx, owner.ID, hash, "preview-feedback-"+scope, []string{scope}); err != nil {
			t.Fatal(err)
		}
		return api.NewClient(customerAPI.URL, plain)
	}
	metadataOnly, err := apiClient(api.ScopePreviewsRead).GetPreviewEnvironmentStatus(ctx, preview.Slug)
	if err != nil || metadataOnly.Feedback != nil {
		t.Fatalf("preview-read CI bearer received private review notes: %v", err)
	}
	client := apiClient(api.ScopeAppsRead)
	bridge, err := mcpmanagement.NewServer(client, mcpmanagement.Options{
		APIBase: customerAPI.URL, AllowedApps: map[string]string{parent.Slug: parent.ID},
		Environments: &mcpmanagement.EnvironmentConsent{},
	})
	if err != nil {
		t.Fatal(err)
	}
	remote := httptest.NewServer(mcp.NewStreamableHTTPHandler(func(*http.Request) *mcp.Server { return bridge },
		&mcp.StreamableHTTPOptions{Stateless: true, JSONResponse: true}))
	t.Cleanup(remote.Close)
	conn, err := mcp.NewClient(&mcp.Implementation{Name: "preview-feedback-reader", Version: "1"}, nil).
		Connect(ctx, &mcp.StreamableClientTransport{Endpoint: remote.URL, DisableStandaloneSSE: true}, nil)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = conn.Close() })
	review := func(wantCount int) api.PreviewFeedbackThread {
		t.Helper()
		res, err := conn.CallTool(ctx, &mcp.CallToolParams{Name: "gregale_get_preview",
			Arguments: map[string]any{"pull_request_url": "https://github.com/octo/feedback-fastapi/pull/42"}})
		if err != nil || res.IsError {
			t.Fatalf("PR feedback inspection = %+v, %v", res, err)
		}
		raw, err := json.Marshal(res.StructuredContent)
		var got struct {
			Review struct {
				DeploymentID string               `json:"deployment_id"`
				Feedback     *api.PreviewFeedback `json:"feedback"`
			} `json:"preview_review"`
		}
		if err != nil || json.Unmarshal(raw, &got) != nil || got.Review.Feedback == nil || got.Review.DeploymentID != fix.ID ||
			got.Review.Feedback.OpenCount != wantCount || len(got.Review.Feedback.Threads) != 1 {
			t.Fatalf("incorrect review = %s, %v", raw, err)
		}
		thread := got.Review.Feedback.Threads[0]
		if thread.ID != threadID || thread.Path != "/docs" || thread.Note != note ||
			thread.DeploymentID != first.ID || thread.CommitSHA != first.CommitSHA {
			t.Fatalf("thread moved from its original release: %+v", thread)
		}
		return thread
	}
	if open := review(1); open.Resolution != nil {
		t.Fatal("advancing the PR resolved the thread")
	}
	fixed := get(fix, actor)
	fixedCSRF := findDashboardCookie(fixed.Result().Cookies(), dashboardPreviewFeedbackCookie)
	if fixed.Code != 200 || !strings.Contains(fixed.Body.String(), "Resolve on this deployment") || fixedCSRF == nil {
		t.Fatalf("fix deployment review = %d", fixed.Code)
	}
	if rec := post(fix, actor, fixedCSRF, "resolve", threadID); rec.Code != http.StatusSeeOther {
		t.Fatalf("resolve on fix = %d %s", rec.Code, rec.Body.String())
	}
	if closed := review(0); closed.Resolution == nil || closed.Resolution.DeploymentID != fix.ID || closed.Resolution.CommitSHA != fix.CommitSHA {
		t.Fatalf("resolution lost the fix release: %+v", closed.Resolution)
	}
}
