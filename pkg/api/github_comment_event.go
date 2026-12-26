package api

import (
	"fmt"
	"strings"
)

// GitHubPullRequestCommentEventType is the gregale.github event of a comment
// that asks an agent for something: "@gregale <agent> <request>" on an open
// pull request, written by a person who may push to the repository
// (ADR-20261225190000). githubd checks that person before it publishes.
const GitHubPullRequestCommentEventType = "pull_request_comment.created"

// GitHubCommentMention starts a comment that is for Gregale.
const GitHubCommentMention = "@gregale"

// GitHubCommentRepairCommand is the word after the mention that asks for a
// repair instead of an agent, so no agent with that name takes comments.
const GitHubCommentRepairCommand = "repair"

// GitHubPullRequestCommentEvent is the data of that event.
type GitHubPullRequestCommentEvent struct {
	InstallationID int64                  `json:"installation_id"`
	Repository     GitHubEventRepository  `json:"repository"`
	PullRequest    GitHubEventPullRequest `json:"pull_request"`
	Comment        GitHubEventComment     `json:"comment"`
}

// GitHubEventComment is what a person asked an agent.
type GitHubEventComment struct {
	ID     int64  `json:"id"`
	Author string `json:"author"`
	Agent  string `json:"agent"`
	// Request is the comment after the agent's name.
	Request string `json:"request"`
}

// Validate bounds every field apid publishes.
func (e GitHubPullRequestCommentEvent) Validate() error {
	c := e.Comment
	switch {
	case c.ID <= 0 || c.Author == "" || !gitHubEventText(c.Author, gitHubEventNameMaxBytes):
		return fmt.Errorf("%w: comment needs an id and an author", ErrGitHubEventInvalid)
	case !workflowAgentName.MatchString(c.Agent) || c.Agent == GitHubCommentRepairCommand:
		return fmt.Errorf("%w: comment.agent must name an agent", ErrGitHubEventInvalid)
	case strings.TrimSpace(c.Request) == "" || !gitHubEventText(c.Request, GitHubEventRequestMaxBytes):
		return fmt.Errorf("%w: comment.request must be UTF-8 text of 1 to %d bytes", ErrGitHubEventInvalid, GitHubEventRequestMaxBytes)
	case e.PullRequest.State != "open":
		return fmt.Errorf("%w: the pull request is not open", ErrGitHubEventInvalid)
	}
	return GitHubPullRequestEvent{InstallationID: e.InstallationID, Repository: e.Repository, PullRequest: e.PullRequest}.validate()
}

// ParseGitHubAgentComment reads "@gregale <agent> <request>". The request may
// go on over more lines. It reports false for any other comment, and for one
// that asks an agent nothing.
func ParseGitHubAgentComment(body string) (agent, request string, ok bool) {
	word := func(s string) (string, string) {
		s = strings.TrimSpace(s)
		if i := strings.IndexAny(s, " \t\r\n"); i >= 0 {
			return s[:i], strings.TrimSpace(s[i:])
		}
		return s, ""
	}
	mention, rest := word(body)
	if !strings.EqualFold(mention, GitHubCommentMention) {
		return "", "", false
	}
	agent, request = word(rest)
	if request == "" || agent == GitHubCommentRepairCommand || !workflowAgentName.MatchString(agent) {
		return "", "", false
	}
	return agent, request, true
}
