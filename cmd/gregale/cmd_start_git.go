package main

import (
	"bufio"
	"context"
	"errors"
	"flag"
	"fmt"
	"os"
	"os/signal"
	"strings"
	"time"

	"github.com/onebox-faas/faas/pkg/api"
)

func cmdGitRecovery(command string, args []string) int {
	fs := newFlagSet(command, flag.ContinueOnError)
	if err := parseInterspersed(fs, args); err != nil {
		return 1
	}
	if fs.NArg() > 1 {
		PrintUsage(osStderr, "usage: gregale "+command+" [URL]", "deploy")
		return 1
	}
	if command == "resume" && fs.NArg() == 0 {
		return cmdResumeUnfinished()
	}
	return runGitStart(fs.Arg(0), "", "", "", command)
}

func runGitStart(raw, root, path, start, command string) (code int) {
	promote := command == "promote"
	resume := command != "start"
	releaseURL := ""
	var input api.FirstGitPreviewPlanRequest
	var err error
	if raw != "" {
		input, err = api.FirstGitPreviewSource(raw)
		if promote && err != nil && strings.HasPrefix(raw, "https://") {
			releaseURL = raw
		} else if err != nil || promote && input.PullRequest != "" {
			if promote {
				return printErr("Invalid promotion source", errors.New("provide a GitHub repository or the exact private preview URL"))
			}
			return printErr("Invalid GitHub source", err)
		}
	}
	input.SourceRoot, input.CheckPath, input.StartCommand = root, path, start
	ctx, cancel := signal.NotifyContext(context.Background(), os.Interrupt)
	defer cancel()
	defer func() {
		if ctx.Err() != nil {
			code = 130
		}
	}()
	interactive := !nonInteractive && !jsonOutput && stdinIsTTY()
	r := startRunner{ctx: ctx, prompt: startPrompt{reader: bufio.NewReader(osStdin), writer: osStdout}}
	if interactive && envToken() == "" {
		if code := r.authenticate(); code != 0 {
			return code
		}
	} else {
		r.client, err = authedClient()
		if err != nil {
			return printErr("Sign in to Gregale", err)
		}
	}
	var review api.FirstGitPreview
	if resume {
		list, listErr := r.client.ListFirstGitPreviews(ctx)
		if listErr != nil {
			return printErr("Could not recover private previews", listErr)
		}
		matches := list.ForSource(input)
		if promote {
			eligible := api.FirstGitPreviewList{Items: []api.FirstGitPreview{}}
			for _, row := range matches.Items {
				if row.RepositoryURL != "" && row.PullRequest == "" && row.Proof != nil && row.HasExactPreviewProof() &&
					(releaseURL == "" || releaseURL == row.ReviewURL || releaseURL == row.PreviewURL) {
					eligible.Items = append(eligible.Items, row)
				}
			}
			matches = eligible
			if len(matches.Items) == 0 {
				return printErr("No verified repository preview", errors.New("run gregale start with a GitHub repository and verify the private deployment first"))
			}
		}
		if len(matches.Items) == 0 {
			return printErr("No matching private preview", errors.New("check your account and source or run gregale start GITHUB_URL"))
		}
		index := 0
		if len(matches.Items) > 1 {
			if jsonOutput {
				if code := jsonOut(writeJSON(matches)); code != 0 {
					return code
				}
				return 1
			}
			labels := make([]string, len(matches.Items))
			for i, item := range matches.Items {
				labels[i] = fmt.Sprintf("%s @ %s · root %q · GET %q · %s %s", gitReviewSource(item), item.CommitSHA, item.SourceRoot, item.CheckPath, item.PreviewApp, item.DeploymentID)
			}
			if !interactive {
				return printErr("Several private previews match", errors.New("use --json to list operations and gregale preview first run --resume OPERATION_ID to select one"))
			}
			index, err = r.prompt.choose(ctx, "Select a private preview", labels, -1)
			if err != nil {
				return startInputExit(err)
			}
		}
		selected := matches.Items[index]
		review, err = r.client.GetFirstGitPreviewStatus(ctx, selected.OperationID)
		if err == nil && !sameGitReview(selected, review) {
			err = errors.New("selected preview no longer matches the original review")
		}
	} else {
		review, err = r.client.PlanFirstGitPreview(ctx, input)
		replan := firstGitReplan{base: "gregale start", checkPath: path, root: root, start: start, source: raw}
		if candidates := firstGitWorkloadCandidates(err); len(candidates) != 0 && input.SourceRoot == "" && !jsonOutput {
			if !interactive {
				code := printErr("Choose an app directory", err)
				renderFirstGitCandidates(osStderr, candidates, replan)
				return code
			}
			input.SourceRoot, err = r.chooseFirstGitCandidate(ctx, candidates)
			if err != nil {
				return startInputExit(err)
			}
			replan.root = input.SourceRoot
			review, err = r.client.PlanFirstGitPreview(ctx, input)
		}
		if suggestion, required := firstGitStartRequired(err); required && input.StartCommand == "" && !jsonOutput {
			if !interactive {
				code := printErr("Confirm a start command", err)
				renderFirstGitStartRequired(osStderr, suggestion, replan)
				return code
			}
			input.StartCommand, err = r.confirmFirstGitStartCommand(ctx, suggestion)
			if err != nil {
				return startInputExit(err)
			}
			review, err = r.client.PlanFirstGitPreview(ctx, input)
		}
	}
	if err != nil {
		return printErr("Could not review the private preview", err)
	}
	if review.OperationID == "" || review.Visibility != api.AppVisibilityInternal || review.CommitSHA == "" {
		return printErr("Invalid private preview", errors.New("missing private review or pinned commit"))
	}
	if resume {
		_, staged := review.NextAction("resume_stage")
		_, activated := review.NextAction("resume_activation")
		if promote || staged || activated {
			return r.promoteGit(review, interactive)
		}
	}
	if !interactive && !resume {
		if jsonOutput {
			if code := jsonOut(writeJSON(review)); code != 0 {
				return code
			}
		} else {
			renderFirstGitPreview(review)
		}
		return firstGitExit(review)
	}
	return r.continueGitStart(review, interactive)
}

func gitReviewSource(item api.FirstGitPreview) string {
	if item.PullRequest != "" {
		return item.PullRequest
	}
	return item.RepositoryURL
}

func sameGitReview(initial, current api.FirstGitPreview) bool {
	return sameGitSource(initial, current) && current.Production == nil && current.Activation == nil &&
		initial.PreviewApp == current.PreviewApp && current.Visibility == api.AppVisibilityInternal &&
		(initial.DeploymentID == "" || initial.DeploymentID == current.DeploymentID)
}

func (r *startRunner) continueGitStart(review api.FirstGitPreview, interactive bool) int {
	source := gitReviewSource(review)
	if interactive {
		_, _ = fmt.Fprintf(osStdout, "Private preview · %s @ %s\n%s · root %q · GET %q\n", source, review.CommitSHA, firstGitFrameworkLabel(review.Framework), review.SourceRoot, review.CheckPath)
		if review.StartCommand != "" {
			_, _ = fmt.Fprintf(osStdout, "Start %q%s\n", review.StartCommand, firstGitPinnedNote(review))
		}
		if q := review.Quota; q != nil {
			_, _ = fmt.Fprintf(osStdout, "Available slots · %d app, %d developer preview\n", q.AppSlotsAvailable, q.DeveloperSlotsAvailable)
		}
		if len(review.MissingKeys) > 0 {
			_, _ = fmt.Fprintln(osStdout, "Required preview keys:", strings.Join(review.MissingKeys, ", "))
		}
		_, _ = fmt.Fprintln(osStdout, "Resume with gregale resume", source)
		retry := review.DeploymentID != "" && review.Status == "pending" && review.DeploymentState == "pending"
		if retry || review.DeploymentID == "" && (review.Status == "review_required" || review.Status == "configuration_required") {
			label := "Deploy this commit privately?"
			if retry {
				label = "Resume the interrupted build using the same deployment?"
			}
			if review.Status == "configuration_required" {
				label = "Prepare the private preview for owner configuration?"
			}
			ok, err := r.prompt.confirm(r.ctx, label)
			if err != nil {
				return startInputExit(err)
			}
			if !ok {
				return 0
			}
			accepted, err := r.client.ApplyFirstGitPreview(r.ctx, review.OperationID)
			if err != nil {
				return printErr("Submission interrupted. Run gregale resume", err)
			}
			if !sameGitReview(review, accepted) {
				return printErr("Preview changed", errors.New("deployment does not match this review"))
			}
			review = accepted
		}
	}
	ctx, cancel := context.WithTimeout(r.ctx, defaultDeployWaitTimeout)
	defer cancel()
	lastState := ""
	for review.Status == "pending" || review.Status == "ready_for_verification" {
		if interactive && lastState != review.DeploymentState {
			lastState = review.DeploymentState
			_, _ = fmt.Fprintf(osStdout, "Deployment %s · %s\n", review.DeploymentID, lastState)
		}
		next, err := r.client.ContinueFirstGitPreview(ctx, review.OperationID)
		if err != nil {
			return printErr("Could not verify the preview. Run gregale resume", err)
		}
		if !sameGitReview(review, next) {
			return printErr("Preview changed", errors.New("verification did not match the selected release"))
		}
		review = next
		if !interactive || review.Status != "pending" && review.Status != "ready_for_verification" {
			break
		}
		select {
		case <-ctx.Done():
			return printErr("Preview still pending. Run gregale resume", ctx.Err())
		case <-time.After(2 * time.Second):
		}
	}
	if (review.Verified || review.Status == "verified") && !review.HasExactPreviewProof() {
		return printErr("Could not confirm private response", errors.New("the response proof does not match the reviewed deployment"))
	}
	if jsonOutput {
		if code := jsonOut(writeJSON(review)); code != 0 {
			return code
		}
	} else if !interactive {
		renderFirstGitPreview(review)
	} else {
		printGitOutcome(review)
		if _, ok := review.NextAction("review_production"); ok && review.HasExactPreviewProof() {
			yes, err := r.prompt.confirm(r.ctx, "Review production staging at 0% traffic?")
			if err != nil {
				return startInputExit(err)
			}
			if yes {
				return r.promoteGit(review, true)
			}
		}
	}
	return firstGitExit(review)
}

func printGitOutcome(out api.FirstGitPreview) {
	_, _ = fmt.Fprintln(osStdout, "Private preview", out.PreviewApp, "·", out.Status)
	if out.SecretEntry != nil {
		_, _ = fmt.Fprintf(osStdout, "Set %s in %s: %s\n", out.SecretEntry.Key, out.SecretEntry.Scope, out.SecretEntry.EntryURL)
	}
	if out.Status == "quota_blocked" {
		_, _ = fmt.Fprintln(osStdout, "Make room in your personal workspace, then resume this review.")
	}
	if out.Status == "review_stale" || out.Status == "review_expired" {
		_, _ = fmt.Fprintln(osStdout, "Review the current commit with gregale start", gitReviewSource(out))
	}
	if out.Verification != nil {
		_, _ = fmt.Fprintf(osStdout, "GET %s returned HTTP %d from deployment %s\n", out.CheckPath, out.Verification.HTTPStatus, out.Verification.DeploymentID)
	} else if out.Proof != nil {
		_, _ = fmt.Fprintf(osStdout, "GET %s returned HTTP %d from deployment %s\n", out.Proof.CheckedPath, out.Proof.HTTPStatus, out.Proof.DeploymentID)
	}
	if out.HeadStatus == "changed" || out.HeadStatus == "closed" {
		_, _ = fmt.Fprintln(osStdout, "GitHub head", out.HeadStatus, out.CurrentHeadSHA)
	}
	if out.ReviewURL != "" {
		_, _ = fmt.Fprintln(osStdout, "Open private review:", out.ReviewURL)
	}
	if out.Verified && out.HeadStatus == "current" {
		if out.RepositoryURL != "" {
			_, _ = fmt.Fprintln(osStdout, "Production traffic is unchanged. To prepare production, run gregale promote", out.RepositoryURL)
		} else {
			_, _ = fmt.Fprintln(osStdout, "Production traffic is unchanged. Review automatic PR previews with gregale preview first run --help.")
		}
	}
}
