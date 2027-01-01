package releasecause

import (
	"errors"
	"fmt"
	"net/http"
	"strings"

	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/apid/releasenotes"
	"github.com/onebox-faas/faas/pkg/githubd"
	"github.com/onebox-faas/faas/pkg/githubdgrpc"
	"github.com/onebox-faas/faas/pkg/safetext"
)

// PullRequest is the draft that undoes a change. Its branch is named for the
// commit, so asking twice finds the first one.
func PullRequest(r Release, change Change, revert githubd.Revert) githubdgrpc.AgentPullRequest {
	what := "commit " + change.Commit.SHA
	if change.Pull.Number != 0 {
		what = fmt.Sprintf("#%d", change.Pull.Number)
	}
	title := change.Commit.Subject
	if change.Pull.Title != "" {
		title = change.Pull.Title
	}
	release := r.To.ID
	if r.To.Revision > 0 {
		release = fmt.Sprintf("v%d", r.To.Revision)
	}
	body := fmt.Sprintf("Reverts %s, which the app `%s` released in %s.\n\n"+
		"**No tests were run.** Gregale put the changed files back to their earlier versions. Code written later may still need this change: review before you merge.\n\n"+
		"See why it was suspected: `gregale release cause %s --app %s`\n", what, r.App.Slug, release, release, r.App.Slug)
	return githubdgrpc.AgentPullRequest{Branch: "gregale/agent/revert-" + change.Commit.SHA[:min(12, len(change.Commit.SHA))], Base: revert.Branch, Draft: true,
		Title: safetext.Truncate(`Revert "`+title, api.AgentGitHubTitleMaxBytes-1) + `"`, Body: body, Files: revert.Files}
}

// Refused says why a change was not taken back.
func Refused(detail string) *api.Problem {
	return api.NewProblem(http.StatusConflict, api.CodeReleaseRevertRefused, "Change not reverted", detail)
}

// RevertProblem turns a failure to open the revert into the caller's answer.
func RevertProblem(err error) *api.Problem {
	var conflict *githubd.RevertRefusedError
	switch {
	case errors.As(err, &conflict):
		detail := conflict.Reason
		if len(conflict.Conflicts) > 0 {
			detail += ". Gregale does not undo later work; revert it by hand"
		}
		return Refused(detail)
	case errors.Is(err, githubd.ErrAlreadyReverted):
		return Refused("the branch no longer has this change")
	case errors.Is(err, githubd.ErrRevertBranch):
		return Refused("the project's production branch does not exist on GitHub")
	case errors.Is(err, githubd.ErrCommitsNotFound):
		return Refused(releasenotes.CommitsGone)
	case errors.Is(err, ErrNotInRelease):
		return api.NewProblem(http.StatusNotFound, api.CodeReleaseRevertChange, "Not a change of this release",
			"commit_sha must be a full commit this release brought; `release-cause` and `release-notes` list them")
	}
	if st, ok := status.FromError(err); ok {
		switch st.Code() {
		case codes.NotFound, codes.InvalidArgument, codes.PermissionDenied, codes.FailedPrecondition:
			return Refused(strings.TrimPrefix(st.Message(), "githubd: "))
		case codes.Unimplemented:
			return api.ErrCapacity("draft pull requests are unavailable on this control-plane host")
		}
	}
	return api.NewProblem(http.StatusBadGateway, api.CodeReleaseRevertGitHub, "GitHub unavailable",
		"GitHub could not be reached. Try again; if it keeps failing, check that the Gregale GitHub App is still installed on the repository's owner")
}
