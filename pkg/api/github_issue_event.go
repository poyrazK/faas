package api

import (
	"fmt"
	"maps"
	"slices"
	"strings"
)

// GitHub issue and push events (ADR-20261231160000 §5). They are published
// only when a workflow of the account starts from them.

// GitHubIssueEventPrefix starts the type of an issue's event: issues.<action>.
const GitHubIssueEventPrefix = "issues."

var gitHubIssueEventActions = map[string]bool{"opened": true, "reopened": true, "labeled": true}

// GitHubIssueEventAction reports whether an issues action is published.
func GitHubIssueEventAction(action string) bool { return gitHubIssueEventActions[action] }

// GitHubIssueEventActions lists the published issues actions.
func GitHubIssueEventActions() []string { return slices.Sorted(maps.Keys(gitHubIssueEventActions)) }

// GitHubIssueEvent is the data of a gregale.github event of type
// issues.<action>.
type GitHubIssueEvent struct {
	Action         string                `json:"action"`
	InstallationID int64                 `json:"installation_id"`
	Repository     GitHubEventRepository `json:"repository"`
	Issue          GitHubEventIssue      `json:"issue"`
	// NewLabels are the labels this event brought: the added one for
	// labeled, else all of the issue's.
	NewLabels []string `json:"new_labels,omitempty"`
	// ByMember is true when someone with a role in the repository did this:
	// they opened the issue, or are a person who labeled someone else's, which
	// needs triage access.
	ByMember bool   `json:"by_member"`
	Sender   string `json:"sender,omitempty"`
}

// GitHubEventIssue is the issue. Body is cut to GitHubEventRequestMaxBytes.
type GitHubEventIssue struct {
	Number int      `json:"number"`
	Title  string   `json:"title"`
	Body   string   `json:"body"`
	State  string   `json:"state"`
	Author string   `json:"author"`
	Labels []string `json:"labels,omitempty"`
	URL    string   `json:"url,omitempty"`
}

// Type is the event's type: issues.<action>.
func (e GitHubIssueEvent) Type() string { return GitHubIssueEventPrefix + e.Action }

// Validate bounds every field apid publishes.
func (e GitHubIssueEvent) Validate() error {
	invalid := func(why string) error { return fmt.Errorf("%w: %s", ErrGitHubEventInvalid, why) }
	issue := e.Issue
	switch {
	case !GitHubIssueEventAction(e.Action):
		return invalid("unsupported issues action")
	case e.InstallationID <= 0:
		return invalid("installation_id is required")
	case !validAgentRepository(e.Repository.FullName) || e.Repository.ID <= 0:
		return invalid("repository needs an ID and owner/name")
	case e.Repository.DefaultBranch == "":
		return invalid("repository.default_branch is required")
	case issue.Number <= 0:
		return invalid("issue.number is required")
	case issue.State != "open" && issue.State != "closed":
		return invalid("issue.state must be open or closed")
	case issue.URL != "" && (len(issue.URL) > gitHubEventURLMaxBytes || !strings.HasPrefix(issue.URL, "https://")):
		return invalid("issue.url must be an https URL")
	case len(issue.Labels) > GitHubEventLabelsMax || len(e.NewLabels) > GitHubEventLabelsMax:
		return invalid(fmt.Sprintf("at most %d labels", GitHubEventLabelsMax))
	case !gitHubEventText(issue.Title, GitHubEventTitleMaxBytes) || !gitHubEventText(issue.Body, GitHubEventRequestMaxBytes):
		return invalid("issue.title and issue.body must be bounded UTF-8 text")
	}
	for _, label := range slices.Concat(issue.Labels, e.NewLabels) {
		if label == "" || !gitHubEventText(label, GitHubEventLabelMaxBytes) {
			return invalid(fmt.Sprintf("labels must be UTF-8 text of at most %d bytes", GitHubEventLabelMaxBytes))
		}
	}
	for _, name := range []string{e.Repository.DefaultBranch, issue.Author, e.Sender} {
		if !gitHubEventText(name, gitHubEventNameMaxBytes) {
			return invalid(fmt.Sprintf("names must be UTF-8 text of at most %d bytes", gitHubEventNameMaxBytes))
		}
	}
	return nil
}
