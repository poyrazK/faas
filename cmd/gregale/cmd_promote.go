package main

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/onebox-faas/faas/pkg/api"
)

func sameGitSource(a, b api.FirstGitPreview) bool {
	return a.OperationID != "" && a.OperationID == b.OperationID && a.CommitSHA == b.CommitSHA &&
		a.RepositoryURL == b.RepositoryURL && a.PullRequest == b.PullRequest && a.App == b.App &&
		a.SourceRoot == b.SourceRoot && a.BaseBranch == b.BaseBranch && a.CheckPath == b.CheckPath &&
		a.PreviewApp == b.PreviewApp
}

// A stage has a different deployment ID from its preview. The accepted stage
// ID must remain fixed through activation, including across a reconnect.
func validatePromotion(preview, out api.FirstGitPreview, id, url string, activate bool) error {
	invalid := errors.New("production receipt does not match the reviewed source, deployment or response")
	if !sameGitSource(preview, out) || (id != "" && id != out.DeploymentID) || out.DeploymentID == preview.DeploymentID ||
		out.Verified != (out.Status == "verified") {
		return invalid
	}
	if activate {
		a := out.Activation
		if id == "" || a == nil || out.Production != nil || (url != "" && a.ProductionURL != url) {
			return invalid
		}
		switch out.Status {
		case "review_required":
			if out.Visibility != api.AppVisibilityInternal || !out.ActivationTarget() || a.ReviewToken == "" ||
				a.ReviewExpiresAt == nil || !time.Now().Before(*a.ReviewExpiresAt) {
				return invalid
			}
		case "pending":
			if out.Visibility != api.AppVisibilityPublic || !out.ActivationTarget() {
				return invalid
			}
		case "verified":
			if !out.HasExactActivationProof() {
				return invalid
			}
		case "withdrawn", "superseded":
		default:
			return invalid
		}
	} else {
		p := out.Production
		if p == nil || out.Activation != nil || p.Scope != api.DefaultEnvScope || p.PreviewDeploymentID != preview.DeploymentID ||
			p.TrafficPercent != 0 || out.Visibility != api.AppVisibilityInternal || (out.Verified && !out.HasExactStageProof(preview.DeploymentID)) {
			return invalid
		}
		switch out.Status {
		case "review_required", "configuration_required", "review_stale":
			if out.DeploymentID != "" {
				return invalid
			}
		case "pending", "ready_for_verification", "verified", "response_failed", "deployment_failed":
			if !api.ValidDeploymentResponseCheckID(out.DeploymentID) {
				return invalid
			}
		default:
			return invalid
		}
	}
	return nil
}

func (r *startRunner) promoteGit(preview api.FirstGitPreview, interactive bool) int {
	if preview.RepositoryURL == "" || preview.PullRequest != "" || preview.App == "" || preview.Proof == nil || !preview.HasExactPreviewProof() {
		return printErr("Cannot promote", errors.New("a verified private repository preview is required"))
	}
	stage, staged := preview.NextAction("resume_stage")
	activation, activated := preview.NextAction("resume_activation")
	if staged && activated || staged && stage.DeploymentID == "" || activated && activation.DeploymentID == "" {
		return printErr("Cannot recover production", errors.New("ambiguous or missing production target"))
	}
	id := stage.DeploymentID
	if activated {
		id = activation.DeploymentID
	}
	current, err := r.client.InspectFirstGitProduction(r.ctx, preview.OperationID, activated)
	if err != nil {
		return printErr("Could not review production", err)
	}
	if err = validatePromotion(preview, current, id, "", activated); err != nil {
		return printErr("Cannot promote", err)
	}
	if !interactive {
		// Discovery and JSON output never approve, submit or probe production.
		if jsonOutput {
			if code := jsonOut(writeJSON(current)); code != 0 {
				return code
			}
		} else {
			printPromotion(current)
		}
		return firstGitExit(current)
	}
	_, _ = fmt.Fprintf(osStdout, "Production · %s · %s @ %s\nVerified private deployment %s\nResume with gregale resume %s\n", preview.App, preview.BaseBranch, preview.CommitSHA, preview.DeploymentID, preview.RepositoryURL)
	if !activated {
		printPromotion(current)
		retry := current.Status == "pending" && current.DeploymentState == "pending"
		if retry || current.Status == "review_required" || current.Status == "configuration_required" {
			label := "Build this commit with production configuration at 0% traffic?"
			if retry {
				label = "Retry this interrupted stage using the same deployment?"
			}
			if current.Status == "configuration_required" {
				label = "Request a private owner link for the missing production value?"
			}
			ok, err := r.prompt.confirm(r.ctx, label)
			if err != nil {
				return startInputExit(err)
			}
			if !ok && !retry {
				return 0
			}
			if ok {
				next, err := r.client.StageFirstGitProduction(r.ctx, preview.OperationID)
				if err != nil {
					return printErr("Staging interrupted. Run gregale resume", err)
				}
				if err = validatePromotion(preview, next, current.DeploymentID, "", false); err != nil {
					return printErr("Stage changed", err)
				}
				current = next
				printPromotion(current)
			}
		}
		if current, err = r.waitGitProduction(preview, current, false); err != nil {
			return printErr("Could not verify the stage. Run gregale resume", err)
		}
		if !current.Verified {
			return firstGitExit(current)
		}
		id = current.DeploymentID
		current, err = r.client.InspectFirstGitProduction(r.ctx, preview.OperationID, true)
		if err != nil {
			return printErr("Could not review activation. Run gregale resume", err)
		}
		if err = validatePromotion(preview, current, id, "", true); err != nil {
			return printErr("Activation changed", err)
		}
	}
	printPromotion(current)
	if current.Status == "review_required" {
		ok, err := r.prompt.confirm(r.ctx, "Make this app public and route 100% of production traffic to this deployment?")
		if err != nil {
			return startInputExit(err)
		}
		if !ok {
			return 0
		}
		if !time.Now().Before(*current.Activation.ReviewExpiresAt) {
			return printErr("Approval expired", errors.New("run gregale resume for a new review"))
		}
		next, err := r.client.ActivateFirstGitProduction(r.ctx, preview.OperationID, current.Activation.ReviewToken)
		if err != nil {
			return printErr("Activation interrupted. Run gregale resume", err)
		}
		if err = validatePromotion(preview, next, id, current.Activation.ProductionURL, true); err != nil {
			return printErr("Activation changed", err)
		}
		current = next
		printPromotion(current)
	}
	if current, err = r.waitGitProduction(preview, current, true); err != nil {
		return printErr("Could not verify activation. Run gregale resume", err)
	}
	if current.Verified {
		return r.offerGitTracking(current)
	}
	return firstGitExit(current)
}

func (r *startRunner) waitGitProduction(preview, out api.FirstGitPreview, activate bool) (api.FirstGitPreview, error) {
	ctx, cancel := context.WithTimeout(r.ctx, defaultDeployWaitTimeout)
	defer cancel()
	url := ""
	if activate {
		url = out.Activation.ProductionURL
	}
	for out.Status == "pending" || out.Status == "ready_for_verification" {
		var next api.FirstGitPreview
		var err error
		if activate {
			next, err = r.client.ContinueFirstGitProductionActivation(ctx, preview.OperationID)
		} else {
			next, err = r.client.ContinueFirstGitProduction(ctx, preview.OperationID)
		}
		if err != nil {
			return out, err
		}
		if err = validatePromotion(preview, next, out.DeploymentID, url, activate); err != nil {
			return out, err
		}
		if out.Status != next.Status || out.DeploymentState != next.DeploymentState {
			printPromotion(next)
		}
		out = next
		if out.Status == "pending" || out.Status == "ready_for_verification" {
			select {
			case <-ctx.Done():
				return out, ctx.Err()
			case <-time.After(2 * time.Second):
			}
		}
	}
	return out, nil
}

func printPromotion(out api.FirstGitPreview) {
	if a := out.Activation; a != nil {
		_, _ = fmt.Fprintf(osStdout, "Public activation · %s · %s @ %s\nGET %s\n", out.Status, out.DeploymentID, out.CommitSHA, a.ProductionURL)
		if out.Verified {
			_, _ = fmt.Fprintf(osStdout, "Verified HTTP %d from production deployment %s\n", a.Proof.HTTPStatus, out.DeploymentID)
		}
		if out.Status == "withdrawn" {
			_, _ = fmt.Fprintln(osStdout, "Verification failed. Gregale restored private visibility and 0% traffic.")
		}
		if out.Status == "superseded" {
			_, _ = fmt.Fprintln(osStdout, "Routing changed. Check the current serving release.")
		}
		return
	}
	_, _ = fmt.Fprintf(osStdout, "Production stage · %s · 0%% traffic · %s %s\n", out.Status, out.DeploymentID, out.DeploymentState)
	if len(out.MissingKeys) > 0 {
		_, _ = fmt.Fprintln(osStdout, "Missing production keys:", strings.Join(out.MissingKeys, ", "))
	}
	if out.SecretEntry != nil {
		_, _ = fmt.Fprintln(osStdout, "Set the value privately:", out.SecretEntry.EntryURL)
	}
	if out.Status == "review_stale" {
		_, _ = fmt.Fprintln(osStdout, "Review the latest commit with gregale start", out.RepositoryURL)
	}
	if out.Proof != nil {
		_, _ = fmt.Fprintf(osStdout, "GET %s returned HTTP %d from %s\n", out.CheckPath, out.Proof.HTTPStatus, out.Proof.DeploymentID)
	}
	if out.ReviewURL != "" {
		_, _ = fmt.Fprintln(osStdout, out.ReviewURL)
	}
}

func (r *startRunner) offerGitTracking(out api.FirstGitPreview) int {
	ok, err := r.prompt.confirm(r.ctx, "Review automatic production deployments from GitHub?")
	if err != nil {
		return startInputExit(err)
	}
	if !ok {
		return 0
	}
	req := api.FirstGitTrackingRequest{OperationID: out.OperationID}
	review, err := r.client.FirstGitProductionTracking(r.ctx, req)
	if err != nil {
		return printErr("Could not review automatic deployments", err)
	}
	if review.App != out.App || review.ActivationDeploymentID != out.DeploymentID || review.Branch != out.BaseBranch ||
		!strings.EqualFold("https://github.com/"+review.Repository, out.RepositoryURL) {
		return printErr("Tracking changed", errors.New("the production binding does not match this activation"))
	}
	if review.Status != "review_required" {
		return renderFirstGitTracking(review, nil, out.OperationID)
	}
	_, _ = fmt.Fprintf(osStdout, "%s · %s @ %s · production %s\n", review.Repository, review.Branch, review.HeadSHA, review.ProductionURL)
	ok, err = r.prompt.confirm(r.ctx, "Enable automatic production deployments for future pushes to this branch?")
	if err != nil {
		return startInputExit(err)
	}
	if !ok {
		return 0
	}
	if review.ReviewToken == "" || review.ReviewExpiresAt == nil || !time.Now().Before(*review.ReviewExpiresAt) {
		return printErr("Tracking review expired", errors.New("run gregale resume"))
	}
	req.ReviewToken = review.ReviewToken
	enabled, err := r.client.FirstGitProductionTracking(r.ctx, req)
	if err != nil {
		return printErr("Could not enable automatic deployments", err)
	}
	if enabled.App != out.App || enabled.ActivationDeploymentID != out.DeploymentID || enabled.Branch != review.Branch || enabled.Repository != review.Repository || enabled.BindingID == "" {
		return printErr("Tracking changed", errors.New("check the production branch settings"))
	}
	_, _ = fmt.Fprintln(osStdout, "Automatic production deployments enabled for", enabled.Branch)
	return 0
}
