package apidserver

import (
	"errors"
	"net/http"
	"time"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/apid/appaccess"
	"github.com/onebox-faas/faas/pkg/state"
)

// Actions are derived after decoding the signed review. They are never
// persisted in the operation and do not substitute for an authorization check.
func writeFirstGitReceipt(w http.ResponseWriter, out api.FirstGitPreview) {
	if len(out.NextActions) == 0 {
		out.NextActions = firstGitActions(out)
	}
	writeJSON(w, http.StatusOK, out)
}

func firstGitActions(out api.FirstGitPreview) []api.FirstGitNextAction {
	var actions []api.FirstGitNextAction
	add := func(id, label string, approve bool, flags ...string) {
		action := api.FirstGitNextAction{ID: id, Label: label, Actor: "client", RequiresApproval: approve, TrafficEffect: "none", DeploymentID: out.DeploymentID}
		if approve {
			action.Actor = "owner"
		}
		if len(flags) > 0 {
			action.Tool = "gregale_continue_first_git_preview"
			action.Arguments = map[string]bool{}
			for _, flag := range flags {
				if flag != "" {
					action.Arguments[flag] = true
				}
			}
		}
		actions = append(actions, action)
	}
	if out.OperationID == "" {
		return nil
	}
	if a := out.Activation; a != nil {
		switch out.Status {
		case "review_required":
			if !out.ActivationTarget() || a.ReviewToken == "" || a.ReviewExpiresAt == nil || !time.Now().Before(*a.ReviewExpiresAt) {
				return nil
			}
			add("activate_production", "Make public and route 100% of traffic", true, "activate_production", "apply")
			actions[0].TrafficEffect = "public_100_percent"
			actions[0].ExpiresAt = a.ReviewExpiresAt
		case "pending":
			add("resume_activation", "Verify public production response", false, "activate_production")
		case "verified":
			if out.HasExactActivationProof() {
				add("review_tracking", "Review automatic production deployments", false)
				actions[0].Tool = "gregale_track_first_git_production"
			}
		case "withdrawn", "superseded":
			add("inspect_release", "Inspect the current serving release", false)
		}
		return actions
	}
	flag := ""
	if out.Production != nil {
		flag = "stage_production"
	}
	switch out.Status {
	case "configuration_required", "review_required":
		if out.SecretEntry != nil {
			add("configure_secret", "Enter the missing value privately", true)
			if t, err := time.Parse(time.RFC3339, out.SecretEntry.ExpiresAt); err == nil {
				actions[0].ExpiresAt = &t
			}
		} else if out.Status == "configuration_required" {
			add("prepare_configuration", "Request owner configuration", true, flag, "apply")
		} else if out.Production != nil {
			add("stage_production", "Stage production at 0% traffic", true, flag, "apply")
		} else {
			add("deploy_preview", "Deploy privately", true, "apply")
		}
		if out.SecretEntry == nil && out.ReviewExpires != nil {
			t := *out.ReviewExpires
			if out.Production != nil {
				t = t.Add(api.FirstGitPreviewReceiptTTL)
			}
			actions[0].ExpiresAt = &t
		}
	case "pending", "ready_for_verification", "response_failed":
		add("verify", "Check the selected deployment", false, flag)
		if out.DeploymentState == "pending" {
			add("retry_submission", "Retry this submission if interrupted", true, flag, "apply")
		}
	case "quota_blocked":
		add("resolve_quota", "Free a workspace slot and refresh", true)
	case "deployment_failed":
		add("inspect_release", "Inspect the failed deployment", false)
	case "review_stale", "review_expired":
		add("review_source", "Review the current source", false)
	case "verified":
		if out.Production != nil {
			if out.HasExactStageProof(out.Production.PreviewDeploymentID) {
				add("review_activation", "Review public activation", false, "activate_production")
			}
		} else if out.HasExactPreviewProof() {
			if out.HeadStatus == "current" {
				if out.RepositoryURL != "" && out.Proof != nil {
					add("review_production", "Prepare production", false, "stage_production")
				}
				if out.PullRequest != "" && !out.AutomaticPreviews {
					add("enable_previews", "Enable previews for this pull request", true, "enable_previews")
				}
				if !out.RepositoryPreviews {
					add("enable_repository_previews", "Enable repository pull request previews", true, "enable_repository_previews")
				}
			} else if out.HeadStatus == "changed" || out.HeadStatus == "closed" {
				add("review_source", "Review the current source", false)
			}
		}
	}
	return actions
}

// Look up an accepted stage by its signed attempt, never by the current branch
// or latest release. Discovery does not mint approvals, probe, or queue work.
//
// A failed lookup never fails the response: it withholds production actions
// instead, so one unreadable stage cannot hide the review or offer a second
// stage for an app that may already have one.
func (s *server) firstGitRecoveryActions(r *http.Request, acct state.Account, p firstGitPreviewPlan, out *api.FirstGitPreview) {
	out.NextActions = firstGitActions(*out)
	if p.PR != 0 || !out.HasExactPreviewProof() || out.Proof == nil {
		return
	}
	withhold := func(operation string, err error) {
		if err != nil {
			logCustomerFailure(s.log, operation, err)
		}
		out.NextActions = withoutFirstGitProductionActions(out.NextActions)
	}
	ctx := r.Context()
	app, err := s.store.AppByID(ctx, p.parentID().String())
	if err != nil && !errors.Is(err, state.ErrNotFound) {
		withhold("recover first production app", err)
		return
	}
	if !p.matchesProductionAppIdentity(app) {
		return
	}
	if _, problem := appaccess.AuthorizeRoute(r, s.store, nil, acct, app, "POST /v1/apps/{slug}/deployments/source-ref"); problem != nil {
		// This caller cannot deploy production, and a stage may already exist.
		withhold("", nil)
		return
	}
	dep, problem := s.firstGitProductionDeployment(ctx, p, app)
	if problem != nil {
		withhold("recover first production stage", problem)
		return
	}
	if dep.ID == "" || dep.DeletedAt != nil {
		return
	}
	a, err := dep.FirstGitActivation()
	if err != nil {
		withhold("recover first production activation", err)
		return
	}
	action := api.FirstGitNextAction{ID: "resume_stage", Label: "Resume production staging", DeploymentID: dep.ID, Actor: "client", Tool: "gregale_continue_first_git_preview", TrafficEffect: "none", Arguments: map[string]bool{"stage_production": true}}
	if a.Status != "" {
		for _, route := range []string{"PATCH /v1/apps/{slug}", "PATCH /v1/deployments/{id}/traffic"} {
			if _, problem := appaccess.AuthorizeRoute(r, s.store, nil, acct, app, route); problem != nil {
				// Activation exists but this caller cannot change traffic:
				// never offer a fresh stage in its place.
				withhold("", nil)
				return
			}
		}
		action.ID, action.Label, action.Arguments = "resume_activation", "Resume production activation", map[string]bool{"activate_production": true}
	}
	out.NextActions = []api.FirstGitNextAction{action}
}

func withoutFirstGitProductionActions(actions []api.FirstGitNextAction) []api.FirstGitNextAction {
	kept := []api.FirstGitNextAction{}
	for _, action := range actions {
		if action.ID != "review_production" && action.ID != "review_activation" {
			kept = append(kept, action)
		}
	}
	return kept
}
