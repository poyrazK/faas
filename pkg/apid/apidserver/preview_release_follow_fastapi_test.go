//go:build !no_pg

package apidserver_test

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/modelcontextprotocol/go-sdk/mcp"
	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/apid/apidserver"
	"github.com/onebox-faas/faas/pkg/mcpmanagement"
	"github.com/onebox-faas/faas/pkg/state"
)

func TestFollowPrivateFastAPIPreviewByCommit(t *testing.T) {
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

	const repo, pr = "octo/private-git-fastapi", 63
	dir := t.TempDir()
	git := func(args ...string) string {
		t.Helper()
		command := exec.CommandContext(ctx, "git", args...)
		command.Dir = dir
		raw, err := command.CombinedOutput()
		if err != nil {
			t.Fatalf("git %v: %v (%s)", args, err, raw)
		}
		return strings.TrimSpace(string(raw))
	}
	git("init", "-b", "feature/catalog")
	git("remote", "add", "origin", "https://github.com/"+repo+".git")
	commit := func(message string) string {
		t.Helper()
		git("-c", "user.name=Preview Fixture", "-c", "user.email=fixture@example.test",
			"-c", "commit.gpgsign=false", "commit", "--allow-empty", "-m", message)
		return git("rev-parse", "HEAD")
	}
	a, b := commit("healthy A"), commit("failed B")

	e := apidserver.SetupPGHandler(t, api.PlanPro)
	store, account := state.NewPgStore(*e.Pool()), e.Acct().ID
	must(store.MarkAccountEmailVerified(ctx, account))
	keyFor := func(account string) string {
		t.Helper()
		secret, hash, err := api.GenerateAPIKey()
		must(err)
		_, err = store.CreateAPIKey(ctx, account, hash, "git-preview-reader", []string{api.ScopeAgent, api.ScopeAppsRead})
		must(err)
		return secret
	}
	key := keyFor(account)
	outsider, err := store.CreateAccount(ctx, "git-preview-outsider@example.test", api.PlanPro)
	must(err)
	must(store.MarkAccountEmailVerified(ctx, outsider.ID))
	outsiderKey := keyFor(outsider.ID)
	parents := func(name string) (state.App, state.App) {
		t.Helper()
		parent, err := store.CreateApp(ctx, state.App{AccountID: account, Slug: name, Type: state.AppTypeApp,
			Status: state.AppActive, RAMMB: 128, Visibility: api.AppVisibilityPublic})
		must(err)
		slug, err := api.PRPreviewSlug(parent.Slug, pr)
		must(err)
		preview, err := store.CreateApp(ctx, state.App{AccountID: account, Slug: slug, Type: state.AppTypeApp,
			Status: state.AppActive, RAMMB: 128, PreviewOfSlug: parent.Slug, PreviewPrNumber: pr,
			PreviewPrState: state.PreviewPrStateOpen, RequireAuthn: true})
		must(err)
		return parent, preview
	}
	parent, preview := parents("git-fastapi")
	must(store.UpsertGitHubInstall(ctx, state.GitHubInstall{AccountID: account, InstallationID: 78, DefaultBranch: "main",
		SealedToken: []byte("isolated-git-preview"), AuditGithubLogin: "fixture"}))
	must(store.UpsertGithubInstallBinding(ctx, state.GitHubBinding{AppID: parent.ID, AccountID: account,
		BindingID: "git-preview-fixture", InstallID: 78, RepoID: 10, OwnerID: 6, RepoFullName: repo, ProductionBranch: "main"}))
	enqueue := func(target state.App, sha, repository string) (state.Deployment, state.Build) {
		t.Helper()
		deployment, err := store.CreateDeployment(ctx, state.Deployment{AppID: target.ID, PRNumber: pr,
			Kind: state.DeploymentKindPreview, CommitSHA: sha, TrafficPercent: 100, TrafficPercentExplicit: true, SourceURL: "https://codeload.github.com/" + repository + "/tar.gz/" + sha})
		must(err)
		build, err := store.CreateBuild(ctx, deployment.ID, deployment.Kind, 1, "")
		must(err)
		must(store.UpdateBuildStatus(ctx, build.ID, state.BuildRunning, "", true, false))
		return deployment, build
	}
	putHead := func(sha string) {
		t.Helper()
		must(store.PutPRPreviewSet(ctx, state.PRPreviewSet{InstallationID: 78, RepoFullName: repo, PRNumber: pr,
			CommitSHA: sha, RootAppID: preview.ID, MemberAppIDs: []string{preview.ID}}))
	}

	// Let the fixture complete each read before advancing the simulated
	// webhook delivery. This proves the CLI actually observed pending and
	// then sent a second request carrying the exact deployment ID.
	reads := make(chan string, 32)
	customer := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, req *http.Request) {
		(*e.H()).ServeHTTP(w, req)
		q := req.URL.Query()
		if req.URL.Path == "/v1/releases/rebuild-lookup" && q.Get("commit_sha") == b {
			select {
			case reads <- q.Get("deployment_id"):
			default:
			}
		}
	}))
	t.Cleanup(customer.Close)
	admin := api.NewClient(customer.URL, *e.Key())
	gateway := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var check api.DeploymentResponseCheckRequest
		id := r.URL.Query().Get("deployment_id")
		if err := json.NewDecoder(r.Body).Decode(&check); err != nil || check.AppID != preview.ID || check.Path != "/catalog" ||
			!api.ValidDeploymentResponseCheckID(id) {
			t.Errorf("unexpected FastAPI check %s %+v: %v", id, check, err)
			w.WriteHeader(http.StatusBadRequest)
			return
		}
		probe, err := http.NewRequestWithContext(r.Context(), http.MethodGet, fastAPI+"/"+id+check.Path, nil)
		if err != nil {
			t.Error(err)
			w.WriteHeader(http.StatusBadGateway)
			return
		}
		probe.Header.Set("X-Fixture-Authorization", "private-preview")
		response, err := http.DefaultClient.Do(probe)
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
		_ = json.NewEncoder(w).Encode(api.DeploymentResponseCheckResult{AppID: check.AppID,
			DeploymentID: response.Header.Get(api.DeploymentIDHeader), HTTPStatus: response.StatusCode,
			Scope: api.DefaultEnvScope, InstanceID: id, Method: http.MethodGet, Body: string(body)})
	}))
	t.Cleanup(gateway.Close)
	(*e.S()).WithGatewaydControlURL(gateway.URL)
	healthy := func(sha string) state.Deployment {
		t.Helper()
		putHead(sha)
		dep, build := enqueue(preview, sha, repo)
		must(store.UpdateBuildStatus(ctx, build.ID, state.BuildSucceeded, "", false, true))
		must(store.MarkDeploymentLive(ctx, dep.ID))
		got, err := admin.VerifyPreview(ctx, preview.Slug, api.PreviewVerificationRequest{ParentApp: parent.Slug,
			CommitSHA: sha, DeploymentID: dep.ID, Path: "/catalog"})
		must(err)
		if !got.Matches(preview.Slug, sha, dep.ID) || got.HTTPStatus != http.StatusOK {
			t.Fatalf("FastAPI returned evidence for a different deployment: %+v", got)
		}
		return dep
	}
	first := healthy(a)

	bridge := httptest.NewUnstartedServer(nil)
	t.Cleanup(bridge.Close)
	mcpURL := "https://" + bridge.Listener.Addr().String() + "/mcp"
	bridge.Config.Handler, err = mcpmanagement.NewHTTPHandler(mcpmanagement.HTTPOptions{
		APIBase: customer.URL, ResourceURL: mcpURL, Hosted: true, AgentKeys: true,
		RedirectURIs: []string{"http://127.0.0.1/callback"}, Toolsets: []string{mcpmanagement.ToolsetCore},
	})
	must(err)
	bridge.StartTLS()
	type snapshot struct {
		api.PreviewReleaseLookup
		Next struct {
			Tool      string                     `json:"tool"`
			Arguments api.PreviewReleaseSelector `json:"arguments"`
		} `json:"next"`
		BuildLogsNext *struct {
			Tool      string `json:"tool"`
			Arguments struct {
				URL string `json:"url"`
				api.PreviewBuildLogCursor
			} `json:"arguments"`
		} `json:"build_logs_next"`
		Resume         api.PreviewReleaseSelector `json:"resume"`
		CheckoutBranch string                     `json:"checkout_branch"`
	}
	openArguments := func(token string, args any) snapshot {
		t.Helper()
		client := *bridge.Client()
		client.Transport = releasePreviewBearer{base: client.Transport, token: token}
		session, err := mcp.NewClient(&mcp.Implementation{Name: "git-preview-fixture", Version: "1"}, nil).Connect(ctx,
			&mcp.StreamableClientTransport{Endpoint: mcpURL, HTTPClient: &client, DisableStandaloneSSE: true}, nil)
		must(err)
		defer func() { _ = session.Close() }()
		catalog, err := session.ListTools(ctx, nil)
		must(err)
		var tool string
		for _, item := range catalog.Tools {
			if item.Title == "Open release" {
				tool = item.Name
				break
			}
		}
		if tool == "" {
			t.Fatal("a fresh core connection has no release entry point")
		}
		result, err := session.CallTool(ctx, &mcp.CallToolParams{Name: tool, Arguments: args})
		must(err)
		raw, err := json.Marshal(result.StructuredContent)
		must(err)
		var out snapshot
		if result.IsError || json.Unmarshal(raw, &out) != nil {
			t.Fatalf("invalid hosted preview result %s for %+v", raw, args)
		}
		return out
	}
	open := func(token string, q api.PreviewReleaseSelector) snapshot {
		t.Helper()
		out := openArguments(token, q)
		if !out.Matches(q) || (out.Status == api.PreviewReleaseWaiting || out.Preview != nil) &&
			out.Next.Tool != "gregale_open_release" {
			t.Fatalf("invalid hosted preview snapshot: %+v for %+v", out, q)
		}
		return out
	}
	selector := api.PreviewReleaseSelector{Repository: repo, CommitSHA: b}
	pending := open(key, selector)
	if pending.Status != api.PreviewReleaseWaiting || pending.Next.Arguments != selector {
		t.Fatalf("expected waiting for B with A healthy: %+v", pending)
	}
	<-reads

	watchCtx, cancel := context.WithTimeout(ctx, 45*time.Second)
	defer cancel()
	command := exec.CommandContext(watchCtx, cli, "--non-interactive", "--json", "release", "follow", "--preview", "--timeout", "35s")
	command.Dir = dir
	command.Env = append(os.Environ(), "GREGALE_API_URL="+customer.URL, "GREGALE_TOKEN="+key, "XDG_STATE_HOME="+t.TempDir())
	var stdout, stderr bytes.Buffer
	command.Stdout, command.Stderr = &stdout, &stderr
	must(command.Start())
	finished := make(chan error, 1)
	go func() { finished <- command.Wait() }()
	waitFor := func(id string) {
		t.Helper()
		for {
			select {
			case got := <-reads:
				if got == id {
					return
				}
			case err := <-finished:
				t.Fatalf("CLI finished before observing %q: %v (%s %s)", id, err, stdout.Bytes(), stderr.Bytes())
			case <-watchCtx.Done():
				t.Fatalf("CLI did not observe %q: %v", id, watchCtx.Err())
			}
		}
	}
	waitFor("")
	putHead(b)
	failed, build := enqueue(preview, b, repo)
	waitFor(failed.ID)
	building := open(key, pending.Next.Arguments)
	if building.Preview == nil || building.Preview.DeploymentID != failed.ID || building.Next.Arguments.DeploymentID != failed.ID ||
		building.Preview.BuildID != build.ID || building.Preview.BuildStatus != string(state.BuildRunning) {
		t.Fatalf("hosted MCP did not pin B as soon as it appeared: %+v", building)
	}
	const failure = "FastAPI B could not install the fixture dependency"
	var expected []string
	appendBuildLines := func(from, to int) {
		t.Helper()
		for i := from; i <= to; i++ {
			line := fmt.Sprintf("FastAPI B build step %02d", i)
			_, err := store.AppendDeploymentLog(ctx, failed.ID, "build", line)
			must(err)
			expected = append(expected, line)
			_, err = store.AppendDeploymentLog(ctx, failed.ID, "deploy", "unrelated rollout output")
			must(err)
		}
	}
	const interruptedAt = 21
	appendBuildLines(1, interruptedAt)
	readHostedLogs := func(start snapshot) (snapshot, []api.PreviewBuildLogLine) {
		t.Helper()
		var lines []api.PreviewBuildLogLine
		for {
			if start.BuildLogsNext == nil || start.BuildLogsNext.Tool != "gregale_open_release" {
				t.Fatalf("missing the exact build log continuation: %+v", start)
			}
			args := start.BuildLogsNext.Arguments
			next := openArguments(key, args)
			p := next.Preview
			if p == nil || p.DeploymentID != failed.ID || p.CommitSHA != b || !p.MatchesBuildLogCursor(args.PreviewBuildLogCursor) ||
				p.BuildLogPage.Status != api.PreviewBuildLogsAvailable {
				t.Fatalf("build log page did not match B: %+v", next)
			}
			lines = append(lines, p.BuildLogPage.Lines...)
			if !p.BuildLogPage.More {
				return next, lines
			}
			start = next
		}
	}
	logCommand := func(interruptAt int, extra ...string) ([]api.PreviewBuildLogLine, api.PreviewBuildLogCursor) {
		t.Helper()
		runCtx, stop := context.WithTimeout(ctx, 35*time.Second)
		defer stop()
		logArgs := []string{"--non-interactive", "--json", "release", "follow", "--preview", "--logs",
			"--repo", repo, "--commit", b, "--deployment", failed.ID, "--timeout", "28s"}
		cmd := exec.CommandContext(runCtx, cli, append(logArgs, extra...)...)
		cmd.Dir, cmd.Env = dir, command.Env
		var stderr bytes.Buffer
		cmd.Stderr = &stderr
		stdout, err := cmd.StdoutPipe()
		must(err)
		must(cmd.Start())
		var lines []api.PreviewBuildLogLine
		var checkpoint api.PreviewBuildLogCursor
		var status string
		scanner := bufio.NewScanner(stdout)
		scanner.Buffer(make([]byte, 4096), 256<<10)
		for scanner.Scan() {
			var event struct {
				Type string `json:"type"`
				api.PreviewBuildLogLine
				Resume      api.PreviewBuildLogCursor `json:"resume"`
				WatchStatus string                    `json:"watch_status"`
			}
			must(json.Unmarshal(scanner.Bytes(), &event))
			if event.Type == "build_log" {
				lines = append(lines, event.PreviewBuildLogLine)
				if !event.Resume.Valid() || event.Resume.BuildID != build.ID || event.Resume.AfterSeq != event.Seq {
					t.Fatalf("line lacked a usable resume cursor: %+v", event)
				}
				if len(lines) == interruptAt {
					must(cmd.Process.Signal(os.Interrupt))
				}
			} else {
				checkpoint, status = event.Resume, event.WatchStatus
			}
		}
		must(scanner.Err())
		err = cmd.Wait()
		code, wanted := 1, "complete"
		if interruptAt != 0 {
			code, wanted = 130, "interrupted"
		}
		var exit *exec.ExitError
		if !errors.As(err, &exit) || exit.ExitCode() != code || status != wanted || !checkpoint.Valid() {
			t.Fatalf("log watch ended with %s, checkpoint %+v, exit %v (%s)", status, checkpoint, err, stderr.String())
		}
		return lines, checkpoint
	}
	hostedPartial, firstHosted := readHostedLogs(building)
	firstCLI, checkpoint := logCommand(interruptedAt)
	if len(firstCLI) != interruptedAt || !slices.Equal(firstCLI, firstHosted) ||
		hostedPartial.BuildLogsNext == nil || hostedPartial.BuildLogsNext.Arguments.PreviewBuildLogCursor != checkpoint {
		t.Fatalf("CLI and hosted MCP did not reach the same checkpoint: CLI %+v hosted %+v", checkpoint, hostedPartial)
	}

	appendBuildLines(interruptedAt+1, 55)
	claim, err := store.BuildByID(ctx, build.ID)
	must(err)
	must(store.FailBuild(ctx, claim, state.FailureUserError, failure))
	expected = append(expected, "FAILED: "+failure)
	var exit *exec.ExitError
	if err := <-finished; err == nil || !errors.As(err, &exit) || exit.ExitCode() != 1 {
		t.Fatalf("CLI did not report the failed preview: %v (%s %s)", err, stdout.Bytes(), stderr.Bytes())
	}
	var cliResult snapshot
	must(json.Unmarshal(stdout.Bytes(), &cliResult))
	assertFailure := func(s snapshot) {
		t.Helper()
		p := s.Preview
		if p == nil || p.DeploymentID != failed.ID || p.CommitSHA != b || p.Status != string(state.DeployFailed) ||
			p.BuildID != build.ID || p.BuildStatus != string(state.BuildFailed) || p.BuildLogs == nil ||
			len(p.BuildLogs.Lines) == 0 || strings.TrimSpace(p.BuildLogs.Lines[len(p.BuildLogs.Lines)-1]) != "FAILED: "+failure {
			t.Fatalf("expected exact B failure and log: %+v", s)
		}
	}
	assertFailure(cliResult)
	if cliResult.Resume != building.Next.Arguments || cliResult.CheckoutBranch != "feature/catalog" {
		t.Fatalf("CLI resume or checkout context changed: %+v", cliResult)
	}

	c := commit("healthy C")
	latest := healthy(c)
	_, err = store.AppendDeploymentLog(ctx, latest.ID, "build", "FastAPI C build output")
	must(err)
	must(store.MarkDeploymentSuperseded(ctx, first.ID))
	_, remainingHosted := readHostedLogs(hostedPartial)
	remainingCLI, final := logCommand(0, "--build-id", checkpoint.BuildID, "--after-seq", checkpoint.AfterSeq)
	if !slices.Equal(remainingCLI, remainingHosted) || len(remainingCLI) == 0 || final.AfterSeq != remainingCLI[len(remainingCLI)-1].Seq {
		t.Fatalf("CLI and hosted MCP did not drain the same exact log pages: CLI %+v hosted %+v", remainingCLI, remainingHosted)
	}
	allLines := append(firstCLI, remainingCLI...)
	gotText := make([]string, 0, len(allLines))
	for _, line := range allLines {
		gotText = append(gotText, strings.TrimSpace(line.Line))
	}
	if !slices.Equal(gotText, expected) {
		t.Fatalf("build log resume lost, repeated, or mixed lines: %v", gotText)
	}
	assertFailure(open(key, building.Next.Arguments))
	resume := cliResult.Resume
	reopen := exec.CommandContext(ctx, cli, "--non-interactive", "--json", "release", "follow", "--preview",
		"--repo", resume.Repository, "--commit", resume.CommitSHA, "--app", resume.App, "--deployment", resume.DeploymentID, "--no-wait")
	reopen.Dir, reopen.Env = dir, command.Env
	raw, err := reopen.Output()
	must(err)
	var reopened snapshot
	must(json.Unmarshal(raw, &reopened))
	assertFailure(reopened)
	if got := open(key, api.PreviewReleaseSelector{Repository: repo, CommitSHA: c}); got.Preview == nil ||
		got.Preview.DeploymentID != latest.ID || got.Preview.Verification == nil || got.Preview.Verification.HTTPStatus != http.StatusOK ||
		got.Preview.Verification.DeploymentID != latest.ID {
		t.Fatalf("C did not have its own recorded FastAPI response: %+v", got)
	}
	compact := api.PreviewReleaseSelector{Repository: repo, CommitSHA: b, App: parent.Slug, DeploymentID: strings.ReplaceAll(failed.ID, "-", "")}
	if !compact.Valid() || compact.DeploymentID == failed.ID {
		t.Fatalf("expected a compact encoding of the tracked deployment: %+v", compact)
	}
	assertFailure(open(key, compact))
	if got := open(outsiderKey, building.Next.Arguments); got.Status != api.PreviewReleaseNotFound {
		t.Fatalf("unrelated connection saw the pinned preview: %+v", got)
	}

	otherParent, other := parents("git-fastapi-other")
	otherDeployment, _ := enqueue(other, b, repo)
	choices := open(key, selector)
	if choices.Status != api.PreviewReleaseChoose || len(choices.Choices) != 2 {
		t.Fatalf("multi-app commit did not require an exact choice: %+v", choices)
	}
	assertFailure(open(key, building.Next.Arguments))
	chosen := open(key, api.PreviewReleaseSelector{Repository: repo, CommitSHA: b, App: otherParent.Slug, DeploymentID: otherDeployment.ID})
	if chosen.Preview == nil || chosen.Preview.DeploymentID != otherDeployment.ID {
		t.Fatalf("could not select the other matching preview: %+v", chosen)
	}
	replacement, err := store.CreateBuild(ctx, otherDeployment.ID, otherDeployment.Kind, 1, "")
	must(err)
	ambiguousCursor := api.PreviewBuildLogCursor{BuildID: replacement.ID, AfterSeq: "0"}
	ambiguous := openArguments(key, struct {
		URL string `json:"url"`
		api.PreviewBuildLogCursor
	}{URL: chosen.SourceURL, PreviewBuildLogCursor: ambiguousCursor})
	if ambiguous.Preview == nil || !ambiguous.Preview.MatchesBuildLogCursor(ambiguousCursor) ||
		ambiguous.Preview.BuildLogPage.Status != api.PreviewBuildLogsUnavailable || ambiguous.BuildLogsNext != nil {
		t.Fatalf("ambiguous legacy logs advanced the cursor: %+v", ambiguous)
	}
	t.Log("CLI and hosted MCP resumed all 56 exact-build lines after disconnect, including B's atomic failure after C served FastAPI HTTP 200")
}
