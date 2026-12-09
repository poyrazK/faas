package apidserver

import (
	"encoding/json"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"github.com/onebox-faas/faas/pkg/safetext"
)

// submitPreviewFixtureFix exercises the real CLI and Git receive-pack using an
// isolated bare remote. The fixture stands in for GitHub's PR lookup and HTTPS.
func submitPreviewFixtureFix(t *testing.T, failedURL, checkout, remote, original, intervening, fix, gitConfig string, publish bool,
	run func(cwd, config, path string, args ...string) ([]byte, error)) string {
	t.Helper()
	bin, mode, pushes := previewSubmissionFixtureGit(t, remote, intervening)
	path := bin + string(os.PathListSeparator) + os.Getenv("PATH")
	type receipt struct {
		Repository        string `json:"repository"`
		Branch            string `json:"branch"`
		ExpectedHead      string `json:"expected_head"`
		FixCommitSHA      string `json:"fix_commit_sha"`
		PlanHash          string `json:"plan_hash"`
		Status            string `json:"status"`
		ApplyCommand      string `json:"apply_command"`
		TrackingURL       string `json:"tracking_url"`
		PublishComparison bool   `json:"publish_comparison"`
		PublicationStatus string `json:"publication_status"`
	}
	execCLI := func(extra ...string) ([]byte, error) {
		return run(checkout, gitConfig, path, append([]string{"preview", "submit-fix", failedURL}, extra...)...)
	}
	decode := func(raw []byte, err error) receipt {
		t.Helper()
		var out receipt
		if err != nil || json.Unmarshal(raw, &out) != nil {
			var exited *exec.ExitError
			if errors.As(err, &exited) {
				t.Fatalf("submit CLI: %v: %s", err, exited.Stderr)
			}
			t.Fatalf("submit CLI: %v: %s", err, raw)
		}
		return out
	}
	readHead := func() string {
		return previewRepairGit(t.Context(), t, checkout, "--git-dir="+remote, "rev-parse", "refs/heads/preview-fix")
	}
	review := func(head string) receipt {
		t.Helper()
		var flags []string
		if publish {
			flags = append(flags, "--publish-comparison")
		}
		out := decode(execCLI(flags...))
		if out.Status != "review_required" || out.Repository != "octo/shop" || out.Branch != "preview-fix" ||
			out.ExpectedHead != head || out.FixCommitSHA != fix || len(out.PlanHash) != 64 ||
			!strings.Contains(out.ApplyCommand, " --apply "+out.PlanHash) || readHead() != head ||
			out.PublishComparison != publish || strings.Contains(out.ApplyCommand, "--publish-comparison") != publish {
			t.Fatalf("incorrect read-only submission review: %+v", out)
		}
		return out
	}
	apply := func(plan receipt) ([]byte, error) {
		flags := []string{"--fix-commit", plan.FixCommitSHA, "--expected-head", plan.ExpectedHead, "--apply", plan.PlanHash}
		if plan.PublishComparison {
			flags = append(flags, "--publish-comparison")
		}
		return execCLI(flags...)
	}
	writeMode := func(value string) {
		t.Helper()
		if err := os.WriteFile(mode, []byte(value), 0600); err != nil {
			t.Fatal(err)
		}
	}

	first := review(original)
	if publish {
		modified := first
		modified.PublishComparison = false
		raw, err := apply(modified)
		var exited *exec.ExitError
		if !errors.As(err, &exited) || !strings.Contains(string(exited.Stderr), "approved plan does not match") || readHead() != original {
			t.Fatalf("the approval must bind the publication option: %s (%v)", raw, err)
		}
	}
	if _, err := os.Stat(pushes); !os.IsNotExist(err) {
		t.Fatalf("read-only review ran a Git push: %v", err)
	}
	writeMode("move")
	raw, err := apply(first)
	var exited *exec.ExitError
	if !errors.As(err, &exited) || !strings.Contains(string(exited.Stderr), intervening) ||
		!strings.Contains(string(exited.Stderr), "PR head changed") || readHead() != intervening {
		t.Fatalf("the push should have refused a changed PR head: %s (%v)", raw, err)
	}
	t.Logf("The reviewed push preserved GitHub's newer head %s even though the candidate included it", intervening)

	approved := review(intervening)
	writeMode("interrupt")
	raw, err = apply(approved)
	var interrupted receipt
	if !errors.As(err, &exited) || exited.ExitCode() != 130 || json.Unmarshal(raw, &interrupted) != nil ||
		interrupted.Status != "push_pending" || interrupted.ApplyCommand != approved.ApplyCommand || readHead() != fix {
		t.Fatalf("the interrupted push did not save the reviewed recovery command: %s (%v)", raw, err)
	}
	writeMode("")
	recovered := decode(apply(approved))
	if recovered.Status != "tracking" || recovered.TrackingURL == "" || recovered.FixCommitSHA != fix {
		t.Fatalf("could not recover tracking after the accepted push: %+v", recovered)
	}
	if publish && recovered.PublicationStatus != "waiting_for_verification" || !publish && recovered.PublicationStatus != "" {
		t.Fatalf("incorrect publication receipt: %+v", recovered)
	}
	again := decode(apply(approved))
	if again.TrackingURL != recovered.TrackingURL {
		t.Fatalf("reapplying changed the tracking link: %q", again.TrackingURL)
	}
	attempts, err := os.ReadFile(pushes)
	if err != nil || string(attempts) != "push\npush\n" {
		t.Fatalf("recovery attempted another push: %q (%v)", attempts, err)
	}
	t.Logf("Recovered tracking for accepted push %s without pushing again", fix)
	return recovered.TrackingURL
}

func previewSubmissionFixtureGit(t *testing.T, remote, intervening string) (bin, mode, pushes string) {
	t.Helper()
	return previewSubmissionFixtureGitForRepo(t, "octo/shop", remote, intervening)
}

func previewSubmissionFixtureGitForRepo(t *testing.T, repository, remote, intervening string) (bin, mode, pushes string) {
	t.Helper()
	bin = t.TempDir()
	mode, pushes = filepath.Join(bin, "mode"), filepath.Join(bin, "pushes")
	git, err := exec.LookPath("git")
	if err != nil {
		t.Fatal(err)
	}
	quote := safetext.ShellSingleQuote
	write := func(name, script string) {
		t.Helper()
		if err := os.WriteFile(filepath.Join(bin, name), []byte(script), 0700); err != nil {
			t.Fatal(err)
		}
	}
	write("gh", `#!/bin/sh
if [ "$*" != `+quote("api --hostname github.com --method GET repos/"+repository+"/pulls/42")+` ]; then
  exit 1
fi
printf '%s\n' `+quote(strings.ReplaceAll(`{"number":42,"state":"open","head":{"ref":"preview-fix","repo":{"id":88,"full_name":"octo/shop","default_branch":"main"}},"base":{"ref":"main","repo":{"id":88,"full_name":"octo/shop","default_branch":"main"}}}`, "octo/shop", repository))+`
`)
	write("git", `#!/bin/bash
git=`+quote(git)+`
remote=`+quote(remote)+`
mode_file=`+quote(mode)+`
pushes=`+quote(pushes)+`
intervening=`+quote(intervening)+`
repository_url=`+quote("https://github.com/"+repository+".git")+`
mode=""
if [[ -f "$mode_file" ]]; then mode="$(<"$mode_file")"; fi
action=""
for arg in "$@"; do
  case "$arg" in
    --get-url) exec "$git" "$@" ;;
    ls-remote|push) action="$arg" ;;
  esac
done
[[ -n "$action" ]] || exec "$git" "$@"
args=()
rewrites=0
for arg in "$@"; do
  case "$arg" in
    remote.*.url="$repository_url"|remote.*.pushurl="$repository_url")
      args+=("${arg%%=*}=file://$remote")
      rewrites=$((rewrites+1)) ;;
    *) args+=("$arg") ;;
  esac
done
[[ "$rewrites" == 2 ]] || exit 128
if [[ "$action" == ls-remote ]]; then
  exec "$git" -c protocol.file.allow=always "${args[@]}"
fi
printf 'push\n' >>"$pushes"
if [[ "$mode" == move ]]; then
  "$git" --git-dir="$remote" update-ref refs/heads/preview-fix "$intervening" || exit 128
fi
"$git" -c protocol.file.allow=always "${args[@]}"
status=$?
if [[ "$status" == 0 && "$mode" == interrupt ]]; then
  kill -INT "$PPID"
  exec sleep 1
fi
exit "$status"
`)
	return bin, mode, pushes
}
