package apidserver

import (
	"encoding/json"
	"errors"
	"fmt"
	"html"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/modelcontextprotocol/go-sdk/mcp"
	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/apihostingreceipt"
	"github.com/onebox-faas/faas/pkg/frameworkprofile"
	"github.com/onebox-faas/faas/pkg/mcpmanagement"
	"github.com/onebox-faas/faas/pkg/previewrepro"
	"github.com/onebox-faas/faas/pkg/safetext"
	"github.com/onebox-faas/faas/pkg/session"
	"github.com/onebox-faas/faas/pkg/state"
)

func TestPreviewBuildRepairFromExactRelease(t *testing.T) {
	cli := os.Getenv("GREGALE_TEST_PREVIEW_BUILD_CLI")
	if cli == "" {
		t.Skip("set GREGALE_TEST_PREVIEW_BUILD_CLI to run the real npm fixture")
	}
	ctx := t.Context()
	must := func(err error) {
		t.Helper()
		if err != nil {
			t.Fatal(err)
		}
	}
	version, err := exec.CommandContext(ctx, "node", "--version").Output()
	must(err)
	nodeMajor, _, _ := strings.Cut(strings.TrimPrefix(strings.TrimSpace(string(version)), "v"), ".")
	dir := t.TempDir()
	multi := os.Getenv("GREGALE_TEST_PREVIEW_FIX_MULTI") == "1"
	root, parentSlug := "services/api", "build-api"
	if multi {
		root, parentSlug = "web", "build-web"
	}
	project := filepath.Join(dir, root)
	must(os.MkdirAll(project, 0700))
	const baseline = "export const port: number = \"unavailable\";\n"
	const fixed = "export const port: number = 3000;\n"
	for name, content := range map[string]string{
		"package.json":      `{"name":"private-build","version":"1.0.0","private":true,"scripts":{"build":"tsc -p tsconfig.json && echo PREVIEW_BUILD_OK"}}`,
		"tsconfig.json":     `{"compilerOptions":{"outDir":"dist","strict":true},"files":["app.ts"]}`,
		"package-lock.json": `{"name":"private-build","version":"1.0.0","lockfileVersion":3,"requires":true,"packages":{"":{"name":"private-build","version":"1.0.0"}}}`,
		"app.ts":            baseline,
		".gitignore":        "dist/\nnode_modules/\n",
	} {
		must(os.WriteFile(filepath.Join(project, name), []byte(content), 0600))
	}
	previewRepairGit(ctx, t, dir, "init", "-q", "-b", "preview-fix")
	previewRepairGit(ctx, t, dir, "add", ".")
	previewRepairGit(ctx, t, dir, "-c", "user.name=Fixture", "-c", "user.email=fixture@example.test", "commit", "-qm", "Seed failing TypeScript build")
	previewRepairGit(ctx, t, dir, "remote", "add", "origin", "https://github.com/octo/shop")
	head := previewRepairGit(ctx, t, dir, "rev-parse", "HEAD")

	runNPM := func(checkout string, args ...string) ([]byte, error) {
		t.Helper()
		cmd := exec.CommandContext(ctx, "npm", append([]string{"--offline", "--no-audit", "--no-fund"}, args...)...)
		cmd.Dir = filepath.Join(checkout, root)
		cmd.Env = append(os.Environ(), "NPM_CONFIG_CACHE="+t.TempDir())
		return cmd.CombinedOutput()
	}
	store := state.NewMemStore()
	owner, err := store.CreateAccount(ctx, "preview-build-repair@example.com", api.PlanPro)
	must(err)
	parent, err := store.CreateApp(ctx, state.App{AccountID: owner.ID, Slug: parentSlug, Type: state.AppTypeApp, Status: state.AppActive})
	must(err)
	app, err := store.CreateApp(ctx, state.App{AccountID: owner.ID, Slug: "pr-42-" + parentSlug, Type: state.AppTypeApp, Status: state.AppActive,
		PreviewOfSlug: parent.Slug, PreviewPrNumber: 42, PreviewPrState: state.PreviewPrStateOpen, RequireAuthn: true, RootDir: root})
	must(err)
	set := state.PRPreviewSet{InstallationID: 78, RepoFullName: "octo/shop", PRNumber: 42,
		CommitSHA: head, RootAppID: app.ID, MemberAppIDs: []string{app.ID}}
	must(store.UpsertGitHubInstall(ctx, state.GitHubInstall{AccountID: owner.ID, InstallationID: set.InstallationID, AuditGithubLogin: "fixture"}))
	must(store.RecordGitHubBinding(ctx, parent.ID, set.InstallationID, set.RepoFullName, "main"))
	rootApp := app
	rootParent := parent
	if multi {
		rootParent, err = store.CreateApp(ctx, state.App{AccountID: owner.ID, Slug: "fixture-api", Type: state.AppTypeApp, Status: state.AppActive})
		must(err)
		rootApp, err = store.CreateApp(ctx, state.App{AccountID: owner.ID, Slug: "pr-42-fixture-api", Type: state.AppTypeApp, Status: state.AppActive,
			PreviewOfSlug: rootParent.Slug, PreviewPrNumber: 42, PreviewPrState: state.PreviewPrStateOpen})
		must(err)
		set.RootAppID = rootApp.ID
		set.MemberAppIDs = []string{rootApp.ID, app.ID}
	}
	must(store.PutPRPreviewSet(ctx, set))
	putSibling := func(commit string, status state.DeploymentStatus) {
		t.Helper()
		if multi {
			dep, err := store.CreateDeployment(ctx, state.Deployment{ID: uuid.NewString(), AppID: rootApp.ID,
				Kind: state.DeploymentKindPreview, PRNumber: 42, CommitSHA: commit, Scope: api.DefaultEnvScope})
			must(err)
			must(store.UpdateDeploymentStatus(ctx, dep.ID, status, "fixture API readiness"))
		}
	}
	putSibling(head, state.DeployLive)
	profile, err := json.Marshal(frameworkprofile.Profile{Version: frameworkprofile.Version, Framework: "node", FrameworkVer: nodeMajor})
	must(err)
	newDeployment := func(commit string) (state.Deployment, state.Build) {
		t.Helper()
		dep, err := store.CreateDeployment(ctx, state.Deployment{ID: uuid.NewString(), AppID: app.ID, Kind: state.DeploymentKindPreview, PRNumber: 42,
			CommitSHA: commit, Scope: api.DefaultEnvScope, SourceRoot: root, InferredProfile: profile,
			SourceURL: "https://codeload.github.com/octo/shop/tar.gz/" + commit})
		must(err)
		build, err := store.CreateBuildWithID(ctx, uuid.NewString(), dep.ID, "railpack", 1, "")
		must(err)
		must(store.UpdateBuildStatus(ctx, build.ID, state.BuildRunning, "", true, false))
		must(store.UpdateDeploymentStatus(ctx, dep.ID, state.DeployBuilding, ""))
		_, err = store.AppendDeploymentStage(ctx, dep.ID, state.StageSourceDownload, state.StageImageBuild, time.Now(), "")
		must(err)
		return dep, build
	}
	failed, firstBuild := newDeployment(head)
	if out, err := runNPM(dir, "ci"); err != nil {
		t.Fatalf("fixture npm ci: %v: %s", err, out)
	}
	out, err := runNPM(dir, "run", "build")
	var exited *exec.ExitError
	if !errors.As(err, &exited) || exited.ExitCode() != 2 || !strings.Contains(string(out), "error TS2322") {
		t.Fatalf("fixture build should fail with TS2322: %v: %s", err, out)
	}
	failure := fmt.Sprintf(`process "/bin/sh -c npm run build" did not complete successfully: exit code: %d`, exited.ExitCode())
	_, err = store.AppendDeploymentLog(ctx, failed.ID, "stderr", strings.TrimSpace(string(out)))
	must(err)
	must(store.UpdateBuildStatus(ctx, firstBuild.ID, state.BuildFailed, state.FailureUserError, false, true))
	_, err = store.SetDeploymentFailedEx(ctx, failed.ID, api.CodeBuildFailed, failure, "", "", "", nil)
	must(err)

	sessions, err := session.NewEphemeralManager(sessionCookieLifetime)
	must(err)
	handler := newServerWithDeps(store, slog.New(slog.NewTextHandler(t.Output(), &slog.HandlerOptions{Level: slog.LevelError})), "gregale.dev",
		noopNotifier{}, "", noopMailer{}, stubGithubdClient{}, sessions, nil, time.Minute, "").handler()
	customer := httptest.NewServer(handler)
	t.Cleanup(customer.Close)
	token, hash, err := api.GenerateAPIKey()
	must(err)
	_, err = store.CreateAPIKey(ctx, owner.ID, hash, "preview-build-track", []string{api.ScopeAgent, api.ScopeAppsRead, api.ScopeDeployWrite})
	must(err)
	client := api.NewClient(customer.URL, token)
	if multi {
		resource, err := client.GetPreview(ctx, app.Slug)
		must(err)
		scoped, err := client.GetPreviewRepairEnvironment(ctx, resource.App)
		must(err)
		if scoped == nil || scoped.RootSlug != "" || scoped.TotalWorkloads != 2 || len(scoped.Members) != 1 ||
			scoped.Members[0].DeploymentID != failed.ID {
			t.Fatalf("member status disclosed another workload or lost the failed release: %+v", scoped)
		}
	}
	writeReceipts := func(path string, ids ...string) {
		t.Helper()
		rows := make([]api.DeploymentResponse, 0, len(ids))
		for _, id := range ids {
			row, err := client.GetDeployment(ctx, id)
			must(err)
			rows = append(rows, row)
		}
		raw, err := json.Marshal(rows)
		must(err)
		must(os.WriteFile(path, raw, 0600))
	}
	failedURL := api.PreviewDeploymentReviewURL("gregale.dev", app.Slug, failed.ID)
	if githubTest := os.Getenv("GREGALE_TEST_PREVIEW_BUILD_GITHUB_TEST"); githubTest != "" {
		exchange := t.TempDir()
		receipts, checkLink := filepath.Join(exchange, "before.json"), filepath.Join(exchange, "repair-link")
		writeReceipts(receipts, failed.ID)
		cmd := exec.CommandContext(ctx, githubTest, "-test.v", "-test.run", "^TestPreviewBuildRepairGitHubCheckLink$")
		cmd.Env = append(os.Environ(), "GREGALE_TEST_PREVIEW_BUILD_PUBLICATION_RECEIPTS="+receipts,
			"GREGALE_TEST_PREVIEW_BUILD_CHECK_LINK="+checkLink)
		if raw, err := cmd.CombinedOutput(); err != nil {
			t.Fatalf("GitHub check fixture: %v: %s", err, raw)
		}
		githubLink, err := os.ReadFile(checkLink)
		must(err)
		if string(githubLink) != failedURL {
			t.Fatalf("the GitHub check linked to a different deployment: %s", githubLink)
		}
		failedURL = string(githubLink)
		t.Logf("Started repair from the GitHub check’s link for deployment %s", failed.ID)
	}
	var fixedBuild, newerID string
	publish := func(commit, checkout string) string {
		t.Helper()
		set.CommitSHA = commit
		must(store.PutPRPreviewSet(ctx, set))
		putSibling(commit, state.DeployFailed)
		dep, build := newDeployment(commit)
		if out, err := runNPM(checkout, "ci"); err != nil {
			t.Fatalf("fix npm ci: %v: %s", err, out)
		}
		if out, err := runNPM(checkout, "run", "build"); err != nil || !strings.Contains(string(out), "\nPREVIEW_BUILD_OK") {
			t.Fatalf("pushed TypeScript did not build: %v: %s", err, out)
		}
		must(store.UpdateBuildStatus(ctx, build.ID, state.BuildSucceeded, "", false, true))
		_, err := store.CloseDeploymentStage(ctx, dep.ID, state.StageImageBuild, time.Now())
		must(err)
		must(store.UpdateDeploymentStatus(ctx, dep.ID, state.DeploySnapshotting, ""))
		must(store.UpdateDeploymentStatus(ctx, dep.ID, state.DeployLive, ""))
		fixedBuild = build.ID
		return dep.ID
	}
	advance := func(commit, id string) {
		t.Helper()
		set.CommitSHA = commit
		must(store.PutPRPreviewSet(ctx, set))
		newer, _ := newDeployment(commit)
		newerID = newer.ID
		must(store.UpdateDeploymentStatus(ctx, id, state.DeploySuperseded, ""))
	}
	if runner := os.Getenv("GREGALE_TEST_PREVIEW_AGENT_RUNNER"); runner != "" {
		mode := os.Getenv("GREGALE_TEST_PREVIEW_BUILD_MODE")
		if mode != "manual" && mode != "guided" {
			t.Fatal("select an isolated build evaluation mode")
		}
		runPreviewRepairAgent(t, previewRepairInputs{
			runner: runner, cli: cli, source: dir, apiBase: customer.URL, token: token, failedURL: failedURL,
			baseline: failed.ID, head: head, buildMode: mode, baselineBuild: firstBuild.ID, fixBuild: func() string { return fixedBuild },
			publish: publish, advance: advance,
		})
		return
	}

	remote := filepath.Join(t.TempDir(), "private.git")
	previewRepairGit(ctx, t, dir, "init", "--bare", "--quiet", remote)
	previewRepairGit(ctx, t, dir, "push", "--quiet", remote, "HEAD:refs/heads/preview-fix")
	previewRepairGit(ctx, t, dir, "-c", "user.name=Fixture", "-c", "user.email=fixture@example.test", "commit", "-qm", "Newer shallow head", "--allow-empty")
	shallowHead := previewRepairGit(ctx, t, dir, "rev-parse", "HEAD")
	previewRepairGit(ctx, t, dir, "push", "--quiet", remote, "HEAD:refs/heads/main")
	shallow := filepath.Join(t.TempDir(), "shallow")
	previewRepairGit(ctx, t, dir, "clone", "--quiet", "--depth=1", "--branch", "main", "file://"+remote, shallow)
	previewRepairGit(ctx, t, shallow, "remote", "set-url", "origin", "https://github.com/octo/shop")
	shallowIsUnchanged := func() {
		t.Helper()
		git := exec.CommandContext(ctx, "git", "cat-file", "-e", head+"^{commit}")
		git.Dir = shallow
		if git.Run() == nil || previewRepairGit(ctx, t, shallow, "rev-parse", "HEAD") != shallowHead ||
			previewRepairGit(ctx, t, shallow, "status", "--porcelain") != "" {
			t.Fatal("the shallow source must stay clean at the newer commit without the failed commit")
		}
	}
	shallowIsUnchanged()
	gitConfig, gitPath := previewBuildPrivateGit(t, remote, head)
	startCLI := func(cwd, config, path string, args ...string) ([]byte, error) {
		cmd := exec.CommandContext(ctx, cli, append([]string{"--non-interactive", "--json"}, args...)...)
		cmd.Dir = cwd
		cmd.Env = append(cmd.Environ(), "GREGALE_API_URL="+customer.URL, "GREGALE_TOKEN="+token,
			"PATH="+path, "GIT_CONFIG_GLOBAL="+config, "GIT_CONFIG_NOSYSTEM=1")
		return cmd.Output()
	}
	runCLIFrom := func(cwd string, args ...string) []byte {
		t.Helper()
		raw, err := startCLI(cwd, gitConfig, gitPath, args...)
		var failure *exec.ExitError
		if errors.As(err, &failure) {
			t.Fatalf("CLI returned %s: %s (%v)", raw, failure.Stderr, err)
		}
		must(err)
		return raw
	}
	runCLI := func(args ...string) []byte {
		t.Helper()
		return runCLIFrom(dir, args...)
	}
	empty := t.TempDir()
	blocked := filepath.Join(empty, "blocked")
	raw, err := startCLI(empty, os.DevNull, gitPath, "preview", "checkout", failedURL, "--path", blocked, "--fetch", "--reproduce")
	var denied *exec.ExitError
	if !errors.As(err, &denied) || !strings.Contains(string(denied.Stderr), head) ||
		!strings.Contains(string(denied.Stderr), "local Git credential helper") ||
		strings.Contains(string(raw)+string(denied.Stderr), "private-fixture-secret") {
		t.Fatalf("expected a redacted private-repo authentication error for the pinned commit: %s (%v)", denied, err)
	}
	if _, err := os.Stat(blocked); !os.IsNotExist(err) {
		t.Fatalf("authentication failure left a checkout: %v", err)
	}
	missingRemote := filepath.Join(t.TempDir(), "missing.git")
	previewRepairGit(ctx, t, dir, "init", "--bare", "--quiet", missingRemote)
	missingConfig, missingPath := previewBuildPrivateGit(t, missingRemote, head)
	_, err = startCLI(empty, missingConfig, missingPath, "preview", "checkout", failedURL, "--path", blocked, "--fetch")
	if !errors.As(err, &denied) || !strings.Contains(string(denied.Stderr), head) ||
		!strings.Contains(string(denied.Stderr), "GitHub did not provide that commit") {
		t.Fatalf("expected an unavailable SHA error for the recorded commit: %s (%v)", denied, err)
	}
	if _, err := os.Stat(blocked); !os.IsNotExist(err) {
		t.Fatalf("unavailable commit left a checkout: %v", err)
	}

	repair := filepath.Join(t.TempDir(), "repair")
	for _, input := range []struct{ name, cwd, destination string }{
		{"empty directory", empty, repair},
		{"shallow checkout", shallow, filepath.Join(t.TempDir(), "repair")},
	} {
		raw = runCLIFrom(input.cwd, "preview", "checkout", failedURL, "--path", input.destination, "--fetch", "--reproduce")
		if !strings.Contains(string(raw), `"status":"matched"`) || !strings.Contains(string(raw), "TS2322") ||
			!strings.Contains(string(raw), `"recorded_exit_code":2`) || !strings.Contains(string(raw), failed.ID) ||
			!strings.Contains(string(raw), `"local_commit_sha":"`+head+`"`) ||
			previewRepairGit(ctx, t, input.destination, "rev-parse", "HEAD") != head {
			t.Fatalf("%s did not reproduce the exact build: %s", input.name, raw)
		}
		if origin := previewRepairGit(ctx, t, input.destination, "config", "--get", "remote.origin.url"); !strings.HasPrefix(origin, "https://github.com/octo/shop") {
			t.Fatalf("%s has unexpected origin %q", input.name, origin)
		}
		t.Logf("Reproduced TypeScript failure from %s at exact recorded commit %s", input.name, head)
	}
	shallowIsUnchanged()
	must(os.WriteFile(filepath.Join(repair, root, "app.ts"), []byte(fixed), 0600))
	raw = runCLI("preview", "check-build", failedURL, "--path", repair, "--fix")
	var local struct {
		Status string `json:"status"`
		Exit   *int   `json:"local_exit_code"`
	}
	must(json.Unmarshal(raw, &local))
	if local.Status != "passed" || local.Exit == nil || *local.Exit != 0 {
		t.Fatalf("local build fix did not pass: %s", raw)
	}
	previewRepairGit(ctx, t, repair, "-c", "user.name=Fixture", "-c", "user.email=fixture@example.test",
		"commit", "-qm", "A teammate advances the PR", "--allow-empty")
	intervening := previewRepairGit(ctx, t, repair, "rev-parse", "HEAD")
	previewRepairGit(ctx, t, repair, "push", "--quiet", remote, intervening+":refs/heads/teammate")
	previewRepairGit(ctx, t, repair, "add", filepath.Join(root, "app.ts"))
	previewRepairGit(ctx, t, repair, "-c", "user.name=Fixture", "-c", "user.email=fixture@example.test", "commit", "-qm", "Fix TypeScript build")
	fixHead := previewRepairGit(ctx, t, repair, "rev-parse", "HEAD")
	autoPublish := os.Getenv("GREGALE_TEST_PREVIEW_FIX_AUTO_PUBLISH") == "1"
	trackingURL := submitPreviewFixtureFix(t, failedURL, repair, remote, head, intervening, fixHead, gitConfig, autoPublish, startCLI)
	raw = runCLI("preview", "track-fix", trackingURL)
	var tracking previewrepro.TrackedPreviewFix
	must(json.Unmarshal(raw, &tracking))
	if tracking.TrackingURL == "" || tracking.FailedDeploymentID != failed.ID || tracking.FixCommitSHA != fixHead ||
		tracking.Status != api.PreviewFixTrackWaiting || tracking.FixDeploymentID != "" {
		t.Fatalf("registering the pushed commit did not return a pending link: %s", raw)
	}
	bridge := httptest.NewUnstartedServer(nil)
	t.Cleanup(bridge.Close)
	endpoint := "https://" + bridge.Listener.Addr().String() + "/mcp"
	bridge.Config.Handler, err = mcpmanagement.NewHTTPHandler(mcpmanagement.HTTPOptions{
		APIBase: customer.URL, ResourceURL: endpoint, RedirectURIs: []string{"http://127.0.0.1/callback"},
		Hosted: true, AllowWrites: true, AgentKeys: true, AgentKeyToolsetSelection: true,
		Toolsets: []string{mcpmanagement.ToolsetCore, mcpmanagement.ToolsetDiagnose, mcpmanagement.ToolsetRelease},
	})
	must(err)
	bridge.StartTLS()
	httpClient := *bridge.Client()
	httpClient.Transport = previewInspectionBearer{base: httpClient.Transport, token: token, toolsets: "core,diagnose,release"}
	connect := func() *mcp.ClientSession {
		t.Helper()
		conn, err := mcp.NewClient(&mcp.Implementation{Name: "preview-build", Version: "1"}, nil).
			Connect(ctx, &mcp.StreamableClientTransport{Endpoint: endpoint, HTTPClient: &httpClient, DisableStandaloneSSE: true},
				&mcp.ClientSessionOptions{ProtocolVersion: api.MCPProtocolVersion})
		must(err)
		return conn
	}
	registration := connect()
	if multi {
		discovery, err := registration.CallTool(ctx, &mcp.CallToolParams{Name: "gregale_get_preview",
			Arguments: map[string]string{"app": rootParent.Slug, "preview": rootApp.Slug}})
		must(err)
		raw, err := json.Marshal(discovery.StructuredContent)
		must(err)
		var list struct {
			Repairs []struct {
				Preview string `json:"preview"`
				ID      string `json:"deployment_id"`
				Root    string `json:"source_root"`
				URL     string `json:"review_url"`
			} `json:"preview_repair_workloads"`
		}
		must(json.Unmarshal(raw, &list))
		if discovery.IsError || len(list.Repairs) != 1 || list.Repairs[0].Preview != app.Slug ||
			list.Repairs[0].ID != failed.ID || list.Repairs[0].Root != root || list.Repairs[0].URL != failedURL {
			t.Fatalf("MCP did not discover the exact failed member: %s", raw)
		}
	}
	handoff, err := registration.CallTool(ctx, &mcp.CallToolParams{Name: "gregale_prepare_preview_fix_submission",
		Arguments: map[string]any{"review_url": failedURL, "fix_commit_sha": fixHead, "publish_comparison": autoPublish}})
	must(err)
	handoffRaw, err := json.Marshal(handoff.StructuredContent)
	must(err)
	var submission struct {
		Target  previewrepro.FixSubmissionTarget `json:"target"`
		SHA     string                           `json:"fix_commit_sha"`
		Command string                           `json:"submit_command"`
	}
	must(json.Unmarshal(handoffRaw, &submission))
	if handoff.IsError || submission.Target.Repository != set.RepoFullName || submission.Target.PRNumber != 42 ||
		submission.Target.FailedDeploymentID != failed.ID || submission.SHA != fixHead ||
		!strings.Contains(submission.Command, "gregale preview submit-fix") || !strings.Contains(submission.Command, fixHead) ||
		strings.Contains(submission.Command, "--publish-comparison") != autoPublish {
		t.Fatalf("hosted MCP returned the wrong submission handoff: %s", handoffRaw)
	}
	result, err := registration.CallTool(ctx, &mcp.CallToolParams{Name: "gregale_track_preview_fix",
		Arguments: map[string]string{"review_url": failedURL, "fix_commit_sha": fixHead}})
	must(err)
	must(registration.Close())
	trackedRaw, err := json.Marshal(result.StructuredContent)
	must(err)
	var trackedAgain previewrepro.TrackedPreviewFix
	must(json.Unmarshal(trackedRaw, &trackedAgain))
	if result.IsError || trackedAgain.TrackingURL != tracking.TrackingURL || trackedAgain.Status != api.PreviewFixTrackWaiting ||
		trackedAgain.PublicationStatus != tracking.PublicationStatus || autoPublish && trackedAgain.PublicationStatus != api.PreviewFixPublicationWaiting {
		t.Fatalf("hosted MCP did not return the same pending link: %s", trackedRaw)
	}
	t.Logf("CLI and hosted MCP registered the same pending fix %s before it deployed", fixHead)
	sid := uuid.NewString()
	_, err = store.CreateSession(ctx, sid, owner.ID, "192.0.2.10", "preview-build-test")
	must(err)
	cookie, err := sessions.IssueWithSessionAndBindingHash(sid, owner.ID, "", false)
	must(err)
	pageRequest := func(method, rawURL string, form url.Values, csrf *http.Cookie) *httptest.ResponseRecorder {
		t.Helper()
		target, err := url.Parse(rawURL)
		must(err)
		req := httptest.NewRequest(method, target.RequestURI(), strings.NewReader(form.Encode()))
		req.AddCookie(&http.Cookie{Name: sessionCookie, Value: cookie})
		if csrf != nil {
			req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
			req.AddCookie(csrf)
		}
		page := httptest.NewRecorder()
		handler.ServeHTTP(page, req)
		return page
	}
	pendingPage := pageRequest(http.MethodGet, tracking.TrackingURL, nil, nil)
	if pendingPage.Code != http.StatusOK || !strings.Contains(pendingPage.Body.String(), "Waiting for a deployment") ||
		!strings.Contains(pendingPage.Body.String(), fixHead) {
		t.Fatalf("tracking dashboard did not display the pending commit: %d %s", pendingPage.Code, pendingPage.Body.String())
	}
	fixID := publish(fixHead, repair)
	link := apihostingreceipt.PreviewFixReviewURL("gregale.dev", app.Slug, failed.ID, fixID)
	pinnedDeployment, err := store.DeploymentByID(ctx, fixID)
	must(err)
	if receipt := apihostingreceipt.ReadPreviewFixPublication(pinnedDeployment.StageState, failed.ID); receipt != nil {
		t.Fatalf("submission wrote a receipt before background processing: %+v", receipt)
	}
	trackedPage := pageRequest(http.MethodGet, tracking.TrackingURL, nil, nil)
	linkTarget, err := url.Parse(link)
	must(err)
	if trackedPage.Code != http.StatusSeeOther || trackedPage.Header().Get("Location") != linkTarget.RequestURI() {
		t.Fatalf("tracking dashboard redirected to the wrong deployment: %d %s", trackedPage.Code, trackedPage.Header().Get("Location"))
	}
	page := pageRequest(http.MethodGet, link, nil, nil)
	publicationStatus := apihostingreceipt.PreviewFixPublicationSuperseded
	if autoPublish {
		if page.Code != http.StatusOK || !strings.Contains(page.Body.String(), "Waiting for verification") {
			t.Fatalf("approved comparison did not show the pending publication: %d %s", page.Code, page.Body.String())
		}
		// Exercise the HTTP read path with the same receipt the isolated
		// PostgreSQL worker test writes after a GitHub acknowledgment.
		current, err := store.PRPreviewEnvironmentByRoot(ctx, set.RootAppID)
		must(err)
		must(store.RecordPRPreviewFixPublication(ctx, owner.ID, current.Set, apihostingreceipt.PreviewFixRequest{
			FailedDeploymentID: failed.ID, FixCommitSHA: fixHead, FixDeploymentID: fixID,
		}))
		queued, err := store.DeploymentByID(ctx, fixID)
		must(err)
		publicationStatus = apihostingreceipt.PreviewFixPublicationPublished
		must(store.FinishPRPreviewFixPublication(ctx, fixID, failed.ID, queued.PreviewFixPublicationAttemptID(),
			publicationStatus, "https://github.com/octo/shop/runs/702"))
	} else {
		var csrf *http.Cookie
		for _, cookie := range page.Result().Cookies() {
			if cookie.Name == dashboardPreviewFixCookie {
				csrf = cookie
				break
			}
		}
		field := regexp.MustCompile(`name="csrf_token" value="([^"]+)"`).FindStringSubmatch(page.Body.String())
		if page.Code != http.StatusOK || csrf == nil || len(field) != 2 || !strings.Contains(page.Body.String(), "Publish comparison to PR") {
			t.Fatalf("the current completed build did not offer publication: %d", page.Code)
		}
		queued := pageRequest(http.MethodPost, link, url.Values{"csrf_token": {html.UnescapeString(field[1])}}, csrf)
		if queued.Code != http.StatusSeeOther {
			t.Fatalf("could not queue exact build publication: %d %s", queued.Code, queued.Body.String())
		}
		queuedDeployment, err := store.DeploymentByID(ctx, fixID)
		must(err)
		receipt := apihostingreceipt.ReadPreviewFixPublication(queuedDeployment.StageState, failed.ID)
		if receipt == nil || receipt.Status != apihostingreceipt.PreviewFixPublicationQueued {
			t.Fatalf("wrong publication receipt: %+v", receipt)
		}
	}
	previewRepairGit(ctx, t, repair, "-c", "user.name=Fixture", "-c", "user.email=fixture@example.test", "commit", "-qm", "Advance fixture PR", "--allow-empty")
	previewRepairGit(ctx, t, repair, "push", "--quiet", remote, "HEAD:refs/heads/preview-fix")
	advance(previewRepairGit(ctx, t, repair, "rev-parse", "HEAD"), fixID)
	var reopened previewrepro.TrackedPreviewFix
	must(json.Unmarshal(runCLI("preview", "track-fix", tracking.TrackingURL), &reopened))
	if reopened.TrackingURL != tracking.TrackingURL || reopened.ComparisonURL != link || reopened.FixDeploymentID != fixID ||
		reopened.Comparison == nil || reopened.Comparison.Outcome != apihostingreceipt.PreviewBuildFixVerified {
		t.Fatalf("CLI reopened the wrong tracked fix: %+v", reopened)
	}
	raw = runCLI("preview", "verify-fix", link)
	var comparison apihostingreceipt.PreviewFixComparison
	must(json.Unmarshal(raw, &comparison))
	if comparison.Outcome != apihostingreceipt.PreviewBuildFixVerified || comparison.Before.Build == nil ||
		comparison.After.Build == nil || comparison.Before.Build.BuildID != firstBuild.ID || comparison.After.Build.BuildID != fixedBuild ||
		comparison.Publication == nil || comparison.Publication.Status != publicationStatus {
		t.Fatalf("comparison did not retain both exact builds: %s", raw)
	}
	checkPage := func(rawURL string, evidence ...string) {
		t.Helper()
		page := pageRequest(http.MethodGet, rawURL, nil, nil)
		for _, text := range evidence {
			if page.Code != 200 || !strings.Contains(html.UnescapeString(page.Body.String()), text) {
				t.Fatalf("dashboard status %d and missing %q", page.Code, text)
			}
		}
	}
	checkPage(failedURL, "Copy start repair command", "--fetch --reproduce --json")
	checkPage(link, firstBuild.ID, fixedBuild, "completed")

	conn := connect()
	t.Cleanup(func() { _ = conn.Close() })
	read := func(args any, data any) {
		t.Helper()
		result, err := conn.CallTool(ctx, &mcp.CallToolParams{Name: "gregale_get_preview", Arguments: args})
		must(err)
		raw, err := json.Marshal(result.StructuredContent)
		must(err)
		if result.IsError || json.Unmarshal(raw, data) != nil {
			t.Fatalf("MCP returned %s", raw)
		}
	}
	var mcpData struct {
		Handoff struct {
			Plan *previewrepro.DeploymentPlan `json:"deployment_reproduction"`
		} `json:"preview_fix_handoff"`
	}
	read(map[string]any{"app": parent.Slug, "preview": app.Slug, "fix_handoff": map[string]string{"commit_sha": head, "deployment_id": failed.ID}}, &mcpData)
	p := mcpData.Handoff.Plan
	if p == nil || p.RecordedBuild == nil || p.RecordedBuild.BuildID != firstBuild.ID ||
		!strings.Contains(p.StartRepairCommand, failed.ID) || !strings.HasSuffix(p.StartRepairCommand, " --fetch --reproduce --json") {
		t.Fatalf("hosted MCP lost the exact start repair command: %+v", p)
	}
	var mcpCompare struct {
		Comparison apihostingreceipt.PreviewFixComparison `json:"preview_fix_verification"`
		ReviewURL  string                                 `json:"preview_fix_review_url"`
		Tracked    previewrepro.TrackedPreviewFix         `json:"preview_fix_tracking"`
	}
	read(map[string]any{"fix_verification": map[string]string{"review_url": tracking.TrackingURL}}, &mcpCompare)
	if mcpCompare.Comparison.Outcome != apihostingreceipt.PreviewBuildFixVerified || mcpCompare.Comparison.Recheck != comparison.Recheck ||
		mcpCompare.ReviewURL != link || mcpCompare.Tracked.TrackingURL != tracking.TrackingURL ||
		mcpCompare.Tracked.FixDeploymentID != fixID || mcpCompare.Comparison.Publication == nil ||
		mcpCompare.Comparison.Publication.Status != publicationStatus ||
		autoPublish && (mcpCompare.Tracked.PublicationStatus != publicationStatus ||
			mcpCompare.Tracked.GitHubCheckURL != "https://github.com/octo/shop/runs/702") {
		t.Fatalf("hosted MCP linked the wrong build pair: %+v", mcpCompare.Comparison)
	}
	if path := os.Getenv("GREGALE_TEST_PREVIEW_BUILD_PUBLICATION_OUTPUT"); path != "" {
		writeReceipts(path, failed.ID, fixID, newerID)
	}
	t.Logf("CLI, dashboard and a fresh hosted MCP session reopened exact build IDs %s and %s after the PR advanced", firstBuild.ID, fixedBuild)
}

// Stand in for GitHub at the Git process boundary. Git still resolves an
// HTTPS credential with its real helper and fetches the requested object
// with its normal fetch implementation against an isolated bare repository.
func previewBuildPrivateGit(t *testing.T, repository, commit string) (config, path string) {
	t.Helper()
	dir := t.TempDir()
	git, err := exec.LookPath("git")
	if err != nil {
		t.Fatal(err)
	}
	quote := safetext.ShellSingleQuote
	script := `#!/bin/sh
git=` + quote(git) + `
case " $* " in
  *' fetch '*' https://github.com/octo/shop.git '*)
    if [ "${GREGALE_TOKEN:+set}" = set ]; then
      echo 'Gregale token was passed to Git' >&2
      exit 128
    fi
    credential=$(printf 'protocol=https\nhost=github.com\n\n' | "$git" credential fill 2>/dev/null)
    case "$credential" in
      *'password=private-fixture-secret'*) ;;
      *) echo 'Authentication failed (private-fixture-secret)' >&2; exit 128 ;;
    esac
    case " $* " in
      *' --depth=1 https://github.com/octo/shop.git '` + quote(commit) + `' ')
        exec "$git" -c protocol.file.allow=always fetch --quiet --no-tags --depth=1 ` + quote("file://"+repository) + ` ` + quote(commit) + ` ;;
      *) echo 'Unexpected commit requested' >&2; exit 128 ;;
    esac ;;
  *' fetch '*) echo 'Unexpected fetch target' >&2; exit 128 ;;
esac
exec "$git" "$@"
`
	if err := os.WriteFile(filepath.Join(dir, "git"), []byte(script), 0700); err != nil {
		t.Fatal(err)
	}
	config = filepath.Join(dir, "gitconfig")
	previewRepairGit(t.Context(), t, dir, "config", "--file", config, "credential.https://github.com.helper",
		"!f() { printf 'username=fixture\\npassword=private-fixture-secret\\n'; }; f")
	return config, dir + string(os.PathListSeparator) + os.Getenv("PATH")
}
