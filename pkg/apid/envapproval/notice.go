package envapproval

import (
	"encoding/json"
	"fmt"
	"time"

	"github.com/onebox-faas/faas/pkg/alertchannels"
	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/state"
)

// Events maps a held change's outbox event to the channel event meterd
// renders.
var Events = map[string]string{
	state.ReleaseApprovalEventEnvironmentChangeRequested: alertchannels.EventEnvironmentChangeRequested,
	state.ReleaseApprovalEventEnvironmentChangeApproved:  alertchannels.EventEnvironmentChangeApproved,
	state.ReleaseApprovalEventEnvironmentChangeRejected:  alertchannels.EventEnvironmentChangeRejected,
	state.ReleaseApprovalEventEnvironmentChangeExpired:   alertchannels.EventEnvironmentChangeExpired,
}

// Notice is the channel message for a held change's event. actor and
// comment describe a decision.
func Notice(v api.EnvironmentChange, event, actor, comment string) alertchannels.ReleaseNotice {
	n := alertchannels.ReleaseNotice{
		Event: Events[event], App: v.App, DeploymentID: v.Deployment, DeployedBy: v.RequestedBy,
		Actor: actor, Comment: comment, ReviewURL: v.URL, Project: v.Project, Environment: v.Environment,
	}
	var summary DeploySummary
	if json.Unmarshal(v.Summary, &summary) == nil {
		n.Commit = summary.CommitSHA
	}
	if event == state.ReleaseApprovalEventEnvironmentChangeRequested {
		n.ExpiresAt = v.ExpiresAt.UTC().Format(time.RFC3339)
	}
	return n
}

// OutcomeMail is the mail telling a held change's requester how it ended;
// ok is false for an event the requester is not mailed about.
func OutcomeMail(v api.EnvironmentChange, event, actor, comment string) (subject, body string, ok bool) {
	where := fmt.Sprintf("%s in the %s environment of project %s", v.App, v.Environment, v.Project)
	var outcome string
	switch event {
	case state.ReleaseApprovalEventEnvironmentChangeApproved:
		subject = "Approved: " + v.App + " in " + v.Environment
		outcome = fmt.Sprintf("%s approved your release of %s. The approver usually starts it at once; if not, start it with `gregale release traffic promote --release %s`.",
			actor, where, v.Deployment)
	case state.ReleaseApprovalEventEnvironmentChangeRejected:
		subject = "Rejected: " + v.App + " in " + v.Environment
		outcome = fmt.Sprintf("%s rejected your release of %s. It stays staged without traffic.", actor, where)
	case state.ReleaseApprovalEventEnvironmentChangeExpired:
		subject = "Approval timed out: " + v.App + " in " + v.Environment
		outcome = fmt.Sprintf("Nobody decided your release of %s in time. It stays staged without traffic; deploy again to ask for approval.", where)
	default:
		return "", "", false
	}
	body = outcome + "\n"
	if comment != "" {
		body += "\nComment: " + comment + "\n"
	}
	if v.URL != "" {
		body += "\nThe change: " + v.URL + "\n"
	}
	body += "\nYou receive this because you asked for this release.\n"
	return "[Gregale] " + subject, body, true
}
