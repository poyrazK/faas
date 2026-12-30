package releasenotes

import (
	"fmt"
	"slices"
	"time"

	"github.com/onebox-faas/faas/pkg/alertchannels"
	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/safetext"
	"github.com/onebox-faas/faas/pkg/state"
)

// GitHubUnavailable is the note of commits that may be readable later.
const GitHubUnavailable = "GitHub could not be read; try again in a moment"

// githubUnread replaces GitHubUnavailable in notes that are already sent.
const githubUnread = "GitHub could not be read"

// Final is the notes as they are sent: nobody can try a message again.
func Final(notes api.ReleaseNotes) api.ReleaseNotes {
	if notes.CommitsNote == GitHubUnavailable {
		notes.CommitsNote = githubUnread
	}
	return notes
}

// RetryAt is when a release whose commits GitHub did not give is tried again;
// after the last try its notes go out without them.
func RetryAt(notes api.ReleaseNotes, attempts int, now time.Time) (time.Time, bool) {
	if notes.CommitsNote != GitHubUnavailable || attempts >= api.ReleaseNotesSendAttemptsMax {
		return time.Time{}, false
	}
	return now.Add(time.Minute << max(attempts-1, 0)), true
}

// RetryFailedAt is when notes that could not be written are tried again, and
// false after the last try.
func RetryFailedAt(attempts int, now time.Time) (time.Time, bool) {
	if attempts >= api.ReleaseNotesSendFailuresMax {
		return time.Time{}, false
	}
	return now.Add(min(time.Minute<<max(attempts-1, 0), time.Hour)), true
}

// Notice is the notes for a Slack or email channel.
func Notice(notes api.ReleaseNotes, app state.App, d state.Deployment, link string) alertchannels.ReleaseNotice {
	out := alertchannels.ReleaseNoticeNotes{Removed: len(notes.RemovedCommits), CompareURL: notes.Changes.Code.CompareURL}
	if !notes.CommitsKnown {
		out.Unknown = notes.CommitsNote
	}
	if notes.Summary != nil && notes.Summary.State == api.ReleaseNotesSummaryReady {
		out.Summary = safetext.Truncate(notes.Summary.Text, api.ReleaseNotesNoticeSummaryMaxBytes)
	}
	add := func(text, author string) {
		if author != "" {
			text += " (" + author + ")"
		}
		out.Items = append(out.Items, text)
	}
	for _, p := range notes.PullRequests {
		add(fmt.Sprintf("#%d %s", p.Number, safetext.Truncate(p.Title, api.ReleaseNotesNoticeItemMaxBytes)), safetext.Truncate(p.Author, 40))
	}
	for _, c := range notes.Commits {
		if c.PullRequest == 0 {
			add(c.SHA[:min(7, len(c.SHA))]+" "+safetext.Truncate(c.Subject, api.ReleaseNotesNoticeItemMaxBytes), safetext.Truncate(c.Author, 40))
		}
	}
	out.More = max(0, len(out.Items)-api.ReleaseNotesNoticeItemsMax) + max(0, notes.TotalCommits-len(notes.Commits))
	out.Items = out.Items[:min(len(out.Items), api.ReleaseNotesNoticeItemsMax)]
	return alertchannels.ReleaseNotice{Event: alertchannels.EventReleaseNotes, App: app.Slug, DeploymentID: d.ID, Revision: d.Revision,
		DeployedBy: safetext.Truncate(d.DeployedBy, 320), Changes: safetext.Truncate(notes.Changes.Summary, api.ReleaseNotesNoticeChangesMaxBytes),
		ReviewURL: link, Notes: &out}
}

// WebhookPayload is the notes for a webhook, with at most
// api.ReleaseNotesWebhookCommitsMax commits.
func WebhookPayload(notes api.ReleaseNotes, app state.App, d state.Deployment) api.ReleaseNotesReadyWebhookPayload {
	const limit = api.ReleaseNotesWebhookCommitsMax
	notes.Commits = slices.Clone(notes.Commits[:min(len(notes.Commits), limit)])
	notes.RemovedCommits = slices.Clone(notes.RemovedCommits[:min(len(notes.RemovedCommits), limit)])
	notes.PullRequests = slices.Clone(notes.PullRequests[:min(len(notes.PullRequests), limit)])
	out := api.ReleaseNotesReadyWebhookPayload{AppID: app.ID, App: app.Slug, DeploymentID: d.ID, Revision: d.Revision, Commit: d.CommitSHA,
		CommitsKnown: notes.CommitsKnown, CommitsNote: notes.CommitsNote, TotalCommits: notes.TotalCommits, Commits: notes.Commits,
		RemovedCommits: notes.RemovedCommits, PullRequests: notes.PullRequests, Authors: notes.Authors, Changes: notes.Changes.Summary,
		CompareURL: notes.Changes.Code.CompareURL, Markdown: notes.Markdown()}
	if from := notes.Changes.From; from != nil {
		out.PreviousDeploymentID, out.PreviousRevision = from.DeploymentID, from.Revision
	}
	if notes.Summary != nil && notes.Summary.State == api.ReleaseNotesSummaryReady {
		out.Summary = notes.Summary.Text
	}
	return out
}
