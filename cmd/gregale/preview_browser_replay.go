package main

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"strings"
	"sync"
	"time"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/safetext"
)

func replayRepairBrowserCheck(ctx context.Context, path string, workspace browserRepairWorkspace, envFile string, checkFix bool) (string, string, error) {
	ctx, cancel := context.WithTimeout(ctx, 10*time.Minute)
	defer cancel()
	passPath := filepath.Join(path, browserRepairPassFilename)
	if checkFix {
		if err := os.Remove(passPath); err != nil && !errors.Is(err, os.ErrNotExist) {
			return "blocked", "", err
		}
	}
	specRoot := filepath.Join(path, "spec")
	if root, _, err := matchDevLocalPreviewCheckout(specRoot, workspace.specCheckout()); err != nil || root != specRoot {
		return "blocked", "", fmt.Errorf("restore the spec checkout at %s", workspace.Check.CommitSHA)
	}
	if err := checkLocalBrowserSpec(specRoot, workspace.Check); err != nil {
		return "check_changed", "", err
	}
	shell := environWithout(os.Environ(), tokenEnvVar, legacyTokenEnvVar, "GH_TOKEN", "GITHUB_TOKEN",
		"ACTIONS_ID_TOKEN_REQUEST_TOKEN", "GREGALE_API_URL", "GREGALE_PREVIEW_WORKLOAD_URLS")
	_, _, values, err := devLocalInputs(specRoot, envFile, envFile != "")
	if err != nil {
		return "blocked", "", err
	}
	testEnv := devLocalEnv(shell, nil, values)
	playwright := filepath.Join(specRoot, "node_modules", "@playwright", "test", "cli.js")
	if _, err := os.Stat(playwright); errors.Is(err, os.ErrNotExist) {
		if _, err := os.Stat(filepath.Join(specRoot, "package-lock.json")); err != nil {
			return "blocked", "", errors.New("the recorded browser spec checkout needs an npm lockfile with @playwright/test")
		}
		if err := runRepairBrowserProcess(ctx, specRoot, "npm ci", testEnv, osStderr); err != nil {
			return "blocked", "", fmt.Errorf("install recorded Playwright dependencies: %w", err)
		}
	}
	if err := checkLocalBrowserSpec(specRoot, workspace.Check); err != nil {
		return "check_changed", "", err
	}
	run, stop := context.WithCancelCause(ctx)
	var workers sync.WaitGroup
	defer func() {
		stop(nil)
		workers.Wait()
	}()
	apps := make([]devLocalAppOptions, 0, len(workspace.Workloads))
	origins := make(map[string]string, len(workspace.Workloads))
	var baseURL string
	var pass browserRepairPass
	var repairRoot, repairEnvFile string
	for _, workload := range workspace.Workloads {
		checkout := browserRepairWorkloadDir(path, workload.ParentApp)
		editing := checkFix && workload.ParentApp == workspace.RepairApp
		root, source, head, err := devLocalPreviewCheckout(checkout, workload)
		if err != nil {
			return "blocked", "", fmt.Errorf("prepare %s: %w", workload.ParentApp, err)
		}
		if root != checkout {
			return "blocked", "", fmt.Errorf("restore the recorded checkout for %s", workload.ParentApp)
		}
		if head != workload.CommitSHA && (!editing || !previewFixAncestor(ctx, root, workload.CommitSHA, head)) {
			return "blocked", "", fmt.Errorf("restore %s to its recorded source at %s", workload.ParentApp, workload.CommitSHA)
		}
		project, testFile, fileEnv, err := devLocalInputs(source, envFile, envFile != "")
		if err != nil {
			return "blocked", "", err
		}
		if !editing {
			if err := requireCleanDevLocalPreviewCheckout(root, testFile); err != nil {
				return "blocked", "", fmt.Errorf("%s must stay at its recorded source: %w", workload.ParentApp, err)
			}
		}
		if err := checkDevLocalPreviewInputs(workload, root, project, shell, fileEnv, false); err != nil {
			return "blocked", "", fmt.Errorf("%s: %w", workload.ParentApp, err)
		}
		fns, plan, err := planDevLocalWorkload(project, "")
		if err != nil {
			return "blocked", "", fmt.Errorf("%s: %w", workload.ParentApp, err)
		}
		if plan == nil {
			return "blocked", "", fmt.Errorf("%s needs a local HTTP app", workload.ParentApp)
		}
		env := devLocalEnv(shell, nil, fileEnv)
		if err := devLocalPreflight(ctx, project, fns, plan, env); err != nil {
			return "blocked", "", fmt.Errorf("%s: %w", workload.ParentApp, err)
		}
		if editing {
			tree, err := localRepairSourceTree(ctx, root, testFile)
			if err != nil {
				return "blocked", "", err
			}
			repairRoot, repairEnvFile = root, testFile
			pass = browserRepairPass{CheckID: workspace.Check.ID, SpecSHA256: workspace.Check.SpecSHA256,
				Workload: workload.ParentApp, DeploymentID: workload.DeploymentID, SourceTree: tree}
		}
		listener, err := net.Listen("tcp", "127.0.0.1:0")
		if err != nil {
			return "blocked", "", err
		}
		defer func() { _ = listener.Close() }()
		origin := "http://" + listener.Addr().String()
		origins[workload.ParentApp] = origin
		if workload.PreviewSlug == workspace.Preview {
			baseURL = origin
		}
		apps = append(apps, devLocalAppOptions{root: project, plan: *plan, env: env, listener: listener,
			envConfig: devLocalEnvConfig{path: testFile}, noReload: true, out: osStderr, errOut: osStderr})
	}
	addresses, err := json.Marshal(origins)
	if err != nil {
		return "blocked", "", err
	}
	workloadEnv := "GREGALE_PREVIEW_WORKLOAD_URLS=" + string(addresses)
	ready := make(chan struct{}, len(apps))
	for i, app := range apps {
		app.env = append(environWithout(app.env, "GREGALE_PREVIEW_WORKLOAD_URLS"), workloadEnv)
		app.onReady = func() { ready <- struct{}{} }
		workers.Go(func() {
			if err := serveDevLocalApp(run, app); err != nil {
				stop(fmt.Errorf("%s: %w", workspace.Workloads[i].ParentApp, err))
			}
		})
	}
	for range apps {
		select {
		case <-run.Done():
			return "blocked", "", context.Cause(run)
		case <-ready:
		}
	}
	testEnv = append(environWithout(testEnv, "GREGALE_PREVIEW_WORKLOAD_URLS"), workloadEnv)
	passed, failure, err := runRepairPlaywright(run, specRoot, workspace.Check.Spec, baseURL, testEnv)
	if err != nil {
		return "blocked", "", err
	}
	switch {
	case checkFix && passed:
		if err := checkLocalBrowserSpec(specRoot, workspace.Check); err != nil {
			return "check_changed", "", err
		}
		tree, err := localRepairSourceTree(ctx, repairRoot, repairEnvFile)
		if err != nil {
			return "blocked", "", err
		}
		if tree != pass.SourceTree {
			return "source_changed", "", errors.New("the repair source changed during the browser check. Rerun --check-fix")
		}
		raw, err := json.MarshalIndent(pass, "", "  ")
		if err != nil {
			return "blocked", "", err
		}
		if err := writeConfigAtomic(passPath, raw); err != nil {
			return "blocked", "", err
		}
		return "passed", "", nil
	case checkFix:
		return "failed", failure, nil
	case !passed && failure == workspace.Check.FirstFailure:
		return "matched", failure, nil
	default:
		return "mismatch", failure, errors.New("the local Playwright result differs from the recorded failure")
	}
}

func checkLocalBrowserSpec(root string, check api.PreviewBrowserCheck) error {
	changes, err := runGitCmd(root, "status", "--porcelain=v1", "--untracked-files=no")
	if err != nil {
		return err
	}
	if changes != "" {
		return errors.New("the recorded Playwright checkout has tracked changes")
	}
	path := filepath.Join(root, filepath.FromSlash(check.Spec))
	resolved, err := filepath.EvalSymlinks(path)
	if err != nil || resolved != path {
		return errors.New("the recorded Playwright spec is unavailable in the test checkout")
	}
	raw, err := os.ReadFile(path)
	if err != nil {
		return err
	}
	digest := sha256.Sum256(raw)
	if hex.EncodeToString(digest[:]) != check.SpecSHA256 {
		return errors.New("the Playwright spec differs from the recorded browser run")
	}
	return nil
}

func runRepairPlaywright(ctx context.Context, root, spec, baseURL string, env []string) (bool, string, error) {
	tmp, err := os.MkdirTemp("", "gregale-browser-replay-*")
	if err != nil {
		return false, "", err
	}
	defer func() { _ = os.RemoveAll(tmp) }()
	config := map[string]any{"testDir": root, "outputDir": filepath.Join(tmp, "results"),
		"use": map[string]any{"baseURL": baseURL}}
	for _, assignment := range env {
		if executable, ok := strings.CutPrefix(assignment, "GREGALE_BROWSER_EXECUTABLE="); ok && executable != "" {
			config["use"].(map[string]any)["launchOptions"] = map[string]string{"executablePath": executable}
		}
	}
	raw, err := json.Marshal(config)
	if err != nil {
		return false, "", err
	}
	configPath := filepath.Join(tmp, "playwright.config.cjs")
	if err := os.WriteFile(configPath, append([]byte("module.exports = "), raw...), 0600); err != nil {
		return false, "", err
	}
	reportFile, err := os.Create(filepath.Join(tmp, "report.json"))
	if err != nil {
		return false, "", err
	}
	defer func() { _ = reportFile.Close() }()
	command := "node ./node_modules/@playwright/test/cli.js test --config " + safetext.ShellSingleQuote(configPath) +
		" --reporter=json -- " + safetext.ShellSingleQuote(regexp.QuoteMeta("/"+spec)+"$")
	runErr := runRepairBrowserProcess(ctx, root, command, env, reportFile)
	if ctx.Err() != nil {
		return false, "", context.Cause(ctx)
	}
	if _, err := reportFile.Seek(0, io.SeekStart); err != nil {
		return false, "", err
	}
	var report struct {
		Suites []repairPlaywrightSuite
		Errors []json.RawMessage
		Stats  struct{ Expected, Unexpected int }
	}
	var exit *exec.ExitError
	if err := json.NewDecoder(io.LimitReader(reportFile, 4<<20)).Decode(&report); err != nil || len(report.Errors) != 0 {
		return false, "", errors.New("the Playwright run did not complete. Check the local dependencies, Chromium installation, and spec")
	}
	if runErr == nil && report.Stats.Expected > 0 {
		return true, "", nil
	}
	if errors.As(runErr, &exit) && exit.ExitCode() == 1 && report.Stats.Unexpected > 0 {
		if title := repairBrowserFirstFailure(report.Suites); title != "" {
			return false, title, nil
		}
	}
	return false, "", errors.New("the Playwright run did not report an executed test result")
}

type repairPlaywrightSuite struct {
	Suites []repairPlaywrightSuite
	Specs  []struct {
		Title string
		OK    *bool
	}
}

func repairBrowserFirstFailure(suites []repairPlaywrightSuite) string {
	for _, suite := range suites {
		for _, spec := range suite.Specs {
			if spec.OK != nil && !*spec.OK {
				title := spec.Title[:min(120, len(spec.Title))]
				if api.ValidPreviewBrowserCheckTitle(title) {
					return title
				}
				return "Playwright test"
			}
		}
		if title := repairBrowserFirstFailure(suite.Suites); title != "" {
			return title
		}
	}
	return ""
}

func runRepairBrowserProcess(ctx context.Context, root, command string, env []string, out io.Writer) (result error) {
	process, err := startDevLocalAppProcess(root, devLocalAppPlan{command: command}, env, out, osStderr)
	if err != nil {
		return err
	}
	defer func() { result = errors.Join(result, process.stop()) }()
	select {
	case <-ctx.Done():
		return context.Cause(ctx)
	case <-process.done:
		return process.err
	}
}
