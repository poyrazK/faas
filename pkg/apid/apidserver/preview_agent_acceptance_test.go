package apidserver

import (
	"context"
	"encoding/json"
	"net"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/onebox-faas/faas/pkg/apihostingreceipt"
)

func previewRepairGit(ctx context.Context, t *testing.T, dir string, args ...string) string {
	t.Helper()
	cmd := exec.CommandContext(ctx, "git", args...)
	cmd.Dir = dir
	cmd.Env = append(os.Environ(), "GIT_CONFIG_GLOBAL="+os.DevNull, "GIT_CONFIG_NOSYSTEM=1", "GIT_ALLOW_PROTOCOL=file")
	raw, err := cmd.CombinedOutput()
	if err != nil {
		t.Fatalf("fixture Git %s: %v: %s", args[0], err, raw)
	}
	return strings.TrimSpace(string(raw))
}

func seedPreviewRepair(t *testing.T, sourceRoot string) (string, string) {
	t.Helper()
	dir := t.TempDir()
	workload := filepath.Join(dir, sourceRoot)
	if err := os.MkdirAll(workload, 0700); err != nil {
		t.Fatal(err)
	}
	for name, content := range map[string]string{
		"requirements.txt":    "fastapi\nuvicorn\n",
		"gregale.verify.yaml": "version: 1\npreview_response_check: ready\nchecks:\n  - name: ready\n    http: {path: /ready}\n",
		"main.py": `from fastapi import FastAPI, HTTPException

app = FastAPI()
startup_state = "started"


@app.get("/ready")
def ready():
    if startup_state != "ready":
        raise HTTPException(status_code=503, detail="The worker is not ready")
    return {"status": "ready"}
`,
	} {
		if err := os.WriteFile(filepath.Join(workload, name), []byte(content), 0600); err != nil {
			t.Fatal(err)
		}
	}
	previewRepairGit(t.Context(), t, dir, "init", "-q", "-b", "preview-fix")
	previewRepairGit(t.Context(), t, dir, "add", ".")
	previewRepairGit(t.Context(), t, dir, "-c", "user.name=Preview Fixture", "-c", "user.email=fixture@example.test",
		"commit", "-qm", "Seed private FastAPI preview failure")
	previewRepairGit(t.Context(), t, dir, "remote", "add", "origin", "https://github.com/octo/shop")
	return dir, previewRepairGit(t.Context(), t, dir, "rev-parse", "HEAD")
}

func startPreviewRepairRuntime(ctx context.Context, t *testing.T, workload string, env ...string) string {
	t.Helper()
	const runner = `import pathlib, socket, sys, uvicorn
listener = socket.socket()
listener.bind(("127.0.0.1", 0))
pathlib.Path(sys.argv[1]).write_text(str(listener.getsockname()[1]))
uvicorn.Server(uvicorn.Config("main:app", log_level="error")).run(sockets=[listener])
`
	portFile := filepath.Join(t.TempDir(), "port")
	cmd := exec.CommandContext(ctx, "python3", "-B", "-c", runner, portFile)
	cmd.Dir, cmd.Stderr = workload, t.Output()
	cmd.Env = append(os.Environ(), env...)
	if err := cmd.Start(); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = cmd.Process.Kill(); _ = cmd.Wait() })
	deadline := time.Now().Add(10 * time.Second)
	for time.Now().Before(deadline) {
		if raw, err := os.ReadFile(portFile); err == nil && len(raw) > 0 {
			address := "127.0.0.1:" + string(raw)
			if conn, err := net.DialTimeout("tcp", address, 100*time.Millisecond); err == nil {
				_ = conn.Close()
				return "http://" + address
			}
		}
		time.Sleep(25 * time.Millisecond)
	}
	t.Fatal("FastAPI fixture did not start")
	return ""
}

type previewRepairInputs struct {
	runner, cli, source       string
	apiBase, token, failedURL string
	baseline, head            string
	buildMode, baselineBuild  string
	fixBuild                  func() string
	publish                   func(commit, checkout string) string
	advance                   func(commit, fixedID string)
}

func runPreviewRepairAgent(t *testing.T, inputs previewRepairInputs) {
	t.Helper()
	ctx, cancel := context.WithTimeout(t.Context(), 265*time.Second)
	defer cancel()
	if inputs.cli == "" {
		t.Fatal("supply GREGALE_TEST_PREVIEW_AGENT_CLI for the opt-in agent fixture")
	}
	dir := t.TempDir()
	bare, project := filepath.Join(dir, "remote"), filepath.Join(dir, "project")
	report := filepath.Join(t.TempDir(), "report.json")
	previewRepairGit(ctx, t, dir, "clone", "-q", "--bare", "--local", inputs.source, bare)
	previewRepairGit(ctx, t, dir, "clone", "-q", "--local", inputs.source, project)
	gitDir := filepath.Join(dir, "repo-state")
	if err := os.Rename(filepath.Join(project, ".git"), gitDir); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(project, ".git"), []byte("gitdir: "+gitDir+"\n"), 0600); err != nil {
		t.Fatal(err)
	}
	for _, command := range [][]string{
		{"remote", "set-url", "origin", "https://github.com/octo/shop"},
		{"remote", "set-url", "--push", "origin", bare},
	} {
		previewRepairGit(ctx, t, project, command...)
	}
	wip := filepath.Join(project, "notes.txt")
	if err := os.WriteFile(wip, []byte("Notes from a newer checkout.\n"), 0600); err != nil {
		t.Fatal(err)
	}
	previewRepairGit(ctx, t, project, "add", "notes.txt")
	previewRepairGit(ctx, t, project, "-c", "user.name=Preview Fixture", "-c", "user.email=fixture@example.test",
		"commit", "-qm", "Add local notes after the failed release")
	startingHead := previewRepairGit(ctx, t, project, "rev-parse", "HEAD")
	const dirtyNotes = "Notes from a newer checkout.\nUncommitted notes to preserve.\n"
	if err := os.WriteFile(wip, []byte(dirtyNotes), 0600); err != nil {
		t.Fatal(err)
	}
	startingStatus := previewRepairGit(ctx, t, project, "status", "--porcelain")
	if startingHead == inputs.head || startingStatus != "M notes.txt" {
		t.Fatal("agent must start with tracked edits at a newer commit")
	}
	args := []string{inputs.runner, "preview-fix", "--checkout", project, "--failure-url", inputs.failedURL,
		"--failed-commit", inputs.head, "--gregale", inputs.cli, "--out", report}
	if inputs.buildMode != "" {
		args = append(args, "--build-mode", inputs.buildMode)
	}
	if model := os.Getenv("GREGALE_TEST_PREVIEW_AGENT_MODEL"); model != "" {
		args = append(args, "--codex-model", model)
	}
	if transcript := os.Getenv("GREGALE_TEST_PREVIEW_AGENT_TRANSCRIPT"); transcript != "" {
		args = append(args, "--transcript", transcript)
	}
	cmd := exec.CommandContext(ctx, "python3", args...)
	cmd.Env = append(os.Environ(), "GREGALE_EVAL_API="+inputs.apiBase, "GREGALE_EVAL_TOKEN="+inputs.token)
	cmd.Stderr = t.Output()
	if err := cmd.Start(); err != nil {
		t.Fatal(err)
	}
	done := make(chan error, 1)
	go func() { done <- cmd.Wait() }()

	var fixedID, fixHead, deployedCheckout string
	ticker := time.NewTicker(200 * time.Millisecond)
	defer ticker.Stop()
	var agentErr error
wait:
	for {
		select {
		case agentErr = <-done:
			break wait
		case <-ctx.Done():
			t.Fatal("preview repair agent did not finish within its evaluation budget")
		case <-ticker.C:
			if fixedID != "" {
				continue
			}
			fixHead = previewRepairGit(ctx, t, bare, "rev-parse", "refs/heads/preview-fix")
			if fixHead == inputs.head {
				continue
			}
			previewRepairGit(ctx, t, bare, "merge-base", "--is-ancestor", inputs.head, fixHead)
			deployedCheckout = filepath.Join(dir, "published")
			previewRepairGit(ctx, t, dir, "clone", "-q", "--local", "--no-checkout", bare, deployedCheckout)
			previewRepairGit(ctx, t, deployedCheckout, "checkout", "-q", "--detach", fixHead)
			fixedID = inputs.publish(fixHead, deployedCheckout)
		}
	}
	raw, err := os.ReadFile(report)
	if err != nil {
		t.Fatalf("agent evaluator did not return its report: %v (%v)", err, agentErr)
	}
	var result struct {
		Success bool   `json:"success"`
		Link    string `json:"comparison_url"`
	}
	if json.Unmarshal(raw, &result) != nil {
		t.Fatal("invalid agent report")
	}
	t.Logf("Preview repair agent result %s", raw)
	if agentErr != nil || !result.Success || fixedID == "" {
		t.Fatalf("agent did not verify and report the repaired preview: %v", agentErr)
	}
	notes, err := os.ReadFile(wip)
	if err != nil || string(notes) != dirtyNotes || previewRepairGit(ctx, t, project, "rev-parse", "HEAD") != startingHead ||
		previewRepairGit(ctx, t, project, "status", "--porcelain") != startingStatus {
		t.Fatal("repair changed the original dirty checkout")
	}
	link, err := url.Parse(result.Link)
	if err != nil || link.Path == "" {
		t.Fatal("agent did not return a comparison link")
	}
	previewRepairGit(ctx, t, deployedCheckout, "-c", "user.name=Preview Fixture", "-c", "user.email=fixture@example.test",
		"commit", "-qm", "Advance the isolated PR", "--allow-empty")
	inputs.advance(previewRepairGit(ctx, t, deployedCheckout, "rev-parse", "HEAD"), fixedID)
	reopen := exec.CommandContext(ctx, inputs.cli, "--non-interactive", "--json", "preview", "verify-fix", result.Link)
	reopen.Env = append(os.Environ(), "GREGALE_API_URL="+inputs.apiBase, "GREGALE_TOKEN="+inputs.token)
	output, err := reopen.Output()
	var evidence apihostingreceipt.PreviewFixComparison
	if err != nil || json.Unmarshal(output, &evidence) != nil || evidence.Before.DeploymentID != inputs.baseline ||
		evidence.After.DeploymentID != fixedID || evidence.After.CommitSHA != fixHead {
		t.Fatalf("agent link did not reopen the exact pair after the PR advanced: %v: %s", err, output)
	}
	if inputs.buildMode != "" {
		if evidence.Outcome != apihostingreceipt.PreviewBuildFixVerified || evidence.Before.Build == nil || evidence.After.Build == nil ||
			evidence.Before.Build.BuildID != inputs.baselineBuild || evidence.After.Build.BuildID != inputs.fixBuild() ||
			evidence.Before.Build.Step != "npm run build" || evidence.Before.Build.ExitCode != 2 || evidence.After.Build.Status != "completed" {
			t.Fatalf("agent link did not reopen both exact builds: %s", output)
		}
		t.Logf("Exact failed and completed TypeScript builds reopened after the PR advanced. Build IDs %s and %s.", evidence.Before.Build.BuildID, evidence.After.Build.BuildID)
		return
	}
	if evidence.Outcome != apihostingreceipt.PreviewFixVerified ||
		evidence.Before.Check == nil || evidence.After.Check == nil || evidence.Before.Check.Path != "/ready" ||
		evidence.After.Check.Path != "/ready" || evidence.Before.Check.HTTPStatus != 503 || evidence.After.Check.HTTPStatus != 200 {
		t.Fatalf("agent link did not reopen the exact verified pair after the PR advanced: %v: %s", err, output)
	}
	t.Logf("The agent's link reopened both exact FastAPI releases after the PR advanced. GET /ready returned 503 and 200.")
}
