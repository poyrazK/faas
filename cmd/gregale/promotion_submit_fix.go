package main

import (
	"bytes"
	"context"
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"net/url"
	"os"
	"os/signal"
	"path/filepath"
	"strconv"
	"strings"
	"time"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/previewrepro"
	"github.com/onebox-faas/faas/pkg/safetext"
)

type productionFixSubmission struct {
	previewrepro.ProductionRepair
	BaseBranch       string `json:"base_branch"`
	BaseCommit       string `json:"base_commit"`
	Branch           string `json:"branch"`
	FixCommit        string `json:"fix_commit"`
	TestedSourceTree string `json:"tested_source_tree"`
	Status           string `json:"status"`
	DiffStat         string `json:"diff_stat,omitempty"`
	DiffCommand      string `json:"diff_command,omitempty"`
	PlanHash         string `json:"plan_hash"`
	ApplyCommand     string `json:"apply_command"`
	PRNumber         int    `json:"pr_number,omitempty"`
	PullRequestURL   string `json:"pull_request_url,omitempty"`
	TrackingCommand  string `json:"tracking_command,omitempty"`
	TrackingURL      string `json:"tracking_url,omitempty"`
	Reason           string `json:"reason,omitempty"`
}

func productionSubmitFixCommand(repair previewrepro.ProductionRepair, path string) string {
	selector := " --from-promotion " + repair.PromotionAttemptID
	if repair.IncidentID != "" {
		selector = " --from-incident " + repair.IncidentID
	}
	if repair.ComparisonID != "" {
		selector = " --from-comparison " + repair.ComparisonID
	}
	return "gregale release fix submit --app " + safetext.ShellSingleQuote(repair.App) +
		selector + " --path " + safetext.ShellSingleQuote(path)
}

func cmdPromotionSubmitFix(args []string) int {
	fs := newFlagSet("release submit-fix", flag.ContinueOnError)
	app := fs.String("app", "", "app slug (defaults to the linked app)")
	attempt := fs.String("from-promotion", "", "original production promotion attempt ID")
	incident := fs.String("from-incident", "", "original production regression incident ID")
	comparison := fs.String("from-comparison", "", "production replay comparison ID")
	status := fs.Bool("status", false, "recover the reviewed draft and its preview status")
	verify := fs.String("verify-preview", "", "verify the exact private preview deployment ID with the saved fixture")
	path := fs.String("path", "", "verified repair checkout")
	commit := fs.String("fix-commit", "HEAD", "full SHA of the committed fix or HEAD")
	base := fs.String("expected-base", "", "production branch head from the reviewed plan")
	apply := fs.String("apply", "", "apply the exact reviewed plan hash")
	hosted := fs.Bool("hosted", false, "use a saved hosted review or publish its draft")
	recover := fs.String("recover", "", "resume an approved hosted draft")
	remoteBranch := fs.String("remote-branch", "", "submit a verified fix already pushed to this branch for hosted review")
	patchRun := fs.String("patch-run", "", "prepare draft review from a verified hosted patch")
	if err := fs.Parse(args); err != nil || rejectUnexpectedFlagArgs(fs) {
		return 1
	}
	set := flagSetWasSet(fs)
	if set["patch-run"] {
		if !api.ValidDeploymentAttemptID(*patchRun) || !api.ValidDeploymentAttemptID(*attempt) ||
			set["remote-branch"] != set["fix-commit"] ||
			(set["remote-branch"] && (!api.ValidGitHubPushBranch(*remoteBranch) || !api.ValidSourceConfigurationCommit(*commit))) ||
			set["from-incident"] || set["from-comparison"] || set["verify-preview"] || set["status"] ||
			set["expected-base"] || set["path"] || set["apply"] || set["recover"] {
			return printErr("Invalid hosted repair review", errors.New("pass --from-promotion and --patch-run, plus both --remote-branch and --fix-commit if already pushed"))
		}
		fix := ""
		if set["fix-commit"] {
			fix = *commit
		}
		return cmdHostedProductionFix(*app, *attempt, "", fix, *remoteBranch, "", "", *patchRun)
	}
	if *hosted || set["remote-branch"] || set["recover"] {
		if !api.ValidDeploymentAttemptID(*attempt) || set["from-incident"] || set["from-comparison"] || set["verify-preview"] ||
			set["status"] || set["expected-base"] || (*remoteBranch == "" && (set["path"] || set["fix-commit"])) ||
			(set["remote-branch"] && (!api.ValidGitHubPushBranch(*remoteBranch) || *path == "" || set["apply"] || set["recover"])) ||
			(set["apply"] && !validGitOpsPlanCommitHash(*apply)) || (set["recover"] && (set["apply"] || !validGitOpsPlanCommitHash(*recover))) {
			return printErr("Invalid hosted repair submission", errors.New("use --from-promotion with --hosted to read or apply a saved review, or pass --remote-branch and --path to save a verified pushed fix"))
		}
		return cmdHostedProductionFix(*app, *attempt, *path, *commit, *remoteBranch, *apply, *recover, "")
	}
	if *status || set["verify-preview"] {
		if *status && !set["verify-preview"] && set["from-promotion"] && api.ValidDeploymentAttemptID(*attempt) &&
			!set["from-comparison"] && !set["from-incident"] && !set["path"] && !set["fix-commit"] && !set["expected-base"] && !set["apply"] {
			return cmdPromotionRepairDraft(*app, *attempt)
		}
		if !api.ValidProductionReplayComparisonID(*comparison) || set["from-promotion"] || set["from-incident"] ||
			set["path"] || set["fix-commit"] || set["expected-base"] || set["apply"] ||
			(*status && set["verify-preview"]) || (set["verify-preview"] && !api.ValidDeploymentResponseCheckID(*verify)) {
			return printErr("Invalid draft lookup", errors.New("pass --from-promotion ID with --status or --from-comparison ID with --status or --verify-preview DEPLOYMENT_ID"))
		}
		return cmdProductionReplayDraft(*app, *comparison, *verify)
	}
	_, validIncident := api.RegressionIncidentKey(*incident)
	selectors := 0
	for _, name := range []string{"from-incident", "from-promotion", "from-comparison"} {
		if set[name] {
			selectors++
		}
	}
	if *path == "" || selectors != 1 ||
		(set["from-incident"] && !validIncident) || (set["from-promotion"] && !api.ValidDeploymentAttemptID(*attempt)) ||
		(set["from-comparison"] && !api.ValidProductionReplayComparisonID(*comparison)) ||
		(*commit != "HEAD" && !api.ValidSourceConfigurationCommit(*commit)) || (*apply == "") != (*base == "") ||
		(*apply != "" && (!validGitOpsPlanCommitHash(*apply) || !api.ValidSourceConfigurationCommit(*base) || *commit == "HEAD")) {
		return printErr("Invalid production fix submission", errors.New("pass one --from-incident, --from-promotion, or --from-comparison ID and the verified --path. Use the emitted command to apply"))
	}
	client, err := authedClient()
	if err != nil {
		return printErr("Not logged in", err)
	}
	ctx, stop := signal.NotifyContext(context.Background(), testTerminationSignals()...)
	defer stop()
	ctx, cancel := context.WithTimeout(ctx, 5*time.Minute)
	defer cancel()
	result, err := submitProductionFix(ctx, client, *app, *attempt, *incident, *comparison, *path, *commit, *base, *apply)
	if err != nil && result.Status == "" {
		return printErr("Could not submit the production fix", err)
	}
	if err != nil {
		result.Reason = redactErrorText(err.Error())
	}
	if jsonOutput {
		if code := jsonOut(writeJSON(result)); code != 0 {
			return code
		}
	} else if err != nil && (result.PullRequestURL == "" || result.Status == "registration_pending") {
		if result.PullRequestURL != "" {
			_, _ = fmt.Fprintf(osStdout, "Draft pull request %s\n", result.PullRequestURL)
		}
		_, _ = fmt.Fprintf(osStderr, "%s\nRetry the reviewed submission\n  %s\n", result.Reason, result.ApplyCommand)
		if result.TrackingCommand != "" {
			_, _ = fmt.Fprintf(osStderr, "Check the draft status\n  %s\n", result.TrackingCommand)
		}
	} else if result.TrackingCommand != "" {
		_, _ = fmt.Fprintf(osStdout, "Draft pull request %s\nRecover its status or exact preview\n  %s\n", result.PullRequestURL, result.TrackingCommand)
		if result.TrackingURL != "" {
			_, _ = fmt.Fprintf(osStdout, "Hosted MCP tracking link %s\n", result.TrackingURL)
		}
		if err != nil {
			_, _ = fmt.Fprintln(osStderr, result.Reason)
		}
	} else if result.TrackingURL != "" {
		_, _ = fmt.Fprintf(osStdout, "Draft pull request %s\nHosted MCP tracking link %s\n", result.PullRequestURL, result.TrackingURL)
		if err != nil {
			_, _ = fmt.Fprintln(osStderr, result.Reason)
		}
	} else {
		_, _ = fmt.Fprintf(osStdout, "Review draft pull request for %s\nBase %s at %s\nHead %s at %s\nTested Git tree %s\n%s\nReview the committed diff\n  %s\nApply the reviewed plan\n  %s\n",
			result.Repository, result.BaseBranch, result.BaseCommit, result.Branch, result.FixCommit,
			result.TestedSourceTree, result.DiffStat, result.DiffCommand, result.ApplyCommand)
	}
	if err != nil {
		return 1
	}
	return 0
}

func submitProductionFix(ctx context.Context, client *api.Client, app, attempt, incident, comparison, path, commit, base, approval string) (productionFixSubmission, error) {
	var repair previewrepro.ProductionRepair
	var err error
	if comparison != "" {
		repair, _, err = resolveReplayComparisonRepair(ctx, client, app, comparison, false)
	} else {
		repair, err = resolveProductionRepair(ctx, client, app, attempt, incident)
	}
	if err != nil {
		return productionFixSubmission{}, err
	}
	if !api.ValidPreviewReviewPath(repair.Path) {
		return productionFixSubmission{}, errors.New("the production check path cannot be verified on a private preview")
	}
	baseline := productionRepairBaseline(repair)
	checkout, err := openProductionRepairCheckout(ctx, "", path, repair, &baseline, false, true)
	if err != nil {
		return productionFixSubmission{}, err
	}
	root := checkout.CheckoutPath
	lock, err := lockDeploySession(filepath.Join(root, ".git", productionRepairFilename))
	if err != nil {
		return productionFixSubmission{}, err
	}
	defer func() { _ = lock.Close() }()
	pass, fixedCommit, err := verifiedProductionFixCommit(ctx, repair, root, commit)
	if err != nil {
		return productionFixSubmission{}, err
	}
	binding, err := client.GetGitHubConnection(ctx, repair.App)
	if err != nil {
		return productionFixSubmission{}, err
	}
	source := repair.PromotionAttemptID
	if repair.IncidentID != "" {
		source = strings.ToLower(repair.IncidentID)
	}
	branch := "gregale-repair/" + source + "-" + fixedCommit
	if repair.ComparisonID != "" {
		branch = api.ProductionReplayDraftBranch(repair.ComparisonID, fixedCommit)
	}
	baseRef := "refs/heads/" + binding.ProductionBranch
	if !strings.EqualFold(binding.RepoFullName, repair.Repository) || binding.ProductionBranch == "" ||
		binding.ProductionBranch == branch || binding.DeployBranches[branch] != "" ||
		previewCheckoutGitCommand(ctx, root, "check-ref-format", baseRef).Run() != nil {
		return productionFixSubmission{}, errors.New("the app must be bound to the failed release repository and a separate production branch")
	}
	remote := previewFixRemote{root: root, url: "https://github.com/" + repair.Repository + ".git", name: "gregale-" + rand.Text()}
	if err := remote.validate(ctx); err != nil {
		return productionFixSubmission{}, err
	}
	current, err := remote.head(ctx, baseRef)
	if err != nil {
		return productionFixSubmission{}, fmt.Errorf("read the bound production branch: %w", err)
	}
	if base == "" {
		base = current
	}
	receipt := productionFixSubmission{ProductionRepair: repair, BaseBranch: binding.ProductionBranch, BaseCommit: base,
		Branch: branch, FixCommit: fixedCommit, TestedSourceTree: pass.Tree}
	receipt.PlanHash = productionFixPlanHash(client.BaseURL(), receipt)
	if approval != "" && approval != receipt.PlanHash {
		return productionFixSubmission{}, errors.New("the reviewed production fix changed. Review submit-fix again")
	}
	receipt.ApplyCommand = configuredPreviewRepairCommand(productionSubmitFixCommand(repair, root) +
		" --fix-commit " + fixedCommit + " --expected-base " + base + " --apply " + receipt.PlanHash)
	if jsonOutput {
		receipt.ApplyCommand += " --json"
	}
	if approval != "" {
		if repair.ComparisonID != "" {
			receipt.TrackingCommand = configuredPreviewRepairCommand(productionReplayDraftCommand(repair.App, repair.ComparisonID) + " --status")
		} else if repair.PromotionAttemptID != "" {
			receipt.TrackingCommand = configuredPreviewRepairCommand("gregale release fix submit --app " + repair.App +
				" --from-promotion " + repair.PromotionAttemptID + " --status")
		}
		// Reconcile writes before requiring the reviewed base to be current.
		// An already created PR must never be duplicated by resuming.
		found, err := findProductionFixPR(ctx, root, receipt)
		if err != nil {
			return productionFixSubmission{}, err
		}
		if found != nil {
			if err := prepareProductionComparisonDraft(ctx, client, receipt); err != nil {
				receipt.Status = "submission_pending"
				return receipt, err
			}
			return finishProductionFix(ctx, client, receipt, found)
		}
	}
	if current != base || fixedCommit == base || !previewFixAncestor(ctx, root, base, fixedCommit) ||
		!previewFixAncestor(ctx, root, base, pass.Head) {
		return productionFixSubmission{}, errors.New("the fix must be based on the current production branch. Update the repair checkout and rerun --check-fix")
	}
	diff, err := previewCheckoutGitCommand(ctx, root, "diff", "--stat", "--no-ext-diff", base, fixedCommit, "--").Output()
	if err != nil || strings.TrimSpace(string(diff)) == "" {
		return productionFixSubmission{}, errors.New("the reviewed commit must contain a diff against the production branch")
	}
	receipt.DiffStat = strings.TrimSpace(string(diff))
	receipt.DiffCommand = "git -C " + safetext.ShellSingleQuote(root) + " diff --no-ext-diff " + base + " " + fixedCommit + " --"
	if approval == "" {
		receipt.Status = "review_required"
		return receipt, nil
	}
	return applyProductionFix(ctx, client, receipt, remote, baseRef)
}

func verifiedProductionFixCommit(ctx context.Context, repair previewrepro.ProductionRepair, root, commit string) (productionRepairPass, string, error) {
	var pass productionRepairPass
	passPath := filepath.Join(root, ".git", productionRepairPassFilename)
	info, err := os.Lstat(passPath)
	if err != nil || !info.Mode().IsRegular() || info.Size() > 16<<10 {
		return pass, "", errors.New("run release repair --check-fix successfully before submitting the fix")
	}
	raw, err := os.ReadFile(passPath)
	if err != nil {
		return pass, "", err
	}
	if err := json.Unmarshal(raw, &pass); err != nil || pass.Repair != repair ||
		!api.ValidSourceConfigurationCommit(pass.Tree) || !api.ValidSourceConfigurationCommit(pass.Head) {
		return pass, "", errors.New("the local verification does not belong to this production repair")
	}
	fixedCommit, err := productionRepairHead(ctx, root, commit)
	if err != nil || fixedCommit == repair.CommitSHA ||
		!previewFixAncestor(ctx, root, repair.CommitSHA, fixedCommit) {
		return pass, "", errors.New("commit the verified fix in the production repair checkout")
	}
	tree, err := previewCheckoutGitCommand(ctx, root, "rev-parse", "--verify", fixedCommit+"^{tree}").Output()
	if err != nil || strings.TrimSpace(string(tree)) != pass.Tree {
		return pass, "", errors.New("the committed tree differs from the local verification. Rerun --check-fix")
	}
	return pass, fixedCommit, nil
}

func productionFixPlanHash(apiBase string, r productionFixSubmission) string {
	fields := []string{"production-fix-v1", apiBase, r.AppID, r.App, r.PromotionAttemptID, r.DeploymentID, r.CommitSHA,
		strings.ToLower(r.Repository), r.BaseBranch, r.BaseCommit, r.Branch, r.FixCommit, r.TestedSourceTree}
	if r.IncidentID != "" {
		fields = append(fields, strings.ToLower(r.IncidentID))
	}
	if r.ComparisonID != "" {
		fields = append(fields, r.ComparisonID, r.FixtureSHA256)
	}
	sum := sha256.Sum256([]byte(strings.Join(fields, "\x00")))
	return hex.EncodeToString(sum[:])
}

func applyProductionFix(ctx context.Context, client *api.Client, r productionFixSubmission, remote previewFixRemote, baseRef string) (productionFixSubmission, error) {
	r.Status = "submission_pending"
	ref := "refs/heads/" + r.Branch
	head, err := productionFixBranchHead(ctx, remote, ref)
	if err != nil {
		return r, err
	}
	if head == "" {
		if err := remote.push(ctx, ref, "", r.FixCommit); err != nil {
			if found, readErr := productionFixBranchHead(ctx, remote, ref); readErr != nil || found != r.FixCommit {
				return r, err
			}
		}
	} else if head != r.FixCommit {
		return r, errors.New("the repair branch already points at a different commit")
	}
	head, err = remote.head(ctx, baseRef)
	if err != nil {
		return r, err
	}
	if head != r.BaseCommit {
		return productionFixSubmission{}, errors.New("the production branch advanced. Update the fix and rerun --check-fix before submitting")
	}
	if err := prepareProductionComparisonDraft(ctx, client, r); err != nil {
		return r, err
	}
	pr := productionFixPullRequest{}
	input, err := json.Marshal(map[string]any{
		"title": "Repair production failure in " + r.App, "body": productionFixPRBody(r),
		"head": r.Branch, "base": r.BaseBranch, "draft": true,
	})
	if err != nil {
		return r, err
	}
	if err := previewFixGitHubRequest(ctx, remote.root, "POST", "repos/"+r.Repository+"/pulls", bytes.NewReader(input), &pr); err != nil {
		// GitHub may have created the pull request before the connection ended.
		found, lookupErr := findProductionFixPR(ctx, remote.root, r)
		if lookupErr == nil && found != nil {
			return finishProductionFix(ctx, client, r, found)
		}
		return r, errors.New("GitHub did not confirm the draft pull request. Retry the reviewed command to reconcile it")
	}
	if !pr.matches(r) {
		return r, errors.New("GitHub returned a different pull request or branch head. Reopen the reviewed submission")
	}
	return finishProductionFix(ctx, client, r, &pr)
}

func productionFixBranchHead(ctx context.Context, remote previewFixRemote, ref string) (string, error) {
	raw, err := remote.command(ctx, "ls-remote", "--refs", "--", remote.name, ref).Output()
	if err != nil {
		return "", errors.New("could not read the reviewed repair branch")
	}
	if len(bytes.TrimSpace(raw)) == 0 {
		return "", nil
	}
	head, name, _ := strings.Cut(strings.TrimSpace(string(raw)), "\t")
	if !api.ValidSourceConfigurationCommit(head) || name != ref {
		return "", errors.New("the Git repair branch differs from the reviewed branch")
	}
	return head, nil
}

type productionFixPullRequest struct {
	previewFixPullRequest
	Draft bool   `json:"draft"`
	Body  string `json:"body"`
	Head  struct {
		previewFixPullRequestRef
		SHA string `json:"sha"`
	} `json:"head"`
	Base struct {
		previewFixPullRequestRef
		SHA string `json:"sha"`
	} `json:"base"`
}

func productionFixPRBody(r productionFixSubmission) string {
	if r.ComparisonID != "" {
		return api.ProductionReplayDraftBody(r.ComparisonID, r.TestedSourceTree)
	}
	if r.IncidentID != "" {
		return "Repairs production regression incident `" + strings.ToLower(r.IncidentID) + "`.\n\nLocally verified Git tree `" + r.TestedSourceTree + "`."
	}
	return "Repairs promotion attempt `" + r.PromotionAttemptID + "`.\n\nLocally verified Git tree `" + r.TestedSourceTree + "`."
}

func (pr productionFixPullRequest) matches(r productionFixSubmission) bool {
	return pr.Number > 0 && pr.State == "open" && pr.Draft && pr.Head.Ref == r.Branch && pr.Head.SHA == r.FixCommit &&
		pr.Base.Ref == r.BaseBranch && pr.Head.Repo.ID > 0 && pr.Head.Repo.ID == pr.Base.Repo.ID &&
		strings.EqualFold(pr.Head.Repo.FullName, r.Repository) && strings.EqualFold(pr.Base.Repo.FullName, r.Repository) &&
		pr.Body == productionFixPRBody(r)
}

func findProductionFixPR(ctx context.Context, root string, r productionFixSubmission) (*productionFixPullRequest, error) {
	owner, _, _ := strings.Cut(r.Repository, "/")
	query := url.Values{"head": {owner + ":" + r.Branch}, "state": {"all"}, "per_page": {"2"}}
	var prs []productionFixPullRequest
	if err := readPreviewFixGitHub(ctx, root, "repos/"+r.Repository+"/pulls?"+query.Encode(), &prs); err != nil {
		return nil, errors.New("could not reconcile the repair branch on GitHub. Check GitHub CLI access and retry")
	}
	if len(prs) == 0 {
		return nil, nil
	}
	if len(prs) != 1 || !prs[0].matches(r) {
		return nil, errors.New("this repair branch already has a pull request outside the reviewed draft")
	}
	return &prs[0], nil
}

func finishProductionFix(ctx context.Context, client *api.Client, r productionFixSubmission, pr *productionFixPullRequest) (productionFixSubmission, error) {
	r.PRNumber = pr.Number
	r.PullRequestURL = "https://github.com/" + r.Repository + "/pull/" + strconv.Itoa(pr.Number)
	if r.ComparisonID == "" {
		r.TrackingURL = (previewrepro.ProductionFixTarget{App: r.App, PromotionAttemptID: r.PromotionAttemptID, IncidentID: r.IncidentID,
			PRNumber: pr.Number, CommitSHA: r.FixCommit}).TrackingURL(client.BaseURL())
		if r.TrackingURL == "" {
			return r, errors.New("could not address the draft pull request preview")
		}
	}
	if pr.Base.SHA != r.BaseCommit {
		r.Status = "base_changed"
		return r, errors.New("the draft exists and its base advanced. Update the repair and rerun --check-fix before submitting another revision")
	}
	if r.IncidentID != "" || r.PromotionAttemptID != "" && r.ComparisonID == "" {
		input := api.RegressionRepairRegistration{PRNumber: pr.Number, FixCommit: r.FixCommit,
			BaseCommit: r.BaseCommit, TestedSourceTree: r.TestedSourceTree}
		var registered api.RegressionIncidentRepair
		var err error
		if r.IncidentID != "" {
			registered, err = client.RegisterRegressionIncidentRepair(ctx, r.App, r.IncidentID, input)
		} else {
			registered, err = client.RegisterPromotionRepairDraft(ctx, r.App, r.PromotionAttemptID, input)
		}
		if err != nil {
			r.Status = "registration_pending"
			if r.IncidentID != "" {
				return r, fmt.Errorf("the draft exists. Retry to attach it to the incident: %w", err)
			}
			return r, fmt.Errorf("the draft exists. Retry to attach it to the original promotion: %w", err)
		}
		if registered.RegressionRepairRegistration != input || !strings.EqualFold(registered.Repository, r.Repository) {
			r.Status = "registration_pending"
			return r, errors.New("the draft exists. Gregale returned a different repair receipt")
		}
	}
	r.Status = "tracking"
	return r, nil
}
