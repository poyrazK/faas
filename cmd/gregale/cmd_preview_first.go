package main

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"os"
	"os/signal"
	"strings"

	"github.com/onebox-faas/faas/pkg/api"
)

func cmdPreviewFirst(args []string) int {
	fs := newFlagSet("preview first", flag.ContinueOnError)
	root := fs.String("source-root", "", "repository-relative app directory")
	path := fs.String("check-path", "", "application GET path to verify")
	start := fs.String("start-command", "", "start command to pin when the repository has none Gregale can trust")
	resume := fs.String("resume", "", "operation ID from a reviewed first preview")
	apply := fs.Bool("yes", false, "submit the reviewed preview, production stage, or activation")
	production := fs.Bool("stage-production", false, "review or resume the first zero-traffic production build from the verified repository preview")
	activate := fs.Bool("activate-production", false, "review or resume public activation of the exact staged production build")
	activationReview := fs.String("activation-review", "", "review token required when approving public activation")
	track := fs.Bool("track-production", false, "review or follow production branch tracking after verified activation")
	trackingReview := fs.String("tracking-review", "", "review token required when approving production branch tracking")
	followCommit := fs.String("follow-commit", "", "full SHA of a production push to inspect")
	followDeployment := fs.String("follow-deployment", "", "deployment ID to pin when following a production push")
	enable := fs.Bool("enable-previews", false, "enable automatic private previews for this pull request")
	enableRepo := fs.Bool("enable-repository-previews", false, "enable private previews on future pull requests into the reviewed base branch")
	if err := fs.Parse(args); err != nil {
		return 1
	}
	actions := 0
	for _, requested := range []bool{*apply, *enable, *enableRepo} {
		if requested {
			actions++
		}
	}
	if *track && (*resume == "" || *production || *activate || *enable || *enableRepo) ||
		(*trackingReview != "") != (*track && *apply) ||
		*followCommit != "" && (!*track || *apply) || *followDeployment != "" && *followCommit == "" ||
		*resume == "" && (actions != 0 || fs.NArg() != 1 || *production || *activate) ||
		*production && *activate || (*production || *activate) && (*enable || *enableRepo) ||
		(*activationReview != "") != (*activate && *apply) ||
		*resume != "" && (*root != "" || *path != "" || *start != "" || fs.NArg() != 0 || actions > 1) {
		return printErr("Invalid first preview arguments", errors.New("use one continuation mode with --resume OPERATION_ID. To approve production tracking, pass --track-production --yes --tracking-review TOKEN"))
	}
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt)
	defer stop()
	client, err := authedClient()
	if err != nil {
		return printErr("Not logged in", err)
	}
	if *track {
		out, err := client.FirstGitProductionTracking(ctx, api.FirstGitTrackingRequest{
			OperationID: *resume, ReviewToken: *trackingReview, CommitSHA: *followCommit, DeploymentID: *followDeployment,
		})
		return renderFirstGitTracking(out, err, *resume)
	}
	var out api.FirstGitPreview
	switch {
	case *activate && *apply:
		out, err = client.ActivateFirstGitProduction(ctx, *resume, *activationReview)
	case *activate:
		out, err = client.ContinueFirstGitProductionActivation(ctx, *resume)
	case *production && *apply:
		out, err = client.StageFirstGitProduction(ctx, *resume)
	case *production:
		out, err = client.ContinueFirstGitProduction(ctx, *resume)
	case *enableRepo:
		out, err = client.EnableFirstGitRepositoryPreviews(ctx, *resume)
	case *enable:
		out, err = client.EnableFirstGitPreviewAutomation(ctx, *resume)
	case *apply:
		out, err = client.ApplyFirstGitPreview(ctx, *resume)
	case *resume != "":
		out, err = client.ContinueFirstGitPreview(ctx, *resume)
	default:
		input := api.FirstGitPreviewPlanRequest{SourceRoot: *root, CheckPath: *path, StartCommand: *start}
		if api.NormalizePreviewReleaseRepository(fs.Arg(0)) != "" {
			input.RepositoryURL = fs.Arg(0)
		} else {
			input.PullRequest = fs.Arg(0)
		}
		out, err = client.PlanFirstGitPreview(ctx, input)
		replan := firstGitReplan{base: "gregale preview first run", checkPath: *path, root: *root, start: *start, source: fs.Arg(0)}
		if candidates := firstGitWorkloadCandidates(err); len(candidates) != 0 && *root == "" && !jsonOutput {
			code := printErr("Choose an app directory", err)
			renderFirstGitCandidates(osStderr, candidates, replan)
			return code
		}
		if suggestion, required := firstGitStartRequired(err); required && *start == "" && !jsonOutput {
			code := printErr("Confirm a start command", err)
			renderFirstGitStartRequired(osStderr, suggestion, replan)
			return code
		}
	}
	if err != nil {
		return printErr("First preview failed", err)
	}
	if jsonOutput {
		if code := jsonOut(writeJSON(out)); code != 0 {
			return code
		}
	} else {
		renderFirstGitPreview(out)
	}
	return firstGitExit(out)
}

func firstGitExit(out api.FirstGitPreview) int {
	switch out.Status {
	case "configuration_required", "quota_blocked", "deployment_failed", "response_failed", "review_expired", "review_stale", api.FirstGitActivationWithdrawn, api.FirstGitActivationSuperseded:
		return 1
	default:
		return 0
	}
}

func renderFirstGitPreview(out api.FirstGitPreview) {
	if out.Activation != nil {
		renderFirstGitActivation(out)
		return
	}
	action := ""
	keyScope := "preview"
	if out.Production != nil {
		action, keyScope = " --stage-production", "production"
		_, _ = fmt.Fprintf(osStdout, "First production stage for %s (%s, %d%% traffic)\n", out.App, out.Status, out.Production.TrafficPercent)
		_, _ = fmt.Fprintf(osStdout, "%s %s @ %s\n", out.RepositoryURL, out.BaseBranch, out.CommitSHA)
		_, _ = fmt.Fprintf(osStdout, "Verified preview deployment %s\n", out.Production.PreviewDeploymentID)
	} else if out.RepositoryURL != "" {
		_, _ = fmt.Fprintf(osStdout, "Private repository preview %s (%s)\n", out.PreviewApp, out.Status)
		_, _ = fmt.Fprintf(osStdout, "%s %s @ %s\n", out.RepositoryURL, out.BaseBranch, out.CommitSHA)
	} else {
		_, _ = fmt.Fprintf(osStdout, "Private PR preview %s (%s)\n", out.PreviewApp, out.Status)
		_, _ = fmt.Fprintf(osStdout, "%s @ %s\n", out.PullRequest, out.CommitSHA)
	}
	if quota := out.Quota; quota != nil {
		_, _ = fmt.Fprintf(osStdout, "Personal workspace slots available: %d app, %d developer preview\n", quota.AppSlotsAvailable, quota.DeveloperSlotsAvailable)
		if out.Status == "quota_blocked" {
			_, _ = fmt.Fprintln(osStdout, "Make room in the required quota and resume this review.")
			_, _ = fmt.Fprintf(osStdout, "Resume: gregale preview first run --resume %s\n", out.OperationID)
		}
	}
	if out.StartCommand != "" {
		_, _ = fmt.Fprintf(osStdout, "%s root %q, start %q%s, verify GET %q\n", firstGitFrameworkLabel(out.Framework), out.SourceRoot, out.StartCommand, firstGitPinnedNote(out), out.CheckPath)
	}
	if len(out.MissingKeys) != 0 {
		_, _ = fmt.Fprintf(osStdout, "Required %s keys: %s\n", keyScope, strings.Join(out.MissingKeys, ", "))
	}
	if out.SecretEntry != nil {
		_, _ = fmt.Fprintf(osStdout, "Set %s in %s: %s\n", out.SecretEntry.Key, out.SecretEntry.Scope, out.SecretEntry.EntryURL)
	}
	if out.Status == "review_required" || out.Status == "configuration_required" {
		_, _ = fmt.Fprintf(osStdout, "Apply: gregale preview first run --resume %s%s --yes\n", out.OperationID, action)
	}
	if out.Status == "pending" && out.DeploymentState == "pending" && out.OperationID != "" {
		_, _ = fmt.Fprintf(osStdout, "If submission was interrupted: gregale preview first run --resume %s%s --yes\n", out.OperationID, action)
	}
	if out.Status == "review_stale" {
		_, _ = fmt.Fprintln(osStdout, "Review the current GitHub source before applying.")
	}
	if out.DeploymentID != "" {
		_, _ = fmt.Fprintf(osStdout, "Deployment %s (%s)\n", out.DeploymentID, out.DeploymentState)
		if out.PreviewURL != "" {
			_, _ = fmt.Fprintln(osStdout, out.PreviewURL)
		}
		if out.ReviewURL != "" {
			_, _ = fmt.Fprintln(osStdout, out.ReviewURL)
		}
	}
	if out.HeadStatus == "changed" || out.HeadStatus == "closed" {
		_, _ = fmt.Fprintf(osStdout, "Source head status: %s %s\n", out.HeadStatus, out.CurrentHeadSHA)
	}
	if out.Verification != nil {
		_, _ = fmt.Fprintf(osStdout, "GET %s returned HTTP %d from deployment %s\n", out.CheckPath, out.Verification.HTTPStatus, out.Verification.DeploymentID)
	} else if out.Proof != nil {
		_, _ = fmt.Fprintf(osStdout, "GET %s returned HTTP %d from deployment %s\n", out.Proof.CheckedPath, out.Proof.HTTPStatus, out.Proof.DeploymentID)
	}
	if out.RepositoryPreviews {
		_, _ = fmt.Fprintf(osStdout, "Private previews are enabled for eligible pull requests into %s. The workspace plan allows %d concurrent previews.\n",
			out.BaseBranch, out.PreviewAppLimit)
	} else if out.AutomaticPreviews {
		_, _ = fmt.Fprintln(osStdout, "Automatic private previews are enabled for this pull request.")
	} else if out.Production == nil && out.Verified && out.HeadStatus == "current" && api.ValidPreviewReviewPath(out.CheckPath) {
		if out.PullRequest != "" {
			_, _ = fmt.Fprintf(osStdout, "Enable automatic private previews with gregale preview first run --resume %s --enable-previews\n", out.OperationID)
		}
		if out.RepositoryURL != "" {
			_, _ = fmt.Fprintf(osStdout, "Review a zero-traffic production stage with gregale preview first run --resume %s --stage-production\n", out.OperationID)
		}
		if out.BaseBranch != "" {
			_, _ = fmt.Fprintf(osStdout, "To allow same-repository pull requests into %s to use this app's preview configuration (plan limit %d previews):\n",
				out.BaseBranch, out.PreviewAppLimit)
			_, _ = fmt.Fprintf(osStdout, "gregale preview first run --resume %s --enable-repository-previews\n", out.OperationID)
		}
	}
	if out.Production != nil && out.Verified {
		_, _ = fmt.Fprintf(osStdout, "Review public activation with gregale preview first run --resume %s --activate-production\n", out.OperationID)
	}
	if out.Status == "pending" || out.Status == "ready_for_verification" {
		_, _ = fmt.Fprintf(osStdout, "Resume: gregale preview first run --resume %s%s\n", out.OperationID, action)
	}
}

func renderFirstGitActivation(out api.FirstGitPreview) {
	a := out.Activation
	_, _ = fmt.Fprintf(osStdout, "First production activation for %s (%s)\n", out.App, out.Status)
	_, _ = fmt.Fprintf(osStdout, "Deployment %s @ %s\n", out.DeploymentID, out.CommitSHA)
	_, _ = fmt.Fprintf(osStdout, "GET %s\n", a.ProductionURL)
	switch out.Status {
	case api.FirstGitActivationReviewRequired:
		_, _ = fmt.Fprintln(osStdout, "Approval will make this app public and send 100% of production traffic to this deployment.")
		_, _ = fmt.Fprintf(osStdout, "Approve: gregale preview first run --resume %s --activate-production --activation-review %s --yes\n", out.OperationID, a.ReviewToken)
	case api.FirstGitActivationVerified:
		_, _ = fmt.Fprintf(osStdout, "Review production branch tracking with gregale preview first run --resume %s --track-production\n", out.OperationID)
	case api.FirstGitActivationPending:
		_, _ = fmt.Fprintf(osStdout, "Resume: gregale preview first run --resume %s --activate-production\n", out.OperationID)
	case api.FirstGitActivationWithdrawn:
		_, _ = fmt.Fprintln(osStdout, "The public check failed. The app is private with 0% production traffic.")
	case api.FirstGitActivationSuperseded:
		_, _ = fmt.Fprintln(osStdout, "Production routing changed during verification.")
	}
	if proof := a.Proof; proof != nil && proof.ObservedDeploymentID != "" {
		_, _ = fmt.Fprintf(osStdout, "HTTP %d from deployment %s\n", proof.HTTPStatus, proof.ObservedDeploymentID)
	}
}

func renderFirstGitTracking(out api.FirstGitProductionTracking, err error, operation string) int {
	if err != nil {
		return printErr("Production tracking failed", err)
	}
	if jsonOutput {
		if code := jsonOut(writeJSON(out)); code != 0 {
			return code
		}
	} else {
		_, _ = fmt.Fprintf(osStdout, "%s on %s for %s (%s)\n", out.Repository, out.Branch, out.App, out.Status)
		_, _ = fmt.Fprintf(osStdout, "Reviewed branch tip %s, activation commit %s\n", out.HeadSHA, out.ServingCommitSHA)
		if out.ReviewToken != "" {
			_, _ = fmt.Fprintln(osStdout, "Approval enables eligible future GitHub pushes to deploy the production app.")
			_, _ = fmt.Fprintf(osStdout, "gregale preview first run --resume %s --track-production --tracking-review %s --yes\n", operation, out.ReviewToken)
		} else if out.Release == nil {
			_, _ = fmt.Fprintf(osStdout, "gregale preview first run --resume %s --track-production --follow-commit COMMIT_SHA\n", operation)
		}
		if release := out.Release; release != nil {
			_, _ = fmt.Fprintf(osStdout, "Push %s (%s) %s\n", release.CommitSHA, release.Status, release.DeploymentID)
			_, _ = fmt.Fprintln(osStdout, release.Message)
		}
		if proof := out.PublicProof; proof != nil {
			_, _ = fmt.Fprintf(osStdout, "Public check %s at %s\n", proof.Status, out.ProductionURL)
			if proof.ObservedDeploymentID != "" {
				_, _ = fmt.Fprintf(osStdout, "HTTP %d from deployment %s\n", proof.HTTPStatus, proof.ObservedDeploymentID)
			}
		}
	}
	if out.PublicProof != nil && out.PublicProof.Status != api.PromotionServingPending && !out.PublicProof.VerifiesExpectedDeployment() {
		return 1
	}
	if release := out.Release; release != nil && release.Terminal && release.Status != "verified" && release.Status != "live" {
		return 1
	}
	return 0
}
