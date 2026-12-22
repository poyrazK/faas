package unfinished

import (
	"fmt"
	"time"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/state"
)

// FailedPromotionWindow is how long a failed environment promotion stays
// listed when nothing newer replaced it (ADR-20261219224215 amendment 1).
const FailedPromotionWindow = 7 * 24 * time.Hour

// ReleaseApprover says whether the caller may decide a waiting release and,
// when not, who can.
type ReleaseApprover struct {
	// CanDecide is true when the caller's role may decide and the caller
	// is not the deployer the policy refuses.
	CanDecide bool
	// Who names the people who can decide, such as "an admin".
	Who string
	// URL is the approval page. Approving always happens there, signed in.
	URL string
}

// ReleaseApproval reports a release waiting for approval. One the caller
// may decide continues with approve; any other waits for the people named.
func ReleaseApproval(status api.ReleaseApprovalStatus, approver ReleaseApprover, now time.Time) (api.UnfinishedItem, bool) {
	if status.State != api.ReleaseApprovalStateWaiting {
		return api.UnfinishedItem{}, false
	}
	updated := parseTime(status.WaitingSince, now)
	item := api.UnfinishedItem{
		Kind: api.UnfinishedKindReleaseApproval, DeploymentID: status.DeploymentID, App: status.App,
		Status: status.State, UpdatedAt: updated,
		Summary: fmt.Sprintf("Release %s of %s is waiting for %s", shortID(status.DeploymentID), status.App, approvalsWanted(status.Remaining())),
	}
	if status.BeforeReleaseCommand {
		item.Summary += " before its release command"
	}
	if at, err := time.Parse(time.RFC3339, status.ExpiresAt); err == nil {
		at = at.UTC()
		item.Next.ExpiresAt = &at
	}
	if approver.CanDecide {
		item.Next.Action, item.Next.Label, item.Next.URL = api.UnfinishedActionApprove, "Approve or reject the release", approver.URL
		item.Next.RequiresApproval = true
		return item, true
	}
	who := approver.Who
	if who == "" {
		who = "another approver"
	}
	item.Next.Action, item.Next.Label, item.Next.URL = api.UnfinishedActionWait, "Waiting for "+who+" to approve", approver.URL
	return item, true
}

func approvalsWanted(n int) string {
	if n == 1 {
		return "1 more approval"
	}
	if n <= 0 {
		return "approval"
	}
	return fmt.Sprintf("%d more approvals", n)
}

// EnvironmentPromotion reports the newest promotion into one project
// environment when it is still running, failed recently, or succeeded but
// is still being verified. An older promotion into the same environment is
// history: pass only the newest.
func EnvironmentPromotion(p state.ProjectEnvironmentPromotion, now time.Time) (api.UnfinishedItem, bool) {
	route := p.FromEnvironment + " → " + p.ToEnvironment
	item := api.UnfinishedItem{
		Kind: api.UnfinishedKindEnvironmentPromotion, ID: p.ID, Project: p.ProjectSlug, Environment: p.ToEnvironment,
		Status: p.Status, UpdatedAt: p.UpdatedAt.UTC(),
	}
	if item.UpdatedAt.IsZero() {
		item.UpdatedAt = p.CreatedAt.UTC()
	}
	inspect := api.UnfinishedNext{Action: api.UnfinishedActionInspect, Label: "Inspect the promotion"}
	switch {
	case p.RollbackStatus == "rollback_failed":
		item.Status = "rollback_failed"
		item.Summary = fmt.Sprintf("Promotion %s of %s could not roll back", route, p.ProjectSlug)
		item.Next = inspect
	case p.Status == "running" && p.RollbackStatus == "rolling_back":
		item.Status = "rolling_back"
		item.Summary = fmt.Sprintf("Promotion %s of %s is rolling back", route, p.ProjectSlug)
		item.Next = api.UnfinishedNext{Action: api.UnfinishedActionWait, Label: "Wait for the rollback to finish"}
	case p.Status == "running" && now.Sub(p.CreatedAt) > StuckAfter:
		item.Summary = fmt.Sprintf("Promotion %s of %s has been running since %s", route, p.ProjectSlug, p.CreatedAt.UTC().Format(time.RFC3339))
		item.Next = inspect
	case p.Status == "running":
		item.Summary = fmt.Sprintf("Promotion %s of %s is running", route, p.ProjectSlug)
		item.Next = api.UnfinishedNext{Action: api.UnfinishedActionWait, Label: "Wait for the promotion to finish"}
	case p.Status == "failed" && now.Sub(item.UpdatedAt) <= FailedPromotionWindow:
		item.Summary = fmt.Sprintf("Promotion %s of %s failed", route, p.ProjectSlug)
		if p.RollbackStatus == "rolled_back" {
			item.Summary += " and was rolled back"
		}
		item.Next = api.UnfinishedNext{Action: api.UnfinishedActionInspect, Label: "Inspect the failure, then promote again"}
	case p.Status == "succeeded" && (p.VerificationStatus == "pending" || p.VerificationStatus == "verifying"):
		item.Status = "verifying"
		item.Summary = fmt.Sprintf("Promotion %s of %s is being verified", route, p.ProjectSlug)
		item.Next = api.UnfinishedNext{Action: api.UnfinishedActionWait, Label: "Wait for verification"}
	case p.Status == "succeeded" && p.VerificationStatus == "failed" && now.Sub(item.UpdatedAt) <= FailedPromotionWindow:
		item.Status = "verification_failed"
		item.Summary = fmt.Sprintf("Promotion %s of %s failed verification", route, p.ProjectSlug)
		item.Next = inspect
	default:
		return api.UnfinishedItem{}, false
	}
	return item, true
}

// AgentApproval reports a pending agent action. A person who may decide
// it continues with approve; the agent that asked waits for that person.
func AgentApproval(a api.AgentApprovalResponse, asAgent bool, now time.Time) (api.UnfinishedItem, bool) {
	if a.Status != "pending" {
		return api.UnfinishedItem{}, false
	}
	expires := parseTime(a.ExpiresAt, time.Time{})
	if !expires.IsZero() && !expires.After(now) {
		return api.UnfinishedItem{}, false
	}
	agent := a.Agent
	if agent == "" {
		agent = "An agent"
	}
	item := api.UnfinishedItem{
		Kind: api.UnfinishedKindAgentApproval, ID: a.ID, Status: a.Status, UpdatedAt: parseTime(a.CreatedAt, now),
		Summary: fmt.Sprintf("%s asks to %s %s (%s)", agent, a.Method, a.Path, a.Category),
		Next:    api.UnfinishedNext{Action: api.UnfinishedActionApprove, Label: "Approve or deny the request", URL: a.ReviewURL, RequiresApproval: true},
	}
	if !expires.IsZero() {
		item.Next.ExpiresAt = &expires
	}
	if asAgent {
		item.Summary = fmt.Sprintf("Request to %s %s (%s) waits for a person", a.Method, a.Path, a.Category)
		item.Next.Action, item.Next.Label, item.Next.RequiresApproval = api.UnfinishedActionWait, "Waiting for a person to approve", false
	}
	return item, true
}

// ScheduledRelease reports a release scheduled for later, or one whose
// schedule could not start it.
func ScheduledRelease(s api.ScheduledRelease, now time.Time) (api.UnfinishedItem, bool) {
	item := api.UnfinishedItem{
		Kind: api.UnfinishedKindScheduledRelease, ID: s.ID, DeploymentID: s.DeploymentID, App: s.App,
		Status: s.State, UpdatedAt: parseTime(s.UpdatedAt, now),
	}
	switch s.State {
	case api.ScheduledReleaseStatePending:
		item.Summary = fmt.Sprintf("Release %s of %s is scheduled for %s", shortID(s.DeploymentID), s.App, s.ReleaseAt)
		item.Next = api.UnfinishedNext{Action: api.UnfinishedActionWait, Label: "Starts at " + s.ReleaseAt + "; cancel it to release sooner"}
	case api.ScheduledReleaseStateBlocked:
		item.Summary = fmt.Sprintf("Scheduled release %s of %s could not start", shortID(s.DeploymentID), s.App)
		if s.OutcomeDetail != "" {
			item.Summary += ": " + s.OutcomeDetail
		}
		item.Next = api.UnfinishedNext{Action: api.UnfinishedActionInspect, Label: "Inspect the schedule"}
	default:
		return api.UnfinishedItem{}, false
	}
	return item, true
}

func parseTime(value string, fallback time.Time) time.Time {
	at, err := time.Parse(time.RFC3339, value)
	if err != nil {
		return fallback.UTC()
	}
	return at.UTC()
}
