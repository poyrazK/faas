package apidserver

import (
	"context"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/apid/releasecause"
	"github.com/onebox-faas/faas/pkg/githubdgrpc"
	"github.com/onebox-faas/faas/pkg/state"
)

// ReleaseCausePullRequest is what the daemon was asked to open.
type ReleaseCausePullRequest struct {
	Target githubdgrpc.AgentTarget
	Draft  githubdgrpc.AgentPullRequest
}

type releaseCauseGithubd struct {
	releaseNotesGithubd
	opened *ReleaseCausePullRequest
	err    *error
}

func (f releaseCauseGithubd) OpenAgentPullRequest(_ context.Context, t githubdgrpc.AgentTarget, pr githubdgrpc.AgentPullRequest) (githubdgrpc.AgentResult, error) {
	f.opened.Target, f.opened.Draft = t, pr
	return githubdgrpc.AgentResult{ID: 130, URL: "https://github.com/acme/shop/pull/130"}, *f.err
}

func (releaseCauseGithubd) CreateAgentReview(context.Context, githubdgrpc.AgentTarget, api.AgentReview) (githubdgrpc.AgentResult, error) {
	panic("not used")
}

func (releaseCauseGithubd) WriteAgentCheck(context.Context, githubdgrpc.AgentTarget, string, api.AgentCheck) (githubdgrpc.AgentResult, error) {
	panic("not used")
}

// SetReleaseCauseGitHub answers the repository reads with gh. What is opened
// lands in opened; refuse is the daemon's error.
func SetReleaseCauseGitHub(e TestEnv, gh releasecause.GitHub, opened *ReleaseCausePullRequest, refuse *error) {
	e.s.githubd, e.s.releaseCauseGitHub = releaseCauseGithubd{opened: opened, err: refuse}, &gh
}

// SetReleaseCauseStore replaces the server's store.
func SetReleaseCauseStore(e TestEnv, store state.Store) { e.s.store = store }
