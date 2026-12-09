package apidserver

import (
	"context"
	"encoding/json"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"os/exec"
	"regexp"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/modelcontextprotocol/go-sdk/mcp"
	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/mcpmanagement"
	"github.com/onebox-faas/faas/pkg/previewaccess"
	"github.com/onebox-faas/faas/pkg/session"
	"github.com/onebox-faas/faas/pkg/state"
)

func TestDashboardPreviewReviewStaysOnExactDeployment(t *testing.T) {
	ctx := t.Context()
	store := state.NewMemStore()
	owner, err := store.CreateAccount(ctx, "owner@example.com", api.PlanPro)
	if err != nil {
		t.Fatal(err)
	}
	reviewer, err := store.CreateAccount(ctx, "reviewer@example.com", api.PlanPro)
	if err != nil {
		t.Fatal(err)
	}
	org, err := store.CreateOrg(ctx, state.Org{Slug: "preview-team", Name: "Preview team", Plan: api.PlanPro})
	if err != nil {
		t.Fatal(err)
	}
	if err := store.AddOrgMember(ctx, org.ID, owner.ID, state.OrgRoleOwner, nil); err != nil {
		t.Fatal(err)
	}
	if err := store.AddOrgMember(ctx, org.ID, reviewer.ID, state.OrgRoleDeveloper, nil); err != nil {
		t.Fatal(err)
	}
	parent, err := store.CreateApp(ctx, state.App{AccountID: owner.ID, OrgID: org.ID, Slug: "fastapi",
		Type: state.AppTypeApp, RAMMB: 256, MaxConcurrency: 1, Status: state.AppActive})
	if err != nil {
		t.Fatal(err)
	}
	app, err := store.CreateApp(ctx, state.App{AccountID: owner.ID, OrgID: org.ID, Slug: "pr-42-fastapi",
		Type: state.AppTypeApp, RAMMB: 256, MaxConcurrency: 1, Status: state.AppActive,
		PreviewOfSlug: "fastapi", PreviewPrNumber: 42, PreviewPrState: state.PreviewPrStateOpen, RequireAuthn: true})
	if err != nil {
		t.Fatal(err)
	}
	head, next := strings.Repeat("a", 40), strings.Repeat("c", 40)
	set := state.PRPreviewSet{InstallationID: 77, RepoFullName: "octo/shop", PRNumber: 42,
		CommitSHA: head, RootAppID: app.ID, MemberAppIDs: []string{app.ID}}
	if err := store.PutPRPreviewSet(ctx, set); err != nil {
		t.Fatal(err)
	}
	createDeployment := func(commit string) state.Deployment {
		t.Helper()
		dep, err := store.CreateDeployment(ctx, state.Deployment{AppID: app.ID, Kind: state.DeploymentKindPreview,
			CommitSHA: commit, PRNumber: 42, SourceURL: "github://octo/shop@" + commit, Status: state.DeployLive})
		if err != nil {
			t.Fatal(err)
		}
		return dep
	}
	first := createDeployment(head)
	proof := api.PreviewVerificationResponse{RootSlug: app.Slug, CommitSHA: head, DeploymentID: first.ID,
		HTTPStatus: http.StatusOK, Verified: true, CheckedAt: time.Now(), CheckedPath: "/healthz",
		ReviewURL: api.PreviewDeploymentReviewURL("gregale.dev", app.Slug, first.ID)}
	if err := store.RecordPRPreviewVerification(ctx, owner.ID, set, proof); err != nil {
		t.Fatal(err)
	}

	var calls atomic.Int32
	gateway := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		calls.Add(1)
		var req api.DeploymentResponseCheckRequest
		if err := json.NewDecoder(r.Body).Decode(&req); err != nil || req.AppID != app.ID || req.Path != "/healthz" ||
			r.URL.Query().Get("deployment_id") != first.ID || r.Header.Get("Authorization") != "" {
			t.Errorf("wrong exact deployment request = %s %+v (%v)", r.URL, req, err)
			w.WriteHeader(http.StatusBadRequest)
			return
		}
		body := head + " <script>untrusted</script>"
		if origin := os.Getenv("GREGALE_TEST_PREVIEW_FASTAPI_URL"); origin != "" {
			request, err := http.NewRequestWithContext(r.Context(), http.MethodGet, origin+"/releases/"+first.ID+"/healthz", nil)
			if err != nil {
				t.Error(err)
				w.WriteHeader(http.StatusBadGateway)
				return
			}
			request.Header.Set("X-Fixture-Authorization", "private-preview")
			response, err := http.DefaultClient.Do(request)
			if err != nil {
				t.Error(err)
				w.WriteHeader(http.StatusBadGateway)
				return
			}
			defer response.Body.Close()
			data, err := io.ReadAll(io.LimitReader(response.Body, api.DeploymentResponseCheckMaxBodyBytes))
			if err != nil || response.StatusCode != http.StatusOK || !strings.Contains(string(data), first.ID) {
				t.Errorf("private FastAPI = %d %q (%v)", response.StatusCode, data, err)
				w.WriteHeader(http.StatusBadGateway)
				return
			}
			body = string(data) + " <script>untrusted</script>"
		}
		_ = json.NewEncoder(w).Encode(api.DeploymentResponseCheckResult{AppID: app.ID, DeploymentID: first.ID,
			Scope: api.DefaultEnvScope, InstanceID: uuid.NewString(), HTTPStatus: http.StatusOK, Body: body})
	}))
	defer gateway.Close()
	manager, err := session.NewEphemeralManager(sessionCookieLifetime)
	if err != nil {
		t.Fatal(err)
	}
	cookie := &http.Cookie{Name: sessionCookie, Value: issueDashboardTestCookie(t, store, manager, reviewer.ID)}
	log := slog.New(slog.NewTextHandler(io.Discard, nil))
	handler := newServerWithDeps(store, log, "gregale.dev", noopNotifier{}, "", noopMailer{}, stubGithubdClient{}, manager, nil, time.Minute, "").
		WithGatewaydControlURL(gateway.URL).handler()
	link, err := url.Parse(proof.ReviewURL)
	if err != nil || link.Path == "" {
		t.Fatalf("review link = %q, %v", proof.ReviewURL, err)
	}
	requestPage := func(method, path string, signedIn bool, token *http.Cookie) *httptest.ResponseRecorder {
		t.Helper()
		form := url.Values{"path": {"/healthz"}}
		if token != nil {
			form.Set("csrf_token", token.Value)
		}
		req := httptest.NewRequest(method, path, strings.NewReader(form.Encode()))
		if signedIn {
			req.AddCookie(cookie)
		}
		if method == http.MethodPost {
			req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
		}
		if token != nil {
			req.AddCookie(token)
		}
		rec := httptest.NewRecorder()
		handler.ServeHTTP(rec, req)
		return rec
	}
	if rec := requestPage(http.MethodGet, link.Path, false, nil); rec.Code != http.StatusFound || !strings.HasPrefix(rec.Header().Get("Location"), "/login?next=") {
		t.Fatalf("anonymous review = %d %s", rec.Code, rec.Header().Get("Location"))
	}
	firstPage := requestPage(http.MethodGet, link.Path, true, nil)
	csrf := findDashboardCookie(firstPage.Result().Cookies(), dashboardPreviewResponseCookie)
	if firstPage.Code != http.StatusOK || csrf == nil || !strings.Contains(firstPage.Body.String(), `id="preview-response"`) ||
		!strings.Contains(firstPage.Body.String(), `value="/healthz"`) || calls.Load() != 0 {
		t.Fatalf("review page = %d, csrf=%t, probes=%d", firstPage.Code, csrf != nil, calls.Load())
	}
	if rec := requestPage(http.MethodPost, link.Path+"/preview-response", true, nil); rec.Code != http.StatusBadRequest || calls.Load() != 0 {
		t.Fatalf("request without CSRF = %d, probes=%d", rec.Code, calls.Load())
	}
	ownerCookie := &http.Cookie{Name: sessionCookie, Value: issueDashboardTestCookie(t, store, manager, owner.ID)}
	ownerPageRequest := httptest.NewRequest(http.MethodGet, link.Path, nil)
	ownerPageRequest.AddCookie(ownerCookie)
	ownerPage := httptest.NewRecorder()
	handler.ServeHTTP(ownerPage, ownerPageRequest)
	shareCSRF := findDashboardCookie(ownerPage.Result().Cookies(), dashboardPreviewReviewCookie)
	if ownerPage.Code != 200 || shareCSRF == nil || !strings.Contains(ownerPage.Body.String(), "Share verified preview") ||
		strings.Contains(firstPage.Body.String(), "Share verified preview") {
		t.Fatalf("share action authorization = owner %d, csrf %t, developer %d", ownerPage.Code, shareCSRF != nil, firstPage.Code)
	}
	browserCSRF := findDashboardCookie(ownerPage.Result().Cookies(), dashboardPreviewBrowserCookie)
	if browserCSRF == nil || !strings.Contains(ownerPage.Body.String(), "Create browser link") ||
		strings.Contains(firstPage.Body.String(), "Create browser link") {
		t.Fatal("browser grant was not restricted to the app administrator")
	}
	browserGrant := func(operation string, who, token *http.Cookie) *httptest.ResponseRecorder {
		t.Helper()
		form := url.Values{"operation": {operation}}
		if token != nil {
			form.Set("csrf_token", token.Value)
		}
		req := httptest.NewRequest(http.MethodPost, link.Path+"/preview-browser", strings.NewReader(form.Encode()))
		req.AddCookie(who)
		if token != nil {
			req.AddCookie(token)
		}
		req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
		rec := httptest.NewRecorder()
		handler.ServeHTTP(rec, req)
		return rec
	}
	if rec := browserGrant("create", cookie, nil); rec.Code != http.StatusForbidden {
		t.Fatalf("developer browser grant = %d", rec.Code)
	}
	if rec := browserGrant("create", ownerCookie, nil); rec.Code != http.StatusBadRequest {
		t.Fatalf("browser grant without CSRF = %d", rec.Code)
	}
	browser := browserGrant("create", ownerCookie, browserCSRF)
	browserToken := regexp.MustCompile(`https://deploy-[0-9]+-pr-42-fastapi\.[^/]+/\.well-known/gregale/preview-browser#([0-9a-f]{64})`).FindStringSubmatch(browser.Body.String())
	if browser.Code != http.StatusOK || len(browserToken) != 2 {
		t.Fatalf("browser grant = %d, has exact link = %t", browser.Code, len(browserToken) == 2)
	}
	browserDigest := previewaccess.TokenDigest(browserToken[1])
	if _, err := store.AuthorizePreviewBrowserGrant(ctx, app.ID, first.ID, browserDigest, time.Now()); err != nil {
		t.Fatal(err)
	}
	if rec := browserGrant("revoke", ownerCookie, browserCSRF); rec.Code != http.StatusOK {
		t.Fatalf("revoke browser access = %d", rec.Code)
	}
	if _, err := store.AuthorizePreviewBrowserGrant(ctx, app.ID, first.ID, browserDigest, time.Now()); err == nil {
		t.Fatal("revoked browser link stayed active")
	}
	manage := func(operation string, session, token *http.Cookie) *httptest.ResponseRecorder {
		t.Helper()
		form := url.Values{"operation": {operation}}
		if token != nil {
			form.Set("csrf_token", token.Value)
		}
		req := httptest.NewRequest(http.MethodPost, link.Path+"/preview-review-link", strings.NewReader(form.Encode()))
		req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
		req.AddCookie(session)
		if token != nil {
			req.AddCookie(token)
		}
		rec := httptest.NewRecorder()
		handler.ServeHTTP(rec, req)
		return rec
	}
	if refused := manage("create", cookie, nil); refused.Code != http.StatusForbidden {
		t.Fatalf("developer share = %d %s", refused.Code, refused.Body.String())
	}
	if refused := manage("create", ownerCookie, nil); refused.Code != http.StatusBadRequest {
		t.Fatalf("share without CSRF = %d %s", refused.Code, refused.Body.String())
	}
	shared := manage("create", ownerCookie, shareCSRF)
	token := regexp.MustCompile(`https://gregale\.dev/v1/preview-review#([0-9a-f]{64})`).FindStringSubmatch(shared.Body.String())
	if shared.Code != 200 || len(token) != 2 || calls.Load() != 0 {
		t.Fatalf("share response = %d, grant issued = %t, probes = %d", shared.Code, len(token) == 2, calls.Load())
	}
	redeem := func(token string) *httptest.ResponseRecorder {
		body, err := json.Marshal(map[string]string{"token": token})
		if err != nil {
			t.Fatal(err)
		}
		req := httptest.NewRequest(http.MethodPost, publicPreviewReviewPath, strings.NewReader(string(body)))
		req.Header.Set("Content-Type", "application/json")
		rec := httptest.NewRecorder()
		handler.ServeHTTP(rec, req)
		return rec
	}
	landing := httptest.NewRecorder()
	handler.ServeHTTP(landing, httptest.NewRequest(http.MethodGet, publicPreviewReviewPath, nil))
	if landing.Code != 200 || !strings.Contains(landing.Body.String(), "Load verified route") || landing.Header().Get("Referrer-Policy") != "no-referrer" {
		t.Fatalf("review landing = %d %v", landing.Code, landing.Header())
	}
	if refused := redeem(strings.Repeat("0", 64)); refused.Code != http.StatusNotFound || calls.Load() != 0 {
		t.Fatalf("invalid grant reached preview: %d, probes = %d", refused.Code, calls.Load())
	}
	set.CommitSHA = next
	if err := store.PutPRPreviewSet(ctx, set); err != nil {
		t.Fatal(err)
	}
	second := createDeployment(next)
	if rec := requestPage(http.MethodGet, link.Path, true, nil); rec.Code != http.StatusOK ||
		!strings.Contains(rec.Body.String(), head) || strings.Contains(rec.Body.String(), second.ID) {
		t.Fatalf("original review moved to the new head: %d", rec.Code)
	}
	checked := requestPage(http.MethodPost, link.Path+"/preview-response", true, csrf)
	if checked.Code != http.StatusOK || !strings.Contains(checked.Body.String(), "HTTP <strong>200</strong> from deployment <code>"+first.ID) ||
		!strings.Contains(checked.Body.String(), "&lt;script&gt;untrusted&lt;/script&gt;") || calls.Load() != 1 {
		t.Fatalf("private response check = %d, probes=%d: %s", checked.Code, calls.Load(), checked.Body.String())
	}
	guest := redeem(token[1])
	var evidence api.PreviewRequestResult
	if guest.Code != 200 || json.Unmarshal(guest.Body.Bytes(), &evidence) != nil || evidence.DeploymentID != first.ID ||
		evidence.CommitSHA != head || evidence.Path != "/healthz" || guest.Header().Get("Cache-Control") != "no-store" {
		t.Fatalf("guest preview response = %d %+v", guest.Code, evidence)
	}
	plain, hash, err := api.GenerateAPIKey()
	if err != nil {
		t.Fatal(err)
	}
	if _, err := store.CreateAPIKey(ctx, owner.ID, hash, "preview-request-fixture", []string{api.ScopeAdmin}); err != nil {
		t.Fatal(err)
	}
	customerAPI := httptest.NewServer(handler)
	t.Cleanup(customerAPI.Close)
	client := api.NewClient(customerAPI.URL, plain)
	probe := api.PreviewRequest{CommitSHA: head, DeploymentID: first.ID, Path: "/unapproved"}
	if _, err := client.RequestPreview(ctx, app.Slug, probe); err == nil || calls.Load() != 2 {
		t.Fatalf("unapproved request reached gateway, probes = %d, err = %v", calls.Load(), err)
	}
	probe.Path = "/healthz"
	rawCLI := os.Getenv("GREGALE_TEST_PREVIEW_REQUEST_CLI")
	if rawCLI != "" {
		runPreviewRequestCLI(t, rawCLI, customerAPI.URL, plain, app.Slug, probe, evidence)
		if calls.Load() != 3 {
			t.Fatalf("CLI did not send exactly one request: %d", calls.Load())
		}
	}
	mcpServer, err := mcpmanagement.NewServer(client, mcpmanagement.Options{
		APIBase: customerAPI.URL, Token: plain,
		AllowWrites: true, AllowedApps: map[string]string{parent.Slug: parent.ID},
		Environments: &mcpmanagement.EnvironmentConsent{DefaultWrite: true},
	})
	if err != nil {
		t.Fatal(err)
	}
	transport := mcp.NewStreamableHTTPHandler(func(*http.Request) *mcp.Server { return mcpServer },
		&mcp.StreamableHTTPOptions{Stateless: true, JSONResponse: true})
	mcpHTTP := httptest.NewServer(transport)
	t.Cleanup(mcpHTTP.Close)
	conn, err := mcp.NewClient(&mcp.Implementation{Name: "preview-review-fixture", Version: "1"}, nil).
		Connect(ctx, &mcp.StreamableClientTransport{Endpoint: mcpHTTP.URL, DisableStandaloneSSE: true}, nil)
	if err != nil {
		t.Fatal(err)
	}
	defer conn.Close()
	result, err := conn.CallTool(ctx, &mcp.CallToolParams{Name: "gregale_request_preview", Arguments: map[string]any{
		"app": parent.Slug, "preview": app.Slug, "head": head, "deployment_id": first.ID, "path": "/healthz",
	}})
	if err != nil || result.IsError {
		t.Fatalf("MCP preview request = %+v %v", result, err)
	}
	payload, err := json.Marshal(result.StructuredContent)
	var agentEvidence api.PreviewRequestResult
	if err != nil || json.Unmarshal(payload, &agentEvidence) != nil || agentEvidence != evidence {
		t.Fatalf("MCP changed the release evidence = %q, %v", payload, err)
	}
	if browser := os.Getenv("GREGALE_TEST_PREVIEW_REVIEW_BROWSER"); browser != "" {
		cmd := exec.CommandContext(ctx, "node", browser)
		cmd.Env = append(os.Environ(), "PREVIEW_FIXTURE_URL="+customerAPI.URL+publicPreviewReviewPath+"#"+token[1],
			"PREVIEW_FIXTURE_DEPLOYMENT="+first.ID)
		if output, err := cmd.CombinedOutput(); err != nil {
			t.Fatalf("review browser: %s (%v)", output, err)
		}
	}
	count := calls.Load()
	newCSRF := findDashboardCookie(shared.Result().Cookies(), dashboardPreviewReviewCookie)
	if newCSRF == nil {
		t.Fatal("no CSRF cookie for revocation")
	}
	if revoked := manage("revoke", ownerCookie, newCSRF); revoked.Code != 200 {
		t.Fatalf("revoke = %d %s", revoked.Code, revoked.Body.String())
	}
	if refused := redeem(token[1]); refused.Code != http.StatusNotFound || calls.Load() != count {
		t.Fatalf("revoked grant reached gateway: %d, probes = %d", refused.Code, calls.Load())
	}
	expired, err := store.PreviewReviewLinkByDeployment(ctx, app.ID, first.ID)
	if err != nil {
		t.Fatal(err)
	}
	expired.ExpiresAt, expired.RevokedAt = time.Now().Add(-time.Second), nil
	if err := store.PutPreviewReviewLink(ctx, expired); err != nil {
		t.Fatal(err)
	}
	if refused := redeem(token[1]); refused.Code != http.StatusNotFound || calls.Load() != count {
		t.Fatalf("expired grant reached gateway: %d, probes = %d", refused.Code, calls.Load())
	}
	expired.ExpiresAt = time.Now().Add(time.Minute)
	if err := store.PutPreviewReviewLink(ctx, expired); err != nil {
		t.Fatal(err)
	}
	if err := store.MarkDeploymentSuperseded(ctx, first.ID); err != nil {
		t.Fatal(err)
	}
	if refused := redeem(token[1]); refused.Code != http.StatusConflict || calls.Load() != count {
		t.Fatalf("retired shared release reached gateway: %d, probes = %d", refused.Code, calls.Load())
	}
	if rec := requestPage(http.MethodPost, link.Path+"/preview-response", true, csrf); rec.Code != http.StatusConflict || calls.Load() != count {
		t.Fatalf("retired deployment fell back to another release: %d, probes=%d", rec.Code, calls.Load())
	}
	if err := store.UpdateOrgMemberRole(ctx, org.ID, reviewer.ID, state.OrgRoleViewer); err != nil {
		t.Fatal(err)
	}
	if rec := requestPage(http.MethodPost, link.Path+"/preview-response", true, csrf); rec.Code != http.StatusForbidden || calls.Load() != count {
		t.Fatalf("viewer triggered the response check: %d, probes=%d", rec.Code, calls.Load())
	}
}

func TestDashboardReusedPreviewHeadSurvivesNavigationAndRechecks(t *testing.T) {
	ctx := t.Context()
	store := state.NewMemStore()
	must := func(err error) {
		t.Helper()
		if err != nil {
			t.Fatal(err)
		}
	}
	owner, err := store.CreateAccount(ctx, "reused-preview@example.test", api.PlanPro)
	must(err)
	parent, err := store.CreateApp(ctx, state.App{AccountID: owner.ID, Slug: "reused-api", Type: state.AppTypeApp, Status: state.AppActive})
	must(err)
	preview, err := store.CreateApp(ctx, state.App{AccountID: owner.ID, Slug: "pr-42-reused-api",
		Type: state.AppTypeApp, Status: state.AppActive, RequireAuthn: true,
		PreviewOfSlug: parent.Slug, PreviewPrNumber: 42, PreviewPrState: state.PreviewPrStateOpen})
	must(err)
	built, reused, later := strings.Repeat("a", 40), strings.Repeat("b", 40), strings.Repeat("c", 40)
	deployment, err := store.CreateDeployment(ctx, state.Deployment{ID: uuid.NewString(), AppID: preview.ID, Kind: state.DeploymentKindPreview,
		Status: state.DeployLive, CommitSHA: built, PRNumber: 42})
	must(err)
	set := state.PRPreviewSet{InstallationID: 77, RepoFullName: "octo/reused-api", PRNumber: 42,
		RootAppID: preview.ID, MemberAppIDs: []string{preview.ID}, CommitSHA: built}
	must(store.PutPRPreviewSet(ctx, set))
	proof := api.PreviewVerificationResponse{RootSlug: preview.Slug, DeploymentID: deployment.ID,
		CommitSHA: built, Verified: true, HTTPStatus: http.StatusOK, CheckedAt: time.Now(), CheckedPath: "/earlier",
		ReviewURL: api.PreviewDeploymentReviewURL("gregale.dev", preview.Slug, deployment.ID)}
	must(store.RecordPRPreviewVerification(ctx, owner.ID, set, proof))
	selectReusedHead := func(ctx context.Context, head string) error {
		selected := set
		selected.CommitSHA = head
		if err := store.PutPRPreviewSet(ctx, selected); err != nil {
			return err
		}
		pin := state.PRPreviewHead{InstallationID: set.InstallationID, RepoFullName: set.RepoFullName,
			PRNumber: set.PRNumber, CommitSHA: head}
		return store.PinPRPreviewMembers(ctx, pin, map[string]string{preview.ID: built})
	}
	must(selectReusedHead(ctx, reused))

	var calls atomic.Int32
	gateway := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var req api.DeploymentResponseCheckRequest
		if err := json.NewDecoder(r.Body).Decode(&req); err != nil || req.AppID != preview.ID || req.Path != "/catalog" ||
			r.URL.Query().Get("deployment_id") != deployment.ID {
			t.Errorf("unexpected dashboard response check: %+v, %s (%v)", req, r.URL, err)
			w.WriteHeader(http.StatusBadRequest)
			return
		}
		if calls.Add(1) == 2 {
			if err := selectReusedHead(r.Context(), later); err != nil {
				t.Error(err)
				w.WriteHeader(http.StatusInternalServerError)
				return
			}
		}
		_ = json.NewEncoder(w).Encode(api.DeploymentResponseCheckResult{AppID: preview.ID, DeploymentID: deployment.ID,
			Scope: api.DefaultEnvScope, InstanceID: uuid.NewString(), HTTPStatus: http.StatusOK, Body: "exact dashboard response"})
	}))
	t.Cleanup(gateway.Close)
	manager, err := session.NewEphemeralManager(sessionCookieLifetime)
	must(err)
	cookie := &http.Cookie{Name: sessionCookie, Value: issueDashboardTestCookie(t, store, manager, owner.ID)}
	log := slog.New(slog.NewTextHandler(io.Discard, nil))
	handler := newServerWithDeps(store, log, "gregale.dev", noopNotifier{}, "", noopMailer{}, stubGithubdClient{}, manager, nil, time.Minute, "").
		WithGatewaydControlURL(gateway.URL).handler()
	link, err := url.Parse(api.PreviewVerificationReviewURL("gregale.dev", preview.Slug, deployment.ID, reused))
	must(err)
	postPath := link.Path + "/preview-response"
	action := postPath + "?" + link.RawQuery
	request := func(method, path string, csrf *http.Cookie) *httptest.ResponseRecorder {
		t.Helper()
		form := url.Values{"path": {"/catalog"}}
		if csrf != nil {
			form.Set("csrf_token", csrf.Value)
		}
		r := httptest.NewRequest(method, path, strings.NewReader(form.Encode()))
		r.AddCookie(cookie)
		if csrf != nil {
			r.AddCookie(csrf)
			r.Header.Set("Content-Type", "application/x-www-form-urlencoded")
		}
		w := httptest.NewRecorder()
		handler.ServeHTTP(w, r)
		return w
	}
	assertUnverified := func(page *httptest.ResponseRecorder) {
		t.Helper()
		body := page.Body.String()
		if page.Code != http.StatusOK || !strings.Contains(body, "No response check has been recorded for PR head <code>"+reused) ||
			strings.Contains(body, "Recorded PR check") {
			t.Fatalf("dashboard used the build's earlier receipt for the selected head (HTTP %d)", page.Code)
		}
	}
	page := request(http.MethodGet, link.RequestURI(), nil)
	assertUnverified(page)
	csrf := findDashboardCookie(page.Result().Cookies(), dashboardPreviewResponseCookie)
	if csrf == nil || csrf.Path != postPath || !strings.Contains(page.Body.String(), `action="`+action+`#preview-response"`) || calls.Load() != 0 {
		t.Fatal("the dashboard did not pin the PR head through its response check form")
	}

	browserPath := link.Path + "/preview-browser"
	browserCookie := findDashboardCookie(page.Result().Cookies(), dashboardPreviewBrowserCookie)
	if browserCookie == nil || browserCookie.Path != browserPath ||
		!strings.Contains(page.Body.String(), `action="`+browserPath+"?"+link.RawQuery+`#preview-response"`) {
		t.Fatal("the browser link form did not preserve the selected head")
	}

	current := request(http.MethodPost, action, csrf)
	assertUnverified(current)
	if !strings.Contains(current.Body.String(), "exact dashboard response") || calls.Load() != 1 {
		t.Fatalf("the selected head's response check did not reach its deployment: %d probes", calls.Load())
	}
	changed := request(http.MethodPost, action, csrf)
	if changed.Code != http.StatusConflict || strings.Contains(changed.Body.String(), "exact dashboard response") || calls.Load() != 2 {
		t.Fatalf("head change during request returned %d after %d probes", changed.Code, calls.Load())
	}
	archived := request(http.MethodGet, link.RequestURI(), nil)
	assertUnverified(archived)
	if strings.Contains(archived.Body.String(), "Check response") {
		t.Fatal("the dashboard offered a response check for a superseded PR head")
	}
	stale := request(http.MethodPost, action, csrf)
	if stale.Code != http.StatusConflict || calls.Load() != 2 {
		t.Fatalf("superseded head returned %d after %d probes", stale.Code, calls.Load())
	}
}

func runPreviewRequestCLI(t *testing.T, cli, origin, token, slug string, request api.PreviewRequest, expected api.PreviewRequestResult) {
	t.Helper()
	cmd := exec.CommandContext(t.Context(), cli, "--non-interactive", "--json", "preview", "request", slug,
		"--head", request.CommitSHA, "--deployment", request.DeploymentID, "--path", request.Path)
	cmd.Env = append(os.Environ(), "GREGALE_API_URL="+origin, "GREGALE_TOKEN="+token)
	output, err := cmd.CombinedOutput()
	var received api.PreviewRequestResult
	if err != nil || json.Unmarshal(output, &received) != nil || received != expected {
		t.Fatalf("CLI preview request = %q, %v", output, err)
	}
}
