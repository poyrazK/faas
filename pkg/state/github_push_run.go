package state

import (
	"fmt"

	"github.com/onebox-faas/faas/pkg/api"
)

// GitHubPushRunIdentity is provenance from a verified GitHub push token.
// It carries no bearer or installation credential.
type GitHubPushRunIdentity struct {
	RepositoryID   int64  `json:"repository_id"`
	RunID          int64  `json:"run_id"`
	Attempt        int64  `json:"attempt"`
	Branch         string `json:"branch"`
	Commit         string `json:"commit_sha"`
	CIRunID        int64  `json:"ci_run_id,omitempty"`
	CIAttempt      int64  `json:"ci_attempt,omitempty"`
	CIWorkflow     string `json:"ci_workflow,omitempty"`
	DeployWorkflow string `json:"deploy_workflow,omitempty"`
}

func (r GitHubPushRunIdentity) Valid() bool {
	return r.RepositoryID > 0 && r.RunID > 0 && r.Attempt > 0 &&
		(r.CIRunID == 0 && r.CIAttempt == 0 || r.IsCIGated()) &&
		api.ValidGitHubPushBranch(r.Branch) && api.ValidSourceConfigurationCommit(r.Commit)
}

// OperationID lets submission and observation recover the same deployment
// and build even after the credential expires. The app is added by apidsource.
func (r GitHubPushRunIdentity) OperationID() string {
	if r.IsCIGated() {
		return fmt.Sprintf("github-ci-push:%d:%d:%d:%d:%d:%s:%s", r.RepositoryID, r.CIRunID, r.CIAttempt, r.RunID, r.Attempt, r.Commit, r.Branch)
	}
	return fmt.Sprintf("github-actions-push:%d:%d:%d:%s:%s", r.RepositoryID, r.RunID, r.Attempt, r.Commit, r.Branch)
}

func (r GitHubPushRunIdentity) IsCIGated() bool {
	return r.CIRunID > 0 && r.CIAttempt > 0
}
