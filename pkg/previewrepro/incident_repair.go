package previewrepro

import (
	"context"
	"fmt"
	"net/http"

	"github.com/onebox-faas/faas/pkg/api"
)

// IncidentRepairStatus projects the existing repair handoff without running a
// probe or writing a release plan.
type IncidentRepairStatus struct {
	IncidentID string                `json:"incident_id"`
	App        string                `json:"app"`
	Status     string                `json:"status"`
	Summary    string                `json:"summary"`
	Production *ProductionFixRelease `json:"production,omitempty"`
	Target     ProductionFixTarget   `json:"-"`
}

func ReadIncidentRepairStatus(ctx context.Context, client *api.Client, app api.AppResponse, detail api.IncidentDetail) (IncidentRepairStatus, error) {
	incident := detail.Incident
	out := IncidentRepairStatus{IncidentID: incident.ID, App: app.Slug}
	if _, valid := api.RegressionIncidentKey(incident.ID); !valid || incident.Source != api.IncidentSourceRegression ||
		incident.App != app.Slug || detail.Regression == nil || detail.Regression.AppID != app.ID || app.ID == "" {
		return out, api.ErrIncidentNotFound()
	}
	if detail.Regression.Repair == nil {
		out.Status, out.Summary = "awaiting_fix_submission", "Submit a tested repair to register its draft on this incident."
		return out, nil
	}
	repair, err := ForRegressionIncident(ctx, client, app, incident.ID, detail)
	if err != nil {
		return out, err
	}
	out.Target, err = RegisteredIncidentFix(repair, detail.Regression.Repair)
	if err != nil {
		return out, err
	}
	release, err := ReadProductionFixRelease(ctx, client, repair, out.Target)
	if err != nil {
		return out, err
	}
	out.Status, out.Production = release.Status, &release
	switch release.Status {
	case "awaiting_merge":
		out.Summary = "Verify the original GET on the registered private preview and merge the approved head."
	case "commit_changed":
		out.Summary = "The pull request head changed. Verify and register the new fix first."
	case "waiting_for_merge_record":
		out.Summary = "Waiting for Gregale to record the exact merge."
	case "preview_verification_required":
		out.Summary = "The merge needs a retained passing preview check for the original GET."
	case "waiting_for_candidate", "waiting_for_staged_candidate":
		out.Summary = "Waiting for the exact production candidate to pass staging checks."
	case "awaiting_promotion":
		out.Summary = "The exact staged release is ready for promotion review."
	case "awaiting_verification":
		out.Summary = "Traffic promotion was accepted. Verify the original GET on production."
	case "verification_pending":
		out.Summary = "Traffic promotion was accepted. Gregale is verifying the original GET."
	case "verification_unavailable":
		out.Summary = "Gregale could not verify an attributed response within the retry window."
	case "superseded":
		out.Summary = "Production traffic moved before the original GET could be verified."
	case "verified":
		out.Summary = "The original GET passed on the exact promoted release."
	case "failed":
		out.Summary = "The original GET failed on the promoted release."
	default:
		out.Summary = "Review the registered pull request and its release status."
	}
	return out, nil
}

// RepairPromotionApproval reads the approval retained on the reviewed plan.
// A decision for another API request cannot authorize the continuation.
func RepairPromotionApproval(ctx context.Context, client *api.Client, approvalID, deploymentID string) (api.AgentApprovalResponse, error) {
	if !api.ValidDeploymentResponseCheckID(approvalID) || !api.ValidDeploymentResponseCheckID(deploymentID) {
		return api.AgentApprovalResponse{}, fmt.Errorf("invalid promotion approval identity")
	}
	out, err := client.GetAgentApproval(ctx, approvalID)
	if err == nil && (out.ID != approvalID || out.Method != http.MethodPatch ||
		out.Path != "/v1/deployments/"+deploymentID+"/traffic" || !out.BodyBound) {
		return api.AgentApprovalResponse{}, fmt.Errorf("approval does not identify the reviewed traffic request")
	}
	return out, err
}
