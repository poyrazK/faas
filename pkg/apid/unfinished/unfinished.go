// Package unfinished decides which deploy flows are still in progress and
// which step continues each one (ADR-20261219224215). It holds the rules
// only: apidserver reads the state each flow's own handler reads and passes
// it here, so the list and the flows never disagree about what comes next.
package unfinished

import (
	"cmp"
	"fmt"
	"slices"
	"time"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/state"
)

// StuckAfter is how long a release may stay before live and still be
// reported as one to wait for. Builds stop at 15 minutes (ADR-791), so an
// older one is stuck: the next step is to inspect it.
const StuckAfter = time.Hour

// firstGitActions maps a first Git preview's next action IDs to the
// unfinished action enum. IDs missing here end the flow: every remaining
// step (enable previews, track production, prepare production) is optional.
var firstGitActions = map[string]string{
	"deploy_preview":        api.UnfinishedActionApply,
	"retry_submission":      api.UnfinishedActionApply,
	"prepare_configuration": api.UnfinishedActionReview,
	"configure_secret":      api.UnfinishedActionReview,
	"resolve_quota":         api.UnfinishedActionReview,
	"review_source":         api.UnfinishedActionReview,
	"verify":                api.UnfinishedActionVerify,
	"stage_production":      api.UnfinishedActionStageProduction,
	"resume_stage":          api.UnfinishedActionStageProduction,
	"review_activation":     api.UnfinishedActionActivateProduction,
	"activate_production":   api.UnfinishedActionActivateProduction,
	"resume_activation":     api.UnfinishedActionActivateProduction,
	"inspect_release":       api.UnfinishedActionInspect,
}

// FirstGitPreview reports a first Git preview receipt, its next actions
// already derived, as an unfinished item. ok is false when the flow is done.
func FirstGitPreview(row api.FirstGitPreview, updated time.Time) (api.UnfinishedItem, bool) {
	if row.OperationID == "" || len(row.NextActions) == 0 {
		return api.UnfinishedItem{}, false
	}
	step := row.NextActions[0]
	action, ok := firstGitActions[step.ID]
	// A verified preview whose source moved on is done; reviewing the new
	// head is a new deploy, not a step left over from this one.
	if !ok || row.Verified && action == api.UnfinishedActionReview {
		return api.UnfinishedItem{}, false
	}
	deployment := row.DeploymentID
	if step.DeploymentID != "" {
		deployment = step.DeploymentID
	}
	status := row.Status
	if row.Activation != nil {
		// An activation receipt carries the activation's status.
		status = "activation_" + row.Status
	}
	return api.UnfinishedItem{
		Kind:         api.UnfinishedKindFirstGitPreview,
		OperationID:  row.OperationID,
		DeploymentID: deployment,
		App:          row.App,
		Status:       status,
		UpdatedAt:    updated.UTC(),
		Summary:      fmt.Sprintf("First Git deploy of %s: %s", firstGitSource(row), lowerFirst(step.Label)),
		Next: api.UnfinishedNext{
			Action:           action,
			Label:            step.Label,
			Arguments:        step.Arguments,
			RequiresApproval: step.RequiresApproval,
			ExpiresAt:        step.ExpiresAt,
		},
	}, true
}

// Release reports a deployment that has not reached live yet. ok is false
// for live, terminal, deleted or held deployments: a held candidate waits
// for its environment review, which is its own flow.
func Release(d state.Deployment, app string, now time.Time) (api.UnfinishedItem, bool) {
	switch d.Status {
	case state.DeployPending, state.DeployBuilding, state.DeployImaging, state.DeploySnapshotting:
	default:
		return api.UnfinishedItem{}, false
	}
	if d.DeletedAt != nil || d.EnvironmentWorkloadHeld() {
		return api.UnfinishedItem{}, false
	}
	item := api.UnfinishedItem{
		Kind:         api.UnfinishedKindRelease,
		DeploymentID: d.ID,
		App:          app,
		Status:       string(d.Status),
		UpdatedAt:    d.CreatedAt.UTC(),
		Summary:      fmt.Sprintf("Release %s of %s is %s", shortID(d.ID), app, d.Status),
		Next:         api.UnfinishedNext{Action: api.UnfinishedActionWait, Label: "Wait for the release to go live"},
	}
	switch {
	case d.ParkedReason != "":
		item.Status = "parked"
		item.Summary = fmt.Sprintf("Release %s of %s is parked: %s", shortID(d.ID), app, d.ParkedReason)
		item.Next = api.UnfinishedNext{Action: api.UnfinishedActionInspect, Label: "Inspect the parked release"}
	case now.Sub(d.CreatedAt) > StuckAfter:
		item.Summary = fmt.Sprintf("Release %s of %s has been %s since %s", shortID(d.ID), app, d.Status, d.CreatedAt.UTC().Format(time.RFC3339))
		item.Next = api.UnfinishedNext{Action: api.UnfinishedActionInspect, Label: "Inspect the release"}
	}
	return item, true
}

// Assemble orders items newest first, drops a release that a first Git
// preview item already covers, and caps the list at limit.
func Assemble(items []api.UnfinishedItem, limit int) api.UnfinishedWork {
	covered := map[string]bool{}
	for _, item := range items {
		if item.Kind == api.UnfinishedKindFirstGitPreview && item.DeploymentID != "" {
			covered[item.DeploymentID] = true
		}
	}
	out := api.UnfinishedWork{Items: []api.UnfinishedItem{}}
	for _, item := range items {
		if item.Kind == api.UnfinishedKindRelease && covered[item.DeploymentID] {
			continue
		}
		out.Items = append(out.Items, item)
	}
	slices.SortStableFunc(out.Items, func(a, b api.UnfinishedItem) int {
		if c := b.UpdatedAt.Compare(a.UpdatedAt); c != 0 {
			return c
		}
		return cmp.Or(cmp.Compare(a.Kind, b.Kind), cmp.Compare(a.OperationID+a.DeploymentID, b.OperationID+b.DeploymentID))
	})
	if limit > 0 && len(out.Items) > limit {
		out.Items, out.Truncated = out.Items[:limit], true
	}
	return out
}

func firstGitSource(row api.FirstGitPreview) string {
	source := row.RepositoryURL
	if row.PullRequest != "" {
		source = row.PullRequest
	}
	if row.SourceRoot != "" && row.SourceRoot != "." {
		source += " (" + row.SourceRoot + ")"
	}
	return source
}

func shortID(id string) string {
	if len(id) > 8 {
		return id[:8]
	}
	return id
}

func lowerFirst(s string) string {
	if s == "" || s[0] < 'A' || s[0] > 'Z' {
		return s
	}
	return string(s[0]+'a'-'A') + s[1:]
}
