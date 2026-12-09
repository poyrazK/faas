package main

import (
	"context"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"time"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/previewrepro"
)

type incidentRepairProgress struct {
	previewrepro.IncidentRepairStatus
	NextCommand string `json:"next_command,omitempty"`
}

func readIncidentRepairProgress(ctx context.Context, client *Client, detail api.IncidentDetail) *incidentRepairProgress {
	incident := detail.Incident
	out := &incidentRepairProgress{IncidentRepairStatus: previewrepro.IncidentRepairStatus{
		IncidentID: incident.ID, App: incident.App, Status: "unavailable", Summary: "Could not read the registered repair status. Retry this incident lookup.",
	}}
	if !api.ValidAppSlug(incident.App) {
		return out
	}
	app, err := client.GetApp(ctx, incident.App)
	if err != nil || app.Slug != incident.App {
		return out
	}
	progress, err := previewrepro.ReadIncidentRepairStatus(ctx, client, app, detail)
	if err != nil {
		return out
	}
	out.IncidentRepairStatus = progress
	base := "gregale release fix verify --from-incident " + incident.ID
	switch out.Status {
	case "awaiting_verification":
		out.NextCommand = configuredPreviewRepairCommand(base + " --check")
	case "awaiting_promotion":
		out.NextCommand = configuredPreviewRepairCommand(base + " --promote")
		plan, err := findIncidentPromotionPlan(ctx, client, progress)
		if err != nil {
			out.Status, out.Summary, out.NextCommand = "promotion_review_unavailable", "Could not recheck the saved promotion plan. Retry this incident lookup.", ""
			return out
		}
		if plan != nil {
			out.resumePromotion(ctx, client, *plan)
		}
	}
	return out
}

func (out *incidentRepairProgress) resumePromotion(ctx context.Context, client *Client, plan pullRequestPromotionPlan) {
	out.NextCommand = configuredPreviewRepairCommand("gregale release traffic promote --resume " + plan.ID)
	out.Status, out.Summary = "promotion_reviewed", "Resume the saved promotion plan."
	if plan.ApprovalID == "" {
		return
	}
	approval, err := previewrepro.RepairPromotionApproval(ctx, client, plan.ApprovalID, plan.Candidate)
	if err != nil {
		out.Status, out.Summary, out.NextCommand = "approval_status_unavailable", "Could not read the approval decision. Retry this incident lookup.", ""
		return
	}
	switch approval.Status {
	case api.AgentApprovalPending:
		out.Status, out.Summary = "awaiting_approval", "A person must approve the reviewed traffic switch before you resume."
	case api.AgentApprovalApproved:
		out.Status, out.Summary = "promotion_approved", "Resume the approved traffic switch with the original plan."
	default:
		out.Status, out.Summary, out.NextCommand = "approval_unavailable", "The recorded approval can no longer be used.", ""
	}
}

func findIncidentPromotionPlan(ctx context.Context, client *Client, progress previewrepro.IncidentRepairStatus) (*pullRequestPromotionPlan, error) {
	home, _, err := gregaleStateHome()
	if err != nil {
		return nil, err
	}
	dir := filepath.Join(home, "gregale", "pr-promotions")
	entries, err := os.ReadDir(dir)
	if os.IsNotExist(err) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	selection := progress.Target.VerificationTarget()
	release := progress.Production
	var matches []pullRequestPromotionPlan
	now := time.Now()
	for _, entry := range entries {
		id, ok := strings.CutSuffix(entry.Name(), ".json")
		if !ok || !api.ValidDeploymentAttemptID(id) || !entry.Type().IsRegular() {
			continue
		}
		plan, err := readPullRequestPromotionPlan(filepath.Join(dir, entry.Name()))
		if err == nil && plan.ID == id && plan.APIBase == client.BaseURL() && plan.App == progress.App &&
			plan.Review.AppID == release.Handoff.AppID && plan.Candidate == release.DeploymentID &&
			plan.Repair != nil && *plan.Repair == selection && plan.RepairPath == release.Path && plan.ExpiresAt.After(now) {
			matches = append(matches, plan)
		}
	}
	if len(matches) == 0 {
		return nil, nil
	}
	account, err := client.Whoami(ctx)
	if err != nil {
		return nil, err
	}
	review, err := client.GetAppReleaseReview(ctx, progress.App)
	if err != nil {
		return nil, err
	}
	var newest *pullRequestPromotionPlan
	for i := range matches {
		plan := &matches[i]
		if plan.AccountID == account.ID && reflect.DeepEqual(plan.Review, review) &&
			(newest == nil || (plan.ApprovalID != "" && newest.ApprovalID == "") ||
				(plan.ApprovalID == "") == (newest.ApprovalID == "") && plan.ExpiresAt.After(newest.ExpiresAt)) {
			newest = plan
		}
	}
	return newest, nil
}

func renderIncidentRepairProgress(w io.Writer, repair incidentRepairProgress) {
	_, _ = fmt.Fprintf(w, "\nRepair progress\n  %s\n", repair.Summary)
	if release := repair.Production; release != nil {
		if release.MergeCommitSHA != "" {
			_, _ = fmt.Fprintf(w, "  merge     %s\n", release.MergeCommitSHA)
		}
		if release.DeploymentID != "" {
			_, _ = fmt.Fprintf(w, "  repair    %s\n", release.DeploymentID)
		}
		if proof := release.Verification; proof != nil {
			_, _ = fmt.Fprintf(w, "  response  GET %s returned HTTP %d from %s\n", release.Path, proof.HTTPStatus, proof.ObservedDeploymentID)
		}
		if release.CurrentTraffic != nil {
			for _, serving := range release.CurrentTraffic.Deployments {
				_, _ = fmt.Fprintf(w, "  traffic   %d%% to %s\n", serving.TrafficPercent, serving.DeploymentID)
			}
		}
	}
	if repair.NextCommand != "" {
		_, _ = fmt.Fprintf(w, "  next      %s\n", repair.NextCommand)
	}
}
