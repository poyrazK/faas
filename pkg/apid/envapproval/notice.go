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
		Event: Events[event], App: v.App, DeploymentID: ChangeDeployment(v), DeployedBy: v.RequestedBy,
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

// ChangeDeployment is the release a held change is about: the staged
// release of a deploy, the target of a rollback.
func ChangeDeployment(v api.EnvironmentChange) string {
	if v.Deployment != "" {
		return v.Deployment
	}
	return v.RollbackTo
}

// OutcomeMail is the mail telling a held change's requester how it ended;
// ok is false for an event the requester is not mailed about.
func OutcomeMail(v api.EnvironmentChange, event, actor, comment string) (subject, body string, ok bool) {
	where := fmt.Sprintf("%s in the %s environment of project %s", v.App, v.Environment, v.Project)
	if v.Kind == string(state.EnvironmentChangeRollback) {
		return rollbackOutcomeMail(v, where, event, actor, comment)
	}
	if state.EnvironmentChangeKind(v.Kind).IsRequest() {
		return requestOutcomeMail(v, event, actor, comment)
	}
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
	return "[Gregale] " + subject, outcomeBody(v, outcome, comment, "this release"), true
}

func rollbackOutcomeMail(v api.EnvironmentChange, where, event, actor, comment string) (subject, body string, ok bool) {
	var outcome string
	switch event {
	case state.ReleaseApprovalEventEnvironmentChangeApproved:
		subject = "Rollback approved: " + v.App + " in " + v.Environment
		outcome = fmt.Sprintf("%s approved your rollback of %s. Run `gregale rollback %s --to %s` to apply it, once, while the release it replaces still serves; with --wait-for-approval the CLI already repeats it.",
			actor, where, v.App, v.RollbackTo)
	case state.ReleaseApprovalEventEnvironmentChangeRejected:
		subject = "Rollback rejected: " + v.App + " in " + v.Environment
		outcome = fmt.Sprintf("%s rejected your rollback of %s. The current release keeps serving.", actor, where)
	case state.ReleaseApprovalEventEnvironmentChangeExpired:
		subject = "Rollback approval timed out: " + v.App + " in " + v.Environment
		outcome = fmt.Sprintf("Nobody decided your rollback of %s in time. The current release keeps serving; roll back again to ask for approval.", where)
	default:
		return "", "", false
	}
	return "[Gregale] " + subject, outcomeBody(v, outcome, comment, "this rollback"), true
}

func requestOutcomeMail(v api.EnvironmentChange, event, actor, comment string) (subject, body string, ok bool) {
	where := fmt.Sprintf("the %s environment of project %s", v.Environment, v.Project)
	var outcome string
	switch event {
	case state.ReleaseApprovalEventEnvironmentChangeApproved:
		subject = "Change approved in " + v.Environment
		outcome = fmt.Sprintf("%s approved your %s change in %s. Repeat the same command to apply it; with --wait-for-approval the CLI already repeats it.", actor, v.Kind, where)
	case state.ReleaseApprovalEventEnvironmentChangeRejected:
		subject = "Change rejected in " + v.Environment
		outcome = fmt.Sprintf("%s rejected your %s change in %s. Nothing changed.", actor, v.Kind, where)
	case state.ReleaseApprovalEventEnvironmentChangeExpired:
		subject = "Change approval timed out in " + v.Environment
		outcome = fmt.Sprintf("Nobody decided your %s change in %s in time. Nothing changed; run the command again to ask anew.", v.Kind, where)
	default:
		return "", "", false
	}
	return "[Gregale] " + subject, outcomeBody(v, outcome, comment, "this change"), true
}

func outcomeBody(v api.EnvironmentChange, outcome, comment, what string) string {
	body := outcome + "\n"
	if comment != "" {
		body += "\nComment: " + comment + "\n"
	}
	if v.URL != "" {
		body += "\nThe change: " + v.URL + "\n"
	}
	return body + "\nYou receive this because you asked for " + what + ".\n"
}
