package api

import (
	"fmt"

	"github.com/google/uuid"
)

// GitHubCheckRerunEventType is the type githubd gives a request from GitHub to
// run Checks again. It is not published as a platform event.
const GitHubCheckRerunEventType = "check.rerequested"

// GitHubPushEventType is the type githubd gives a push to a branch. Like a
// re-run it only reaches sandbox jobs and is not published.
const GitHubPushEventType = "push"

// GitHubPushAutomationEventType is a push to a branch that workflows start
// from. It is published (ADR-20261231160000 §5).
const GitHubPushAutomationEventType = "push.created"

// GitHubPushEvent names a branch's new head commit.
type GitHubPushEvent struct {
	InstallationID int64                 `json:"installation_id"`
	Repository     GitHubEventRepository `json:"repository"`
	Branch         string                `json:"branch"`
	HeadSHA        string                `json:"head_sha"`
}

func (e GitHubPushEvent) Validate() error {
	invalid := func(why string) error { return fmt.Errorf("%w: %s", ErrGitHubEventInvalid, why) }
	switch {
	case e.InstallationID <= 0:
		return invalid("installation_id is required")
	case !validAgentRepository(e.Repository.FullName) || e.Repository.ID <= 0:
		return invalid("repository needs an ID and owner/name")
	case e.Branch == "" || !gitHubEventText(e.Branch, gitHubEventNameMaxBytes):
		return invalid(fmt.Sprintf("branch must be UTF-8 text of at most %d bytes", gitHubEventNameMaxBytes))
	case !agentCommit.MatchString(e.HeadSHA):
		return invalid("head_sha must be a full commit SHA")
	}
	return nil
}

// GitHubCheckRerunEvent asks to run a commit's sandbox jobs again
// (ADR-20261223224611 §3): one Check's, or without RunID all of them.
type GitHubCheckRerunEvent struct {
	InstallationID int64                 `json:"installation_id"`
	Repository     GitHubEventRepository `json:"repository"`
	HeadSHA        string                `json:"head_sha"`
	RunID          string                `json:"run_id,omitempty"`
	CheckNumber    int                   `json:"check_number,omitempty"`
}

func (e GitHubCheckRerunEvent) Validate() error {
	invalid := func(why string) error { return fmt.Errorf("%w: %s", ErrGitHubEventInvalid, why) }
	switch {
	case e.InstallationID <= 0:
		return invalid("installation_id is required")
	case !validAgentRepository(e.Repository.FullName) || e.Repository.ID <= 0:
		return invalid("repository needs an ID and owner/name")
	case !agentCommit.MatchString(e.HeadSHA):
		return invalid("head_sha must be a full commit SHA")
	case (e.RunID != "") != (e.CheckNumber > 0) || e.CheckNumber < 0:
		return invalid("run_id and check_number go together")
	}
	if e.RunID != "" {
		if id, err := uuid.Parse(e.RunID); err != nil || id.String() != e.RunID {
			return invalid("run_id must be a lowercase GUID")
		}
	}
	return nil
}
