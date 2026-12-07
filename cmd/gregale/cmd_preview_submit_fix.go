package main

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"os/exec"
	"os/signal"
	"path/filepath"
	"strings"
	"time"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/previewrepro"
	"github.com/onebox-faas/faas/pkg/safetext"
)

type previewFixSubmission struct {
	previewrepro.FixSubmissionTarget
	Branch               string `json:"branch"`
	ExpectedHead         string `json:"expected_head"`
	FixCommitSHA         string `json:"fix_commit_sha"`
	PlanHash             string `json:"plan_hash"`
	ApplyCommand         string `json:"apply_command"`
	Status               string `json:"status"`
	DiffStat             string `json:"diff_stat,omitempty"`
	DiffCommand          string `json:"diff_command,omitempty"`
	TrackingURL          string `json:"tracking_url,omitempty"`
	PublishComparison    bool   `json:"publish_comparison"`
	PublicationStatus    string `json:"publication_status,omitempty"`
	FailedBrowserCheckID string `json:"failed_browser_check_id,omitempty"`
	TestedSourceTree     string `json:"tested_source_tree,omitempty"`
}

type previewFixPullRequest struct {
	Number int                      `json:"number"`
	State  string                   `json:"state"`
	Head   previewFixPullRequestRef `json:"head"`
	Base   previewFixPullRequestRef `json:"base"`
}

type previewFixPullRequestRef struct {
	Ref  string `json:"ref"`
	Repo struct {
		ID            int64  `json:"id"`
		FullName      string `json:"full_name"`
		DefaultBranch string `json:"default_branch"`
	} `json:"repo"`
}

func cmdPreviewSubmitFix(args []string) int {
	fs := newFlagSet("preview submit-fix", flag.ContinueOnError)
	path := fs.String("path", ".", "repair checkout")
	commit := fs.String("fix-commit", "HEAD", "full SHA of the committed fix or HEAD")
	expected := fs.String("expected-head", "", "PR head from the reviewed plan")
	publish := fs.Bool("publish-comparison", false, "publish the verified comparison to the existing GitHub preview check")
	apply := fs.String("apply", "", "apply the exact reviewed plan hash")
	browserCheck := fs.String("browser-check", "", "exact failed browser check for a locally tested repair")
	if err := parseInterspersed(fs, args); err != nil {
		return 1
	}
	if fs.NArg() != 1 || (*commit != "HEAD" && !api.ValidSourceConfigurationCommit(*commit)) ||
		(*apply == "") != (*expected == "") ||
		(*apply != "" && (!validGitOpsPlanCommitHash(*apply) || !api.ValidSourceConfigurationCommit(*expected) || *commit == "HEAD")) {
		return printErr("Invalid fix submission", errors.New("supply the failed release link. To apply, use all the flags in the plan's apply command"))
	}
	if *browserCheck != "" && *publish {
		return printErr("Invalid browser submission", errors.New("browser submissions return a tracking link. Use --publish-comparison for HTTP or build repairs"))
	}
	client, err := authedClient()
	if err != nil {
		return printErr("Not logged in", err)
	}
	ctx, stop := signal.NotifyContext(context.Background(), testTerminationSignals()...)
	defer stop()
	ctx, cancel := context.WithTimeout(ctx, 5*time.Minute)
	defer cancel()
	var receipt previewFixSubmission
	if *browserCheck != "" {
		receipt, err = submitBrowserRepair(ctx, client, fs.Arg(0), *path, *browserCheck, *commit, *expected, *apply)
	} else {
		receipt, err = submitPreviewFix(ctx, client, fs.Arg(0), *path, *commit, *expected, *apply, *publish)
	}
	if err != nil {
		if receipt.Status == "push_pending" || receipt.Status == "tracking_pending" {
			return printPreviewFixSubmissionRecovery(receipt, err)
		}
		return printErr("Could not submit the preview fix", err)
	}
	if jsonOutput {
		return jsonOut(writeJSON(receipt))
	}
	if receipt.TrackingURL != "" {
		_, _ = fmt.Fprintf(osStdout, "Tracking fix %s on %s#%d\n%s\n", receipt.FixCommitSHA, receipt.Repository, receipt.PRNumber, receipt.TrackingURL)
		if receipt.PublicationStatus != "" {
			_, _ = fmt.Fprintf(osStdout, "GitHub publication  %s\n", receipt.PublicationStatus)
		}
		return 0
	}
	_, _ = fmt.Fprintf(osStdout, "Review fix for %s#%d\nPreview workload  %s\nBranch            %s\nHead              %s\nFix               %s\n",
		receipt.Repository, receipt.PRNumber, receipt.Preview, receipt.Branch, receipt.ExpectedHead, receipt.FixCommitSHA)
	if receipt.DiffStat != "" {
		_, _ = fmt.Fprintln(osStdout, receipt.DiffStat)
	}
	if receipt.TestedSourceTree != "" {
		_, _ = fmt.Fprintf(osStdout, "Browser check     %s\nTested source     %s\n", receipt.FailedBrowserCheckID, receipt.TestedSourceTree)
		_, _ = fmt.Fprintf(osStdout, "Review the committed diff\n  %s\n", receipt.DiffCommand)
	}
	if receipt.PublishComparison {
		_, _ = fmt.Fprintln(osStdout, "Publish verification to PR  Yes. Gregale will update the existing GitHub preview check after verification.")
	}
	_, _ = fmt.Fprintf(osStdout, "Apply the reviewed plan\n  %s\n", receipt.ApplyCommand)
	return 0
}

func submitPreviewFix(ctx context.Context, client *api.Client, link, path, commit, expected, approval string, publish bool) (previewFixSubmission, error) {
	slug, failedID, err := previewrepro.ParseDeploymentReviewLink(link, client.BaseURL())
	if err != nil {
		return previewFixSubmission{}, err
	}
	preview, err := client.GetPreview(ctx, slug)
	if err != nil {
		return previewFixSubmission{}, err
	}
	if preview.App.Slug != slug {
		return previewFixSubmission{}, errors.New("the response did not match the requested preview")
	}
	target, err := previewrepro.ResolveFixSubmission(ctx, client, preview.App, failedID)
	if err != nil {
		return previewFixSubmission{}, err
	}
	return submitResolvedPreviewFix(ctx, client, target, path, commit, expected, approval, publish, nil)
}

func submitResolvedPreviewFix(ctx context.Context, client *api.Client, target previewrepro.FixSubmissionTarget,
	path, commit, expected, approval string, publish bool, browser *browserFixSubmission) (previewFixSubmission, error) {
	root, err := gitRootFromCwd(path)
	if err != nil {
		return previewFixSubmission{}, fmt.Errorf("select the repair checkout with --path: %w", err)
	}
	root, err = filepath.EvalSymlinks(root)
	if err != nil {
		return previewFixSubmission{}, err
	}
	if _, err := devLocalPreviewOrigin(root, target.Repository); err != nil {
		return previewFixSubmission{}, err
	}
	if commit == "HEAD" {
		head, err := previewCheckoutGitCommand(ctx, root, "rev-parse", "--verify", "HEAD^{commit}").Output()
		if err != nil {
			return previewFixSubmission{}, errors.New("could not read the committed fix at HEAD")
		}
		commit = strings.TrimSpace(string(head))
	}
	if !api.ValidSourceConfigurationCommit(commit) || commit == target.FailedCommitSHA {
		return previewFixSubmission{}, errors.New("commit the fix before submitting it")
	}
	objectType, err := previewCheckoutGitCommand(ctx, root, "cat-file", "-t", commit).Output()
	if err != nil || strings.TrimSpace(string(objectType)) != "commit" {
		return previewFixSubmission{}, fmt.Errorf("fix commit %s is missing from the repair checkout", commit)
	}
	browserTrackingURL := ""
	if browser != nil {
		if err := browser.validateCommit(ctx, root, commit); err != nil {
			return previewFixSubmission{}, err
		}
		// The local replay used the recorded PR head. Moving the reviewed base
		// would change the source set that the browser test proved.
		if expected != "" && expected != target.FailedCommitSHA {
			return previewFixSubmission{}, errors.New("browser submissions must use the PR head from the recorded browser run")
		}
		expected = target.FailedCommitSHA
		browserTrackingURL = previewrepro.BrowserFixTrackingURL(client.BaseURL(), target.Preview, browser.workspace.Check, commit)
		if browserTrackingURL == "" {
			return previewFixSubmission{}, errors.New("could not address the browser fix tracking page")
		}
	}
	pr, err := readPreviewFixPullRequest(ctx, root, target)
	if err != nil {
		return previewFixSubmission{}, err
	}
	ref := "refs/heads/" + pr.Head.Ref
	if err := previewCheckoutGitCommand(ctx, root, "check-ref-format", ref).Run(); err != nil {
		return previewFixSubmission{}, errors.New("GitHub returned an invalid PR branch")
	}
	remote := previewFixRemote{root: root, url: "https://github.com/" + target.Repository + ".git", name: "gregale-" + rand.Text()}
	if err := remote.validate(ctx); err != nil {
		return previewFixSubmission{}, err
	}
	head, err := remote.head(ctx, ref)
	if err != nil {
		return previewFixSubmission{}, err
	}
	if expected == "" {
		expected = head
	}
	receipt := previewFixSubmission{FixSubmissionTarget: target, Branch: pr.Head.Ref,
		ExpectedHead: expected, FixCommitSHA: commit, Status: "review_required", PublishComparison: publish}
	submitCommand, checkoutPath := previewrepro.FixSubmissionCommand(target.ReviewURL, commit), root
	if browser != nil {
		receipt.FailedBrowserCheckID, receipt.TestedSourceTree = browser.pass.CheckID, browser.pass.SourceTree
		submitCommand = browserFixSubmissionCommand(target.Preview, browser.pass.CheckID, commit)
		checkoutPath = browser.workspacePath
	}
	receipt.PlanHash = previewFixPlanHash(client.BaseURL(), receipt, pr.Head.Repo.ID)
	receipt.ApplyCommand = configuredPreviewRepairCommand(submitCommand +
		" --path " + safetext.ShellSingleQuote(checkoutPath) + " --expected-head " + expected + " --apply " + receipt.PlanHash)
	if publish {
		receipt.ApplyCommand += " --publish-comparison"
	}
	if jsonOutput {
		receipt.ApplyCommand += " --json"
	}
	if approval != "" && approval != receipt.PlanHash {
		return receipt, errors.New("the approved plan does not match this submission. Run submit-fix again to review it")
	}
	pushed := head == commit || approval != "" && head != expected && previewFixAlreadyOnPR(ctx, root, target.Repository, commit, head)
	if head != expected && !pushed {
		return receipt, previewFixHeadMoved(expected, head, browser != nil)
	}
	if expected != commit {
		// The push lease compares the real remote ref with the reviewed SHA.
		// Prove the proposed commit preserves that exact history first.
		if !previewFixAncestor(ctx, root, expected, commit) {
			return receipt, fmt.Errorf("fix %s must contain the reviewed PR head %s in the local history", commit, expected)
		}
	}
	if approval == "" {
		stat, err := previewCheckoutGitCommand(ctx, root, "diff", "--stat", "--no-ext-diff", expected, commit, "--").Output()
		if err != nil {
			return receipt, errors.New("could not summarize the committed fix")
		}
		receipt.DiffStat = strings.TrimSpace(string(stat))
		if browser != nil {
			receipt.DiffCommand = "git -C " + safetext.ShellSingleQuote(root) + " diff --no-ext-diff " + expected + " " + commit + " --"
		}
		return receipt, nil
	}
	if !pushed {
		if err := remote.push(ctx, ref, expected, commit); err != nil {
			receipt.Status = "push_pending"
			if current, readErr := remote.head(ctx, ref); readErr == nil {
				switch {
				case current == commit || current != expected && previewFixAlreadyOnPR(ctx, root, target.Repository, commit, current):
					// GitHub accepted the update despite the client error.
				case current != expected:
					receipt.Status = "head_changed"
					return receipt, previewFixHeadMoved(expected, current, browser != nil)
				default:
					return receipt, err
				}
			} else {
				return receipt, err
			}
		}
	}
	receipt.Status = "tracking_pending"
	if browser != nil {
		receipt.TrackingURL = browserTrackingURL
		receipt.Status = "tracking"
		return receipt, nil
	}
	track, err := client.PutAppsSlugPreviewFixTracksPreviewIDCommit(ctx, api.PRPreviewParentSlug(target.Preview, target.PRNumber),
		target.Preview, target.FailedDeploymentID, commit,
		api.PreviewFixTrackingOptions{PublishComparison: publish})
	if err != nil {
		return receipt, err
	}
	if publish && track.PublicationStatus == "" {
		return receipt, errors.New("the server did not confirm automatic publication")
	}
	receipt.PublicationStatus = track.PublicationStatus
	receipt.TrackingURL = previewrepro.FixTrackingURL(client.BaseURL(), track)
	receipt.Status = "tracking"
	return receipt, nil
}

func readPreviewFixPullRequest(ctx context.Context, root string, target previewrepro.FixSubmissionTarget) (previewFixPullRequest, error) {
	var pr previewFixPullRequest
	endpoint := fmt.Sprintf("repos/%s/pulls/%d", target.Repository, target.PRNumber)
	if err := readPreviewFixGitHub(ctx, root, endpoint, &pr); err != nil {
		return pr, errors.New("could not read the PR. Sign in with the GitHub CLI and check repository access")
	}
	if pr.Number != target.PRNumber || pr.State != "open" || pr.Head.Repo.ID <= 0 || pr.Head.Repo.ID != pr.Base.Repo.ID ||
		!strings.EqualFold(pr.Head.Repo.FullName, target.Repository) || !strings.EqualFold(pr.Base.Repo.FullName, target.Repository) {
		return pr, errors.New("submit-fix requires an open PR whose head and base are in the recorded repository")
	}
	if pr.Head.Ref == "" || pr.Head.Ref == pr.Base.Ref || pr.Head.Repo.DefaultBranch == "" ||
		pr.Head.Ref == pr.Head.Repo.DefaultBranch {
		return pr, errors.New("submit-fix requires a PR branch distinct from the repository's default branch and PR base")
	}
	return pr, nil
}

// If the PR advanced after the exact fix was pushed, its immutable current
// head can still prove that the fix landed. This path only registers tracking.
func previewFixAlreadyOnPR(ctx context.Context, root, repository, fix, head string) bool {
	if previewFixAncestor(ctx, root, fix, head) {
		return true
	}
	var comparison struct {
		MergeBase struct {
			SHA string `json:"sha"`
		} `json:"merge_base_commit"`
	}
	endpoint := fmt.Sprintf("repos/%s/compare/%s...%s?per_page=1", repository, fix, head)
	return readPreviewFixGitHub(ctx, root, endpoint, &comparison) == nil && comparison.MergeBase.SHA == fix
}

func previewFixAncestor(ctx context.Context, root, ancestor, commit string) bool {
	return previewGitCommand(ctx, root, false, []string{"-c", "core.commitGraph=false"},
		"merge-base", "--is-ancestor", ancestor, commit).Run() == nil
}

func readPreviewFixGitHub(ctx context.Context, root, endpoint string, out any) error {
	return previewFixGitHubRequest(ctx, root, "GET", endpoint, nil, out)
}

func previewFixGitHubRequest(ctx context.Context, root, method, endpoint string, body io.Reader, out any) error {
	args := []string{"api", "--hostname", "github.com", "--method", method, endpoint}
	if body != nil {
		args = append(args, "--input", "-")
	}
	cmd := exec.CommandContext(ctx, "gh", args...)
	cmd.Dir = root
	cmd.Stdin = body
	cmd.WaitDelay = gitPipeWaitDelay
	cmd.Env = append(environWithout(cmd.Environ(), tokenEnvVar, legacyTokenEnvVar), "GH_PROMPT_DISABLED=1")
	raw, err := cmd.Output()
	if err != nil {
		return err
	}
	return json.Unmarshal(raw, out)
}

func previewFixPlanHash(apiBase string, receipt previewFixSubmission, repositoryID int64) string {
	fields := []string{"preview-fix-submission-v1", apiBase, strings.ToLower(receipt.Repository), fmt.Sprint(repositoryID),
		fmt.Sprint(receipt.PRNumber), receipt.FailedDeploymentID, receipt.FailedCommitSHA, receipt.Branch, receipt.ExpectedHead, receipt.FixCommitSHA}
	if receipt.PublishComparison {
		fields = append(fields, "publish-comparison")
	}
	if receipt.FailedBrowserCheckID != "" {
		fields = append(fields, "browser-fix", receipt.FailedBrowserCheckID, receipt.TestedSourceTree)
	}
	sum := sha256.Sum256([]byte(strings.Join(fields, "\x00")))
	return hex.EncodeToString(sum[:])
}

func previewFixHeadMoved(expected, actual string, browser bool) error {
	if browser {
		return fmt.Errorf("PR head changed from %s to %s. Reproduce the failed browser check for the new head before reviewing another submission", expected, actual)
	}
	return fmt.Errorf("PR head changed from %s to %s. Run submit-fix again to review the new head", expected, actual)
}

type previewFixRemote struct{ root, url, name string }

func (remote previewFixRemote) command(ctx context.Context, args ...string) *exec.Cmd {
	return previewGitCommand(ctx, remote.root, true, []string{
		"-c", "remote." + remote.name + ".url=" + remote.url,
		"-c", "remote." + remote.name + ".pushurl=" + remote.url,
	}, args...)
}

func (remote previewFixRemote) validate(ctx context.Context) error {
	// Git applies the same insteadOf rewrite to the two identical URLs.
	// The explicit pushurl suppresses pushInsteadOf for this remote.
	raw, err := remote.command(ctx, "ls-remote", "--get-url", "--", remote.name).Output()
	if err != nil || strings.TrimSpace(string(raw)) != remote.url {
		return fmt.Errorf("the Git HTTPS configuration must resolve to the recorded repository %s", remote.url)
	}
	return nil
}

func (remote previewFixRemote) head(ctx context.Context, ref string) (string, error) {
	raw, err := remote.command(ctx, "ls-remote", "--exit-code", "--refs", "--", remote.name, ref).Output()
	head, returnedRef, _ := strings.Cut(strings.TrimSpace(string(raw)), "\t")
	if err != nil || returnedRef != ref || !api.ValidSourceConfigurationCommit(head) {
		return "", errors.New("could not read the exact PR branch head using local Git credentials")
	}
	return head, nil
}

func (remote previewFixRemote) push(ctx context.Context, ref, expected, commit string) error {
	cmd := remote.command(ctx, "push", "--porcelain", "--no-follow-tags", "--recurse-submodules=no",
		"--force-with-lease="+ref+":"+expected, "--", remote.name, commit+":"+ref)
	if err := cmd.Run(); err != nil {
		if ctx.Err() != nil {
			return ctx.Err()
		}
		return errors.New("the reviewed push was not confirmed by Git. Check your Git credentials or GitHub branch rules, then retry the reviewed command")
	}
	return nil
}

func printPreviewFixSubmissionRecovery(receipt previewFixSubmission, err error) int {
	if jsonOutput {
		if code := jsonOut(writeJSON(receipt)); code != 0 {
			return code
		}
	} else {
		_, _ = fmt.Fprintf(osStderr, "Retry the reviewed submission\n  %s\n", receipt.ApplyCommand)
	}
	return printErr("Preview fix submission interrupted", err)
}
