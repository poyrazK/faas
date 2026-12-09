package oidc

import (
	"strconv"
	"strings"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/state"
)

func githubPushIdentity(claims Claims) state.GitHubPushRunIdentity {
	branch, ok := strings.CutPrefix(claims.Ref, "refs/heads/")
	if !ok || claims.WorkflowRef != claims.Repository+"/"+api.DefaultPreviewBrowserWorkflow+"@"+claims.Ref {
		return state.GitHubPushRunIdentity{}
	}
	repositoryID, repositoryErr := strconv.ParseInt(claims.RepositoryID, 10, 64)
	runID, runErr := strconv.ParseInt(claims.RunID, 10, 64)
	attempt, attemptErr := strconv.ParseInt(claims.RunAttempt, 10, 64)
	if repositoryErr != nil || runErr != nil || attemptErr != nil {
		return state.GitHubPushRunIdentity{}
	}
	identity := state.GitHubPushRunIdentity{RepositoryID: repositoryID, RunID: runID, Attempt: attempt, Branch: branch, Commit: claims.SHA}
	if !identity.Valid() {
		return state.GitHubPushRunIdentity{}
	}
	return identity
}
