package journeys

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/url"
	"os/exec"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"testing"
	"time"
)

const fastAPIReleaseRepoEnv = "GREGALE_E2E_FASTAPI_RELEASE_REPO"

var (
	fixtureRepository = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9-]*/[A-Za-z0-9_][A-Za-z0-9_.-]*$`)
	fixtureHost       = regexp.MustCompile(`^[a-z0-9]+([.-][a-z0-9]+)*$`)
	fixturePreview    = regexp.MustCompile(`^[a-z][a-z0-9-]{1,61}[a-z0-9]$`)
	fixtureApp        = regexp.MustCompile(`^[a-z][a-z0-9-]{1,30}[a-z0-9]$`)
	fixtureDeployment = regexp.MustCompile(`^[0-9a-f]{8}(-[0-9a-f]{4}){3}-[0-9a-f]{12}$`)
	fixtureCommit     = regexp.MustCompile(`^[0-9a-f]{40}$`)
)

type fastAPIReleaseFixture struct {
	repo, app, dashboard, playwright, deployDomain string
}

func loadFastAPIReleaseFixture(tg *target, getenv func(string) string) error {
	repo := getenv(fastAPIReleaseRepoEnv)
	if repo == "" {
		return nil
	}
	f := fastAPIReleaseFixture{repo: repo, app: getenv("GREGALE_E2E_FASTAPI_RELEASE_APP"),
		dashboard:    strings.TrimRight(getenv("GREGALE_E2E_FASTAPI_RELEASE_DASHBOARD"), "/"),
		playwright:   getenv("GREGALE_E2E_PLAYWRIGHT_MODULE"),
		deployDomain: getenv("GREGALE_E2E_FASTAPI_RELEASE_DEPLOY_DOMAIN")}
	if f.deployDomain == "" {
		f.deployDomain = tg.appsDomain
	}
	if tg.tier != tierFull || tg.token == "" || tg.session == "" {
		return fmt.Errorf("the hosted FastAPI journey requires full tier, an owner API token and the staging dashboard session")
	}
	if !fixtureRepository.MatchString(f.repo) || !fixtureApp.MatchString(f.app) {
		return fmt.Errorf("the hosted FastAPI journey requires the private owner/repo and dedicated app slug")
	}
	for _, origin := range []string{tg.api, f.dashboard} {
		u, err := url.Parse(origin)
		if err != nil || u.Scheme != "https" || u.Hostname() == "" ||
			u.User != nil || u.Path != "" || u.RawQuery != "" || u.ForceQuery || u.Fragment != "" ||
			isProductionFixtureHost(u.Hostname()) {
			return fmt.Errorf("the hosted FastAPI journey requires explicit HTTPS staging API and dashboard origins")
		}
	}
	if !fixtureHost.MatchString(tg.appsDomain) || !fixtureHost.MatchString(f.deployDomain) {
		return fmt.Errorf("use staging app and deployment preview domains")
	}
	if !filepath.IsAbs(f.playwright) {
		return fmt.Errorf("set GREGALE_E2E_PLAYWRIGHT_MODULE to the absolute installed Playwright module path")
	}
	if sweep := getenv("GREGALE_E2E_SWEEP_HOURS"); sweep != "" && sweep != "0" {
		return fmt.Errorf("use --sweep-hours 0 with the hosted FastAPI journey")
	}
	tg.fastAPIRelease = &f
	return nil
}

func isProductionFixtureHost(host string) bool {
	switch strings.ToLower(strings.TrimSuffix(host, ".")) {
	case "api.gregale.dev", "api.gregale.app", "gregale.dev", "gregale.app", "www.gregale.dev", "www.gregale.app":
		return true
	}
	return false
}

// TestHostedFastAPIRelease drives an already-connected fixture app and private
// GitHub repository on an isolated candidate installation.
func TestHostedFastAPIRelease(t *testing.T) {
	tg := needs(t, tierFull, true)
	f := tg.fastAPIRelease
	if f == nil {
		t.Skip("set " + fastAPIReleaseRepoEnv + " to enable the hosted FastAPI release journey")
	}
	s := newStory(t)
	var predecessor, predecessorVersion, head, previewID, mergedSHA, candidate string
	var pr int
	var branchCreated, restoreAccess bool
	branch := "e2ej-fastapi-" + tg.runID
	version := "release-" + tg.runID
	preview := ""
	base := tg.appURL(f.app)
	repoAPI := "repos/" + f.repo

	t.Cleanup(func() {
		if restoreAccess {
			if result := tg.run(t, time.Minute, "app", f.app, "--no-require-authn"); result.exit != 0 {
				t.Errorf("restore the fixture's open app access: %s", result.problem())
			}
		}
		if pr != 0 {
			ghQuiet("pr", "close", strconv.Itoa(pr), "--repo", f.repo)
		}
		if preview != "" {
			if result := tg.run(t, 2*time.Minute, "preview", "delete", preview); result.exit != 0 && result.problemCode() != "not_found" {
				t.Errorf("remove the fixture preview %s: %s", preview, result.problem())
			}
		}
		if branchCreated {
			ghQuiet("api", "-X", "DELETE", repoAPI+"/git/refs/heads/"+branch)
		}
	})

	s.step("fixture_preflight", func(t *testing.T) {
		for _, tool := range []string{"gh", "node"} {
			if _, err := exec.LookPath(tool); err != nil {
				t.Fatalf("%s is required for hosted acceptance: %v", tool, err)
			}
		}
		account := object(t, tg.ok(t, time.Minute, "whoami").stdout)
		if plan := str(account, "plan"); plan != "pro" && plan != "scale" {
			t.Fatalf("zero-traffic staging requires a Pro or Scale fixture, got %q", plan)
		}
		f.browser(t, tg, map[string]any{"mode": "preflight"})
		repo := object(t, []byte(gh(t, "api", repoAPI)))
		if field(repo, "private") != true || field(repo, "permissions.push") != true || str(repo, "default_branch") != "main" {
			t.Fatal("use the writable private fixture repository with main as its default branch")
		}
		marker := object(t, []byte(ghFileContent(t, f.repo, "main", "gregale-fastapi-release-fixture.json")))
		if str(marker, "app") != f.app || str(marker, "api") != tg.api {
			t.Fatal("the repository fixture marker must name this staging API and app")
		}
		if automation := object(t, tg.ok(t, time.Minute, "release", "automation", "status", "--app", f.app).stdout); str(automation, "mode") != "disabled" {
			t.Fatal("disable automatic promotion on the fixture so the journey can observe 0% traffic")
		}
		serving := asList(object(t, tg.ok(t, time.Minute, "release", "list", "--app", f.app).stdout)["items"])
		for _, d := range serving {
			if str(d, "scope") == "default" && str(d, "status") == "live" && field(d, "traffic_percent") == float64(100) {
				predecessor = str(d, "id")
				break
			}
		}
		ready := get(base + "/ready")
		if !fixtureDeployment.MatchString(predecessor) || ready.status != http.StatusOK {
			t.Fatal("seed the fixture app with one healthy serving FastAPI release")
		}
		predecessorVersion = str(jsonBody(t, ready), "version")
		if predecessorVersion == "" || predecessorVersion == version {
			t.Fatal("the seeded FastAPI release must have a different fixture version")
		}
		t.Logf("serving predecessor %s", predecessor)
	})

	s.step("open_pull_request", func(t *testing.T) {
		// PR previews inherit the parent app's gate. Protect this fixture
		// before opening the PR and restore open access before production smoke.
		restoreAccess = true
		tg.ok(t, time.Minute, "app", f.app, "--require-authn")
		main := strings.TrimSpace(gh(t, "api", repoAPI+"/git/ref/heads/main", "--jq", ".object.sha"))
		gh(t, "api", repoAPI+"/git/refs", "-f", "ref=refs/heads/"+branch, "-f", "sha="+main)
		branchCreated = true
		head = ghPutFile(t, f.repo, branch, "version.txt", version+"\n", "FastAPI release journey "+tg.runID)
		opened := object(t, []byte(gh(t, "api", "-X", "POST", repoAPI+"/pulls",
			"-f", "head="+branch, "-f", "base=main", "-f", "title=FastAPI release journey "+tg.runID)))
		number, _ := field(opened, "number").(float64)
		pr = int(number)
		if pr < 1 || str(opened, "head.sha") != head || !fixtureCommit.MatchString(head) {
			t.Fatal("GitHub did not return the exact pull request head")
		}
	})

	s.step("protected_preview", func(t *testing.T) {
		eventually(t, "GitHub creates the preview", 5*time.Minute, 10*time.Second, func() (bool, string) {
			result := tg.run(t, time.Minute, "preview", "list", "--app", f.app, "--json")
			if result.exit != 0 {
				return false, result.problem()
			}
			var items []struct {
				Slug     string `json:"slug"`
				PRNumber int    `json:"pr_number"`
			}
			if err := json.Unmarshal(result.stdout, &items); err != nil {
				return false, err.Error()
			}
			for _, item := range items {
				if item.PRNumber == pr && strings.HasPrefix(item.Slug, fmt.Sprintf("pr-%d-", pr)) && fixturePreview.MatchString(item.Slug) {
					preview = item.Slug
					return true, preview
				}
			}
			return false, fmt.Sprintf("waiting for PR #%d", pr)
		})
		wait := object(t, tg.ok(t, deployLimit+time.Minute, "preview", "wait", preview, "--commit", head, "--timeout", deployLimit.String()).stdout)
		previewID = str(wait, "deployment.id")
		if field(wait, "ready") != true || !fixtureDeployment.MatchString(previewID) {
			t.Fatal("preview wait did not identify the exact serving PR deployment")
		}
		verification := object(t, tg.ok(t, time.Minute, "preview", "verify", preview, "--head", head,
			"--deployment", previewID, "--path", "/ready").stdout)
		if field(verification, "verified") != true || str(verification, "commit_sha") != head || str(verification, "deployment_id") != previewID {
			t.Fatal("preview verification did not match its PR head and deployment")
		}
		link := str(verification, "review_url")
		if !strings.HasPrefix(link, f.dashboard+"/dashboard/apps/"+preview+"/deployments/"+previewID) {
			t.Fatal("verification did not return the staging dashboard link for the exact preview")
		}
		opened := object(t, tg.ok(t, time.Minute, "release", "open", link).stdout)
		if str(opened, "preview.deployment_id") != previewID || str(opened, "preview.commit_sha") != head ||
			str(opened, "preview.verification.deployment_id") != previewID ||
			str(opened, "preview.verification.checked_path") != "/ready" || field(opened, "preview.verification.http_status") != float64(http.StatusOK) {
			t.Fatal("opening the private preview link did not recover its exact response proof")
		}
		tested := object(t, tg.ok(t, time.Minute, "preview", "request", link, "--path", "/ready").stdout)
		if field(tested, "http_status") != float64(http.StatusOK) || str(tested, "deployment_id") != previewID ||
			str(tested, "commit_sha") != head || str(tested, "recheck.deployment_id") != previewID {
			t.Fatal("the dashboard preview route did not respond from the expected release")
		}
		f.browser(t, tg, map[string]any{"mode": "preview", "preview": preview, "deployment": previewID, "version": version})
		t.Logf("protected preview %s served pull request head %s", previewID, head)
	})

	s.step("merge_and_stage", func(t *testing.T) {
		tg.ok(t, time.Minute, "app", f.app, "--no-require-authn")
		restoreAccess = false
		gh(t, "pr", "merge", strconv.Itoa(pr), "--repo", f.repo, "--merge", "--match-head-commit", head)
		pull := object(t, []byte(gh(t, "api", repoAPI+"/pulls/"+strconv.Itoa(pr))))
		mergedSHA = str(pull, "merge_commit_sha")
		if field(pull, "merged") != true || !fixtureCommit.MatchString(mergedSHA) {
			t.Fatal("GitHub did not return an exact merged commit")
		}
		eventually(t, "the merge stages a verified candidate at zero traffic", deployLimit, 10*time.Second, func() (bool, string) {
			list := tg.run(t, time.Minute, "release", "list", "--app", f.app, "--limit", "10")
			if list.exit != 0 {
				return false, list.problem()
			}
			for _, d := range asList(object(t, list.stdout)["items"]) {
				if str(d, "commit_sha") != mergedSHA || str(d, "scope") != "default" {
					continue
				}
				candidate = str(d, "id")
				if !fixtureDeployment.MatchString(candidate) || candidate == predecessor || candidate == previewID ||
					field(d, "traffic_percent") != float64(0) {
					t.Fatal("the production candidate must be distinct and at zero traffic")
				}
				tl := f.timeline(t, tg, candidate)
				if str(tl, "release_evidence.staging.status") == "verified" &&
					str(tl, "release_evidence.next_action.expected_current_deployment_id") == predecessor {
					return true, candidate
				}
				return false, str(tl, "phase") + " " + str(tl, "release_evidence.staging.status")
			}
			return false, "no release for " + mergedSHA
		})
		stillServing := get(base + "/ready")
		if stillServing.status != http.StatusOK || str(jsonBody(t, stillServing), "version") != predecessorVersion {
			t.Fatal("the zero-traffic candidate changed the canonical FastAPI response")
		}
		t.Logf("staged candidate %s for merge %s", candidate, mergedSHA)
	})

	s.step("canonical_response", func(t *testing.T) {
		tg.ok(t, 4*time.Minute, "release", "traffic", "promote", "--app", f.app, "--deployment", candidate, "--if-serving", predecessor, "--verify-production")
		timeline := f.timeline(t, tg, candidate)
		proof := field(timeline, "release_evidence.promotion.verification.production")
		if str(proof, "status") != "verified" || str(proof, "observed_deployment_id") != candidate ||
			str(proof, "expected_deployment_id") != candidate || field(proof, "http_status") != float64(200) ||
			str(proof, "url") != base+"/ready" || field(timeline, "traffic_percent") != float64(100) {
			t.Fatal("the canonical production response did not prove the exact promoted release")
		}
		check := get(base + "/ready")
		if check.status != http.StatusOK || str(jsonBody(t, check), "version") != version {
			t.Fatal("canonical FastAPI served a different fixture version")
		}
		t.Logf("canonical HTTP 200 attributed to %s", candidate)
	})

	s.step("smoke_rerun_and_resume", func(t *testing.T) {
		key := tg.scopedKey(t, "fa-agent", "agent", "apps:read")
		endpoint := tg.api + "/mcp"
		before := openMCP(t, endpoint, key)
		first := waitFastAPISmoke(t, tg, f, candidate, "failed", 1)
		runID, err := fastAPISmokeRunID(f.repo, first[0])
		if err != nil {
			t.Fatal(err)
		}
		if field(first[0], "run_attempt") != float64(1) || str(first[0], "status") != "failed" {
			t.Fatal("the first smoke attempt must report a failure")
		}
		eventually(t, "GitHub finishes the failed smoke job", 5*time.Minute, 5*time.Second, func() (bool, string) {
			run := object(t, []byte(gh(t, "api", repoAPI+"/actions/runs/"+runID)))
			if str(run, "head_sha") != mergedSHA || str(run, "event") != "deployment_status" || field(run, "run_attempt") != float64(1) {
				t.Fatal("the reported smoke job does not belong to this merge and attempt")
			}
			return str(run, "status") == "completed" && str(run, "conclusion") == "failure", str(run, "status") + " " + str(run, "conclusion")
		})
		gh(t, "run", "rerun", runID, "--failed", "--repo", f.repo)
		second := waitFastAPISmoke(t, tg, f, candidate, "passed", 2)
		verifyFastAPISmokeHistory(t, f.repo, second)
		if str(second[1], "job_url") != str(first[0], "job_url") || str(second[0], "run_id") != runID {
			t.Fatal("the prior smoke attempt changed during its GitHub rerun")
		}
		runNumber, _ := strconv.ParseUint(runID, 10, 63)
		eventually(t, "GitHub completes the passing rerun", 5*time.Minute, 5*time.Second, func() (bool, string) {
			job := object(t, []byte(gh(t, "api", repoAPI+"/actions/jobs/"+str(second[0], "job_id"))))
			if str(job, "head_sha") != mergedSHA || field(job, "run_id") != float64(runNumber) {
				t.Fatal("the passing job does not belong to the expected GitHub run and merge")
			}
			return str(job, "status") == "completed" && str(job, "conclusion") == "success",
				str(job, "status") + " " + str(job, "conclusion")
		})
		resumed := openMCP(t, endpoint, key)
		if before.id == "" || resumed.id == "" || before.id == resumed.id {
			t.Fatal("the hosted MCP bridge did not create a fresh session")
		}
		reply := resumed.call(t, "tools/call", map[string]any{"name": "gregale_get_deployment", "arguments": map[string]any{"deployment_id": candidate}})
		payload := field(reply, "structuredContent")
		if field(reply, "isError") == true || str(payload, "id") != candidate || str(payload, fastAPISmokePath+".status") != "passed" {
			t.Fatal("fresh hosted MCP did not recover the exact release's passing smoke status")
		}
		mcpAttempts := asList(field(payload, fastAPISmokePath+".attempts"))
		verifyFastAPISmokeHistory(t, f.repo, mcpAttempts)
		for i, attempt := range mcpAttempts {
			if str(attempt, "job_url") != str(second[i], "job_url") {
				t.Fatal("the CLI and hosted MCP returned different job links")
			}
		}
		f.browser(t, tg, map[string]any{"mode": "release", "deployment": candidate,
			"failedJob": str(second[1], "job_url"), "passedJob": str(second[0], "job_url")})
		t.Logf("failed job %s and passing job %s", str(second[1], "job_url"), str(second[0], "job_url"))
	})
}

const fastAPISmokePath = "release_evidence.github_production_check.workflow_delivery.smoke"

func (f fastAPIReleaseFixture) timeline(t *testing.T, tg *target, deployment string) map[string]any {
	t.Helper()
	tl := object(t, tg.ok(t, time.Minute, "release", "timeline", deployment).stdout)
	if str(tl, "deployment_id") != deployment || str(tl, "app") != f.app {
		t.Fatal("the release timeline returned a different app or deployment")
	}
	return tl
}

func waitFastAPISmoke(t *testing.T, tg *target, f *fastAPIReleaseFixture, deployment, status string, count int) []any {
	t.Helper()
	var attempts []any
	eventually(t, "production smoke reaches "+status, 12*time.Minute, 10*time.Second, func() (bool, string) {
		tl := f.timeline(t, tg, deployment)
		smoke := field(tl, fastAPISmokePath)
		attempts = asList(field(smoke, "attempts"))
		return str(smoke, "status") == status && len(attempts) == count, str(smoke, "status")
	})
	return attempts
}

func fastAPISmokeRunID(repo string, attempt any) (string, error) {
	run, job := str(attempt, "run_id"), str(attempt, "job_id")
	runNumber, runErr := strconv.ParseUint(run, 10, 63)
	jobNumber, jobErr := strconv.ParseUint(job, 10, 63)
	if runErr != nil || jobErr != nil || runNumber == 0 || jobNumber == 0 ||
		str(attempt, "job_url") != "https://github.com/"+repo+"/runs/"+run+"/jobs/"+job {
		return "", fmt.Errorf("invalid smoke attempt or job link for the fixture repository")
	}
	return run, nil
}

func verifyFastAPISmokeHistory(t *testing.T, repo string, attempts []any) {
	t.Helper()
	if len(attempts) != 2 || field(attempts[0], "run_attempt") != float64(2) || field(attempts[1], "run_attempt") != float64(1) ||
		str(attempts[0], "status") != "passed" || str(attempts[1], "status") != "failed" {
		t.Fatal("expected the passing rerun followed by the original failed smoke attempt")
	}
	passed, passedErr := fastAPISmokeRunID(repo, attempts[0])
	failed, failedErr := fastAPISmokeRunID(repo, attempts[1])
	if passedErr != nil || failedErr != nil || passed != failed || str(attempts[0], "job_id") == str(attempts[1], "job_id") {
		t.Fatal("expected distinct GitHub job links for the same run")
	}
}

func (f fastAPIReleaseFixture) browser(t *testing.T, tg *target, payload map[string]any) {
	t.Helper()
	payload["dashboard"], payload["session"], payload["playwright"] = f.dashboard, tg.session, f.playwright
	payload["appsDomain"], payload["deployDomain"] = tg.appsDomain, f.deployDomain
	request, err := json.Marshal(payload)
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithTimeout(t.Context(), 90*time.Second)
	defer cancel()
	cmd := exec.CommandContext(ctx, "node", "testdata/fastapi-release/browser.cjs")
	cmd.Stdin = bytes.NewReader(request)
	if out, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("hosted browser check: %v (%s)", err, strings.TrimSpace(string(out)))
	}
}

func TestHarnessFastAPIReleaseFixture(t *testing.T) {
	for _, tc := range []struct {
		name, key, value string
		wantErr          bool
	}{
		{name: "staging"},
		{name: "disabled", key: fastAPIReleaseRepoEnv},
		{name: "production API", key: "GREGALE_E2E_API", value: "https://api.gregale.dev", wantErr: true},
		{name: "no API", key: "GREGALE_E2E_API", wantErr: true},
		{name: "production dashboard", key: "GREGALE_E2E_FASTAPI_RELEASE_DASHBOARD", value: "https://gregale.app", wantErr: true},
		{name: "credentials in URL", key: "GREGALE_E2E_FASTAPI_RELEASE_DASHBOARD", value: "https://user@stage.example", wantErr: true},
		{name: "with account sweep", key: "GREGALE_E2E_SWEEP_HOURS", value: "3", wantErr: true},
		{name: "missing session", key: "GREGALE_E2E_SESSION", wantErr: true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			values := map[string]string{
				fastAPIReleaseRepoEnv:                   "octo/private-fixture",
				"GREGALE_E2E_FASTAPI_RELEASE_APP":       "fastapi-fixture",
				"GREGALE_E2E_FASTAPI_RELEASE_DASHBOARD": "https://stage.example",
				"GREGALE_E2E_PLAYWRIGHT_MODULE":         "/test/playwright",
				"GREGALE_E2E_API":                       "https://api.stage.example",
				"GREGALE_E2E_TIER":                      "full",
				"GREGALE_E2E_TOKEN":                     "synthetic-owner",
				"GREGALE_E2E_SESSION":                   "synthetic-session",
			}
			if tc.key != "" {
				values[tc.key] = tc.value
			}
			target, err := loadTarget(func(key string) string { return values[key] })
			if (err != nil) != tc.wantErr {
				t.Fatalf("loadTarget error = %v, want error %t", err, tc.wantErr)
			}
			if err == nil && (target.fastAPIRelease != nil) != (values[fastAPIReleaseRepoEnv] != "") {
				t.Fatal("fixture selection differed from its explicit opt-in")
			}
		})
	}
}
