//go:build !no_pg

package apidserver

import (
	"bytes"
	"encoding/json"
	"errors"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"github.com/onebox-faas/faas/pkg/api"
)

type browserRepairSubmissionFixture struct {
	Status        string `json:"status"`
	FixCommit     string `json:"fix_commit_sha"`
	ExpectedHead  string `json:"expected_head"`
	PlanHash      string `json:"plan_hash"`
	TestedTree    string `json:"tested_source_tree"`
	FailedCheckID string `json:"failed_browser_check_id"`
	TrackingURL   string `json:"tracking_url"`
	DiffCommand   string `json:"diff_command"`
	ApplyCommand  string `json:"apply_command"`
}

func submitBrowserFixtureRepair(t *testing.T, cli, apiURL, token, preview, workspace, backend string,
	failed api.PreviewBrowserCheck, sourceRepo string) browserRepairSubmissionFixture {
	t.Helper()
	root := filepath.Dir(backend)
	git := func(args ...string) string {
		t.Helper()
		return previewRepairGit(t.Context(), t, root, args...)
	}
	commit := func(message string) string {
		t.Helper()
		git("add", "api/main.py")
		git("-c", "user.name=Fixture", "-c", "user.email=fixture@example.test", "-c", "commit.gpgSign=false", "commit", "-qm", message)
		return git("rev-parse", "HEAD")
	}
	fix := commit("Fix locally tested catalog")
	raw, err := os.ReadFile(filepath.Join(backend, "main.py"))
	if err != nil || !bytes.Contains(raw, []byte("status_code=200")) {
		t.Fatalf("read the passing source: %v", err)
	}
	if err := os.WriteFile(filepath.Join(backend, "main.py"), bytes.ReplaceAll(raw, []byte("status_code=200"), []byte("status_code=201")), 0600); err != nil {
		t.Fatal(err)
	}
	untested := commit("Edit after local pass")
	remote := filepath.Join(t.TempDir(), "remote.git")
	previewRepairGit(t.Context(), t, sourceRepo, "init", "-q", "--bare", remote)
	localURL := (&url.URL{Scheme: "file", Path: remote}).String()
	previewRepairGit(t.Context(), t, sourceRepo, "-c", "protocol.file.allow=always", "push", "-q", localURL, failed.CommitSHA+":refs/heads/preview-fix")
	bin, _, pushes := previewSubmissionFixtureGitForRepo(t, failed.Repository, remote, "")
	if err := os.Symlink(cli, filepath.Join(bin, "gregale")); err != nil {
		t.Fatal(err)
	}
	path := bin + string(os.PathListSeparator) + os.Getenv("PATH")
	invoke := func(cmd *exec.Cmd) ([]byte, string, error) {
		t.Helper()
		cmd.Dir = root
		cmd.Env = append(os.Environ(), "PATH="+path, "GREGALE_API_URL="+apiURL, "GREGALE_TOKEN="+token)
		var stderr bytes.Buffer
		cmd.Stderr = &stderr
		stdout, err := cmd.Output()
		return stdout, stderr.String(), err
	}
	run := func(args ...string) ([]byte, string, error) {
		t.Helper()
		return invoke(exec.CommandContext(t.Context(), cli, append([]string{"--non-interactive", "--json", "preview"}, args...)...))
	}
	readHead := func() string {
		return git("--git-dir="+remote, "rev-parse", "refs/heads/preview-fix")
	}
	decode := func(raw []byte, stderr string, err error) browserRepairSubmissionFixture {
		t.Helper()
		var out browserRepairSubmissionFixture
		if err != nil || json.Unmarshal(raw, &out) != nil {
			t.Fatalf("browser submission failed: %s\n%s (%v)", raw, stderr, err)
		}
		return out
	}
	args := []string{"submit-fix", preview, "--browser-check", failed.ID, "--path", workspace}
	if raw, stderr, err := run(args...); err == nil || !strings.Contains(stderr, "differs from the locally tested source") {
		t.Fatalf("an untested commit was accepted: %s\n%s (%v)", raw, stderr, err)
	}
	git("checkout", "-q", "--detach", fix)
	plan := decode(run(args...))
	if plan.Status != "review_required" || plan.TestedTree != git("rev-parse", fix+"^{tree}") ||
		plan.FixCommit != fix || plan.ExpectedHead != failed.CommitSHA || plan.FailedCheckID != failed.ID ||
		len(plan.PlanHash) != 64 || readHead() != failed.CommitSHA ||
		!strings.Contains(plan.ApplyCommand, "--apply "+plan.PlanHash) || !strings.Contains(plan.DiffCommand, failed.CommitSHA+" "+fix) {
		t.Fatalf("browser fix review did not pin the tested commit and original failure: %+v", plan)
	}
	apply := func() ([]byte, string, error) {
		t.Helper()
		return invoke(exec.CommandContext(t.Context(), "sh", "-c", plan.ApplyCommand))
	}
	moved := git("-c", "user.name=Fixture", "-c", "user.email=fixture@example.test", "commit-tree",
		untested+"^{tree}", "-p", failed.CommitSHA, "-m", "Separate change on the PR")
	git("-c", "protocol.file.allow=always", "push", "-q", localURL, moved+":refs/heads/preview-fix")
	if stdout, stderr, err := apply(); err == nil || !strings.Contains(stderr, "PR head changed") || readHead() != moved {
		t.Fatalf("approval did not respect the moved branch: %s\n%s (%v)", stdout, stderr, err)
	}
	git("--git-dir="+remote, "update-ref", "refs/heads/preview-fix", failed.CommitSHA)
	reviewed := decode(apply())
	again := decode(apply())
	attempts, err := os.ReadFile(pushes)
	if err != nil || string(attempts) != "push\n" || readHead() != fix ||
		reviewed.Status != "tracking" || reviewed.TrackingURL == "" || reviewed.TrackingURL != again.TrackingURL {
		t.Fatalf("browser submission did not record one approved push and stable tracking link: %+v, %q (%v)", reviewed, attempts, err)
	}
	stdout, stderr, err := run("verify-fix", reviewed.TrackingURL)
	var pending api.PreviewBrowserFixComparison
	var exit *exec.ExitError
	if !errors.As(err, &exit) || exit.ExitCode() != 1 || json.Unmarshal(stdout, &pending) != nil ||
		pending.Outcome != api.PreviewBrowserFixPending || pending.Before.ID != failed.ID || pending.Recheck.FixCommitSHA != fix {
		t.Fatalf("tracking link did not follow the pushed fix commit: %s\n%s (%v)", stdout, stderr, err)
	}
	t.Logf("Rejected the untested commit and moved head, pushed %s once, and opened tracking for failed browser check %s.", fix, failed.ID)
	return reviewed
}
