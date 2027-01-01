package journeys

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"github.com/onebox-faas/faas/pkg/githubscope"
	"github.com/onebox-faas/faas/pkg/sessioncookie"
	"net/http"
	"os"
	"os/exec"
	"strconv"
	"strings"
	"testing"
	"time"
)

// Both fixture accounts must first authorize the same GitHub App installation
// through Connect GitHub. Tokens authenticate the test, never substitute for
// the browser authorization. This journey owns the fixture repo while running.
func TestGitHubDeploysSharedInstallation(t *testing.T) {
	first := needs(t, tierFull, true)
	secondToken := os.Getenv("GREGALE_E2E_GITHUB_SECOND_TOKEN")
	repo := os.Getenv("GREGALE_E2E_GITHUB_REPO")
	if secondToken == "" || repo == "" {
		t.Skip("requires a GitHub fixture repo and GREGALE_E2E_GITHUB_SECOND_TOKEN for a separately connected account")
	}
	if _, err := exec.LookPath("gh"); err != nil {
		t.Skip("the gh CLI is not installed")
	}
	second := &target{api: first.api, appsDomain: first.appsDomain, token: secondToken, cli: first.cli,
		runID: first.runID + "s", tier: first.tier, home: t.TempDir(), deploySlots: make(chan struct{}, 1)}
	ids := make([]string, 0, 2)
	for _, account := range []*target{first, second} {
		who := object(t, account.ok(t, time.Minute, "whoami").stdout)
		ids = append(ids, str(who, "id"))
	}

	if ids[0] == "" || ids[0] == ids[1] {
		t.Fatal("shared GitHub acceptance requires two different Gregale accounts")
	}
	slugA, baseA := first.deployProbe(t, "github-shared-a")
	slugB, baseB := second.deployProbe(t, "github-shared-b")
	first.ok(t, 2*time.Minute, "github", "link", slugA, "--repo", repo, "--branch", "main")
	second.ok(t, 2*time.Minute, "github", "link", slugB, "--repo", repo, "--branch", "main")
	version := "gh-a"
	if strings.TrimSpace(ghFileContent(t, repo, "main", "version.txt")) == version {
		version = "gh-b"
	}
	commit := ghPutFile(t, repo, "main", "version.txt", version+"\n", "shared GitHub journey "+first.runID)
	expectVersion(t, baseA, version, 15*time.Minute)
	expectVersion(t, baseB, version, 15*time.Minute)
	for _, fixture := range []struct {
		account *target
		slug    string
	}{{first, slugA}, {second, slugB}} {
		result := fixture.account.run(t, time.Minute, "github", "status", fixture.slug)
		if result.exit != 0 || !strings.Contains(string(result.stdout), repo) {
			t.Fatalf("connection changed after shared push: %s", result.problem())
		}
	}
	eventually(t, "independent account checks on the same commit", 5*time.Minute, 15*time.Second, func() (bool, string) {
		runs := gh(t, "api", "repos/"+repo+"/commits/"+commit+"/check-runs", "--jq", `[.check_runs[] | .name] | join(";")`)
		for _, id := range ids {
			if !strings.Contains(runs, githubscope.Tag(githubscope.WithAccount(context.Background(), id))) {
				return false, runs
			}
		}
		return true, runs
	})
	branch := "e2ej-shared-" + first.runID
	gh(t, "api", "repos/"+repo+"/git/refs", "-f", "ref=refs/heads/"+branch, "-f", "sha="+commit)
	t.Cleanup(func() { ghQuiet("api", "-X", "DELETE", "repos/"+repo+"/git/refs/heads/"+branch) })
	ghPutFile(t, repo, branch, "version.txt", "pr-preview\n", "shared account preview "+first.runID)
	prURL := strings.TrimSpace(gh(t, "pr", "create", "--repo", repo, "--head", branch, "--base", "main", "--title", "shared account preview "+first.runID, "--body", "Gregale shared-account acceptance journey."))
	number, err := strconv.Atoi(prURL[strings.LastIndex(prURL, "/")+1:])
	if err != nil {
		t.Fatal("invalid fixture PR URL")
	}
	t.Cleanup(func() { ghQuiet("pr", "close", strconv.Itoa(number), "--repo", repo) })
	for _, fixture := range []struct {
		account *target
		slug    string
	}{{first, slugA}, {second, slugB}} {
		preview := fmt.Sprintf("pr-%d-%s", number, fixture.slug)
		t.Cleanup(func() { fixture.account.run(t, 2*time.Minute, "preview", "delete", preview) })
		eventually(t, "automatic shared preview "+fixture.slug, 5*time.Minute, 15*time.Second, func() (bool, string) {
			result := fixture.account.run(t, time.Minute, "preview", "list", "--app", fixture.slug)
			return result.exit == 0 && strings.Contains(string(result.stdout), preview), result.problem()
		})
		fixture.account.ok(t, 25*time.Minute, "preview", "wait", preview, "--timeout", "20m")
		expectVersion(t, fixture.account.appURL(preview), "pr-preview", 5*time.Minute)
	}
	// Account-wide disconnect is browser-only. Supply a disposable fixture
	// session explicitly; never substitute an API key or disconnect a live user.
	sessionCookie := os.Getenv("GREGALE_E2E_GITHUB_FIRST_SESSION")
	if sessionCookie == "" {
		t.Log("account-wide browser disconnect requires GREGALE_E2E_GITHUB_FIRST_SESSION; API acceptance covers it locally")
		return
	}
	status := fetch(http.MethodGet, first.api+"/v1/install/connections", map[string]string{"Cookie": sessioncookie.Name + "=" + sessionCookie})
	var connections struct {
		CSRFToken   string `json:"csrf_token"`
		Connections []struct {
			ID int64 `json:"installation_id"`
		} `json:"connections"`
	}
	if status.status != 200 || json.Unmarshal(status.body, &connections) != nil || len(connections.Connections) != 1 {
		t.Fatal("fixture browser session must own exactly one disposable installation")
	}
	csrfCookie := ""
	for _, cookie := range (&http.Response{Header: status.header}).Cookies() {
		if cookie.Name == "faas_csrf_github_account" {
			csrfCookie = cookie.Value
		}
	}
	payload, err := json.Marshal(map[string]string{"csrf_token": connections.CSRFToken})
	if err != nil {
		t.Fatal(err)
	}
	req, err := http.NewRequest(http.MethodDelete, fmt.Sprintf("%s/v1/install/connections/%d", first.api, connections.Connections[0].ID), strings.NewReader(string(payload)))
	if err != nil {
		t.Fatal(err)
	}
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Origin", first.api)
	req.AddCookie(&http.Cookie{Name: sessioncookie.Name, Value: sessionCookie})
	req.AddCookie(&http.Cookie{Name: "faas_csrf_github_account", Value: csrfCookie})
	response, err := httpClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	response.Body.Close()
	if response.StatusCode != 204 {
		t.Fatalf("disconnect fixture status %d", response.StatusCode)
	}
	next := "gh-b"
	if version == next {
		next = "gh-a"
	}
	ghPutFile(t, repo, "main", "version.txt", next+"\n", "verify remaining Gregale connection "+first.runID)
	expectVersion(t, baseB, next, 15*time.Minute)
	expectVersion(t, baseA, version, time.Minute)
	for index, account := range []*target{first, second} {
		who := object(t, account.ok(t, time.Minute, "whoami").stdout)
		if str(who, "id") != ids[index] {
			t.Fatal("disconnect changed account identity")
		}
	}

}

// TestGitHubDeploys binds an app to the fixture repository (set
// GREGALE_E2E_GITHUB_REPO, e.g. poyrazK/gregale-e2e-fixture, which the
// account's Gregale GitHub App installation can see) and checks
// push-to-deploy, the Checks status on the pushed commit, source review of
// that commit, and a pull-request preview from open to close (rows 5, 16,
// 27). It drives GitHub with the `gh` CLI and its login.
//
// The fixture's main branch alternates between two fixed versions, gh-a and
// gh-b, and pull requests always carry pr-preview, so after the first runs
// every build is a build-cache hit.
func TestGitHubDeploys(t *testing.T) {
	tg := needs(t, tierFull, true)
	repo := os.Getenv("GREGALE_E2E_GITHUB_REPO")
	if repo == "" {
		t.Skip("no fixture repository: set GREGALE_E2E_GITHUB_REPO (scripts/e2e-journeys.sh --github-repo)")
	}
	if _, err := exec.LookPath("gh"); err != nil {
		t.Skip("the gh CLI is not installed")
	}
	t.Parallel()
	slug, base := tg.deployProbe(t, "github")
	s := newStory(t)

	s.step("bind", func(t *testing.T) {
		// Branch-to-scope mappings need a project-backed app; a plain app
		// deploys its production branch.
		tg.ok(t, 2*time.Minute, "github", "link", slug, "--repo", repo, "--branch", "main")
		eventually(t, "the binding is healthy", 2*time.Minute, 5*time.Second, func() (bool, string) {
			res := tg.run(t, time.Minute, "github", "status", slug)
			return res.exit == 0 && strings.Contains(string(res.stdout), repo), res.problem() + tail(string(res.stdout), 300)
		})
	})

	var pushed, commit string
	// A check, not a step: source review and PR previews only need the
	// pushed commit, not its deployment.
	s.check("push_to_deploy", func(t *testing.T) {
		current := strings.TrimSpace(ghFileContent(t, repo, "main", "version.txt"))
		pushed = "gh-a"
		if current == "gh-a" {
			pushed = "gh-b"
		}
		commit = ghPutFile(t, repo, "main", "version.txt", pushed+"\n", "e2e journeys run "+tg.runID)
		t.Logf("pushed %s to %s main as %s", pushed, repo, commit)
		defer func() {
			if t.Failed() {
				// Say whether the push created a deployment and how it ended.
				res := tg.run(t, time.Minute, "release", "list", "--app", slug, "--limit", "3")
				t.Logf("deployments after the push: %s", tail(string(res.stdout), 1500))
				status := tg.run(t, time.Minute, "github", "status", slug)
				t.Logf("github status: %s", tail(string(status.stdout), 800))
			}
		}()
		expectVersion(t, base, pushed, 15*time.Minute)
	})
	s.check("checks_status", func(t *testing.T) {
		eventually(t, "a successful Gregale check on the pushed commit", 5*time.Minute, 15*time.Second, func() (bool, string) {
			runs := gh(t, "api", "repos/"+repo+"/commits/"+commit+"/check-runs",
				"--jq", `[.check_runs[] | "\(.app.slug)|\(.name)|\(.status)|\(.conclusion)"] | join(";")`)
			statuses := gh(t, "api", "repos/"+repo+"/commits/"+commit+"/status",
				"--jq", `[.statuses[] | "\(.context)|\(.state)"] | join(";")`)
			all := strings.ToLower(runs + ";" + statuses)
			ok := strings.Contains(all, "gregale") && (strings.Contains(all, "|success") || strings.Contains(all, "completed|success"))
			return ok, "checks: " + runs + " statuses: " + statuses
		})
	})
	s.check("source_review", func(t *testing.T) {
		key := tg.scopedKey(t, "review")
		r := tg.apiCall(http.MethodPost, "/v1/apps/"+slug+"/source-review", map[string]string{"repo": repo, "ref": commit}, key)
		if r.status != http.StatusOK {
			t.Fatalf("source review of %s@%s: %s", repo, commit, r)
		}
		if got := str(jsonBody(t, r), "commit_sha"); got != commit {
			t.Fatalf("source review pinned %s, want %s", got, commit)
		}
	})
	autoPreview := false
	var number int
	var preview string
	// Registered on the journey so it runs before the app is deleted: an
	// app with a live preview cannot be deleted (traffic_policy_too_complex).
	t.Cleanup(func() {
		if preview != "" {
			tg.run(t, 2*time.Minute, "preview", "delete", preview)
		}
	})
	s.check("pull_request_preview", func(t *testing.T) {
		// What production serves before the PR; the preview must not change it.
		before := currentVersion(t, base)
		branch := "e2ej-" + tg.runID
		gh(t, "api", "repos/"+repo+"/git/refs", "-f", "ref=refs/heads/"+branch, "-f", "sha="+commit)
		t.Cleanup(func() { ghQuiet("api", "-X", "DELETE", "repos/"+repo+"/git/refs/heads/"+branch) })
		ghPutFile(t, repo, branch, "version.txt", "pr-preview\n", "e2e journeys preview "+tg.runID)
		prURL := strings.TrimSpace(gh(t, "pr", "create", "--repo", repo, "--head", branch, "--base", "main",
			"--title", "e2e journeys preview "+tg.runID, "--body", "Opened and closed by the Gregale journey suite."))
		n, err := strconv.Atoi(prURL[strings.LastIndex(prURL, "/")+1:])
		if err != nil {
			t.Fatalf("gh pr create printed %q", prURL)
		}
		number = n
		t.Cleanup(func() { ghQuiet("pr", "close", strconv.Itoa(number), "--repo", repo) })
		preview = fmt.Sprintf("pr-%d-%s", number, slug)

		// The GitHub App should create the preview on its own; create it
		// explicitly if it has not appeared, so the serving check still runs.
		appeared := false
		deadline := time.Now().Add(5 * time.Minute)
		for time.Now().Before(deadline) {
			if res := tg.run(t, time.Minute, "preview", "list", "--app", slug); strings.Contains(string(res.stdout), preview) {
				appeared = true
				break
			}
			time.Sleep(15 * time.Second)
		}
		autoPreview = appeared
		if !appeared {
			t.Logf("opening PR #%d created no preview within 5 minutes; creating it with the CLI", number)
			tg.ok(t, 25*time.Minute, "preview", "create", "--app", slug, "--repo", repo, "--ref", branch,
				"--pr-number", strconv.Itoa(number), "--wait")
		}
		tg.ok(t, 25*time.Minute, "preview", "wait", preview, "--timeout", "20m")
		expectVersion(t, tg.appURL(preview), "pr-preview", 5*time.Minute)
		expectVersion(t, base, before, time.Minute)
	})
	s.check("preview_removed_on_pr_close", func(t *testing.T) {
		if preview == "" {
			t.Skip("blocked: no preview was created")
		}
		closedAt := time.Now()
		gh(t, "pr", "close", strconv.Itoa(number), "--repo", repo)
		// A closed PR's preview keeps serving for its 24-hour grace
		// (docs/preview-environments.md, Lifecycle) before the janitor tears
		// it down, so the journey checks the close was recorded with that
		// deadline. preview_destroy below removes it.
		eventually(t, "closing the PR starts the preview's 24-hour grace", 5*time.Minute, 15*time.Second, func() (bool, string) {
			res := tg.run(t, time.Minute, "preview", "list", "--app", slug, "--json")
			if res.exit != 0 {
				return false, tail(string(res.stderr), 200)
			}
			var items []struct {
				Slug      string     `json:"slug"`
				PRState   string     `json:"pr_state"`
				ExpiresAt *time.Time `json:"expires_at"`
			}
			if err := json.Unmarshal(res.stdout, &items); err != nil {
				return false, fmt.Sprintf("decode preview list: %v: %s", err, tail(string(res.stdout), 200))
			}
			for _, item := range items {
				if item.Slug != preview {
					continue
				}
				if item.PRState != "closed" || item.ExpiresAt == nil {
					return false, fmt.Sprintf("pr_state=%q expires_at=%v", item.PRState, item.ExpiresAt)
				}
				grace := item.ExpiresAt.Sub(closedAt)
				return grace > 23*time.Hour && grace < 25*time.Hour, fmt.Sprintf("expires %s after the close, want about 24h", grace.Round(time.Minute))
			}
			return false, "preview " + preview + " is no longer listed; the grace was skipped"
		})
	})
	s.check("preview_destroy", func(t *testing.T) {
		if preview == "" {
			t.Skip("the preview is already gone")
		}
		tg.ok(t, 2*time.Minute, "preview", "delete", preview)
		eventually(t, "a destroyed preview stops serving", 2*time.Minute, 5*time.Second, func() (bool, string) {
			r := get(tg.appURL(preview) + "/")
			return r.status == http.StatusNotFound, r.String()
		})
		preview = ""
	})
	// Separate from the lifecycle above so the GitHub App's automatic
	// preview is judged on its own (docs/preview-environments.md: every PR
	// against a connected repository gets one, no CI needed).
	s.check("preview_created_on_pr_open", func(t *testing.T) {
		if !autoPreview {
			t.Fatalf("opening a pull request created no preview within 5 minutes")
		}
	})
}

// gh runs the GitHub CLI and fails the test on error.
func gh(t *testing.T, args ...string) string {
	t.Helper()
	out, err := ghTry(args...)
	if err != nil {
		t.Fatal(err)
	}
	return out
}

// ghTry is gh for a poll, which must outlive one lost request.
func ghTry(args ...string) (string, error) {
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Minute)
	defer cancel()
	out, err := exec.CommandContext(ctx, "gh", args...).CombinedOutput()
	if err != nil {
		return "", fmt.Errorf("gh %s: %w: %s", strings.Join(args, " "), err, tail(string(out), 500))
	}
	return string(out), nil
}

// ghQuiet runs the GitHub CLI for cleanup, ignoring errors.
func ghQuiet(args ...string) {
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Minute)
	defer cancel()
	_ = exec.CommandContext(ctx, "gh", args...).Run()
}

func ghFileContent(t *testing.T, repo, ref, path string) string {
	t.Helper()
	encoded := gh(t, "api", "repos/"+repo+"/contents/"+path+"?ref="+ref, "--jq", ".content")
	b, err := base64.StdEncoding.DecodeString(strings.ReplaceAll(strings.TrimSpace(encoded), "\n", ""))
	if err != nil {
		t.Fatalf("decode %s: %v", path, err)
	}
	return string(b)
}

// ghPutFile commits content to path on branch and returns the commit SHA.
func ghPutFile(t *testing.T, repo, branch, path, content, message string) string {
	t.Helper()
	sha := strings.TrimSpace(gh(t, "api", "repos/"+repo+"/contents/"+path+"?ref="+branch, "--jq", ".sha"))
	return strings.TrimSpace(gh(t, "api", "-X", "PUT", "repos/"+repo+"/contents/"+path,
		"-f", "message="+message, "-f", "branch="+branch, "-f", "sha="+sha,
		"-f", "content="+base64.StdEncoding.EncodeToString([]byte(content)), "--jq", ".commit.sha"))
}
