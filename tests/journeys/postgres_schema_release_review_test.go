package journeys

import (
	"bytes"
	"encoding/json"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func testPostgresSchemaReleaseReview(t *testing.T, tg *target, reviewedManifest, approvedSHA, candidateSHA string) {
	t.Helper()
	release := t.TempDir()
	git := func(args ...string) string {
		t.Helper()
		cmd := exec.Command("git", append([]string{"-C", release}, args...)...)
		body, err := cmd.CombinedOutput()
		if err != nil {
			t.Fatalf("git %s: %v (%s)", strings.Join(args, " "), err, body)
		}
		return strings.TrimSpace(string(body))
	}
	git("init", "--quiet")
	git("config", "user.name", "Release fixture")
	git("config", "user.email", "release@example.test")
	git("config", "core.hooksPath", "/dev/null")
	git("config", "commit.gpgsign", "false")
	const manifestName = "postgres schema.json"
	manifestPath := filepath.Join(release, manifestName)
	body, err := os.ReadFile(reviewedManifest)
	if err != nil {
		t.Fatal(err)
	}
	var committed bytes.Buffer
	if err := json.Compact(&committed, body); err != nil {
		t.Fatal(err)
	}
	write := func(path string, body []byte) {
		t.Helper()
		if err := os.WriteFile(path, body, 0600); err != nil {
			t.Fatal(err)
		}
	}
	write(manifestPath, committed.Bytes())
	git("add", "--", manifestName)
	git("commit", "--quiet", "-m", "Squash the reviewed baseline")
	commit := git("rev-parse", "HEAD")
	write(manifestPath, []byte("worktree contents differ from the selected commit"))

	work := t.TempDir()
	reportPath, output := filepath.Join(work, "review.json"), filepath.Join(work, "verified.json")
	data, err := json.Marshal(map[string]any{
		"schema_version": 1, "status": "verified", "code": "schema_proposal_verified",
		"base_sha": strings.Repeat("a", 40), "head_sha": strings.Repeat("b", 40),
		"approved_manifest_sha256": approvedSHA, "candidate_manifest_sha256": candidateSHA,
		"manifest_path": "/previous-runner/review-private-marker.json",
	})
	if err != nil {
		t.Fatal(err)
	}
	write(reportPath, data)
	verify := func(commit, output string) cliResult {
		t.Helper()
		return tg.exec(t, "", release, time.Minute, "postgres", "schema", "verify", "--review-report", reportPath,
			"--release-commit", commit, "--manifest", manifestName, "--out", output, "--json")
	}
	verified := verify(commit, output)
	var result struct {
		Status         string
		Code           string
		Commit         string `json:"release_commit"`
		ReviewedSHA256 string `json:"reviewed_manifest_sha256"`
		ReleaseSHA256  string `json:"release_manifest_sha256"`
	}
	if verified.exit != 0 || json.Unmarshal(verified.stdout, &result) != nil || result.Status != "verified" ||
		result.Commit != commit || result.ReviewedSHA256 != candidateSHA || result.ReleaseSHA256 != candidateSHA ||
		bytes.Contains(verified.stdout, []byte("review-private-marker")) {
		t.Fatalf("verify release: exit=%d stdout=%s stderr=%s", verified.exit, verified.stdout, verified.stderr)
	}
	if got, err := os.ReadFile(output); err != nil || !bytes.Equal(got, committed.Bytes()) {
		t.Fatalf("did not publish the committed manifest unchanged: %v", err)
	}
	if err := os.Remove(manifestPath); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink("elsewhere.json", manifestPath); err != nil {
		t.Fatal(err)
	}
	git("add", "--", manifestName)
	git("commit", "--quiet", "-m", "Replace digest manifest with a symlink")
	blockedOutput := filepath.Join(work, "blocked.json")
	blocked := verify(git("rev-parse", "HEAD"), blockedOutput)
	if blocked.exit != 2 || json.Unmarshal(blocked.stdout, &result) != nil || result.Code != "postgres_schema_release_manifest_unavailable" {
		t.Fatalf("verify symlink: exit=%d stdout=%s stderr=%s", blocked.exit, blocked.stdout, blocked.stderr)
	}
	if _, err := os.Lstat(blockedOutput); !os.IsNotExist(err) {
		t.Fatalf("blocked release wrote a manifest: %v", err)
	}
}
