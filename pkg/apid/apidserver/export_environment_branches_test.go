package apidserver

import (
	"context"
	"net/http"
	"time"

	githubdpb "github.com/onebox-faas/faas/api/proto/onebox/faas/githubd/v1"
	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/managedpostgres"
	"github.com/onebox-faas/faas/pkg/state"
)

// ADR-20261031193635 environment branches, for package apidserver_test.

const RuntimeConfigEnvironmentBranches = runtimeConfigEnvironmentBranches

// RuntimeConfigEnvironmentBranchPRPreviews is the branch PR previews flag
// (ADR-20261113121342).
const RuntimeConfigEnvironmentBranchPRPreviews = runtimeConfigEnvironmentBranchPRPreviews

// EnsurePullRequestBranch is the bridge's branch preview call.
func (r *server) EnsurePullRequestBranch(ctx context.Context, accountID, projectID string, pullRequest int, expiresAt time.Time) (*githubdpb.EnsurePullRequestBranchResponse, error) {
	return r.ensurePullRequestBranch(ctx, pullRequestBranchRequest{accountID: accountID, projectID: projectID, pullRequest: pullRequest, expiresAt: expiresAt})
}

// ClosePullRequestBranch is the bridge's closed pull request call.
func (r *server) ClosePullRequestBranch(ctx context.Context, accountID, projectID string, pullRequest int, expiresAt time.Time) (bool, error) {
	return r.closePullRequestBranch(ctx, pullRequestBranchRequest{accountID: accountID, projectID: projectID, pullRequest: pullRequest, expiresAt: expiresAt})
}

// PullRequestBranchBuild checks a branch build's scope.
func (r *server) PullRequestBranchBuild(ctx context.Context, app state.App, scope string, pullRequest int) error {
	return r.pullRequestBranchBuild(ctx, app, scope, pullRequest)
}

// PullRequestBranchBridge is a githubd bridge whose branch previews r
// serves, or none when served is false.
func (r *server) PullRequestBranchBridge(served bool) githubdpb.GithubdServer {
	bridge := &githubdBridge{log: r.log}
	if served {
		bridge.prBranches = r
	}
	return bridge
}

func (r *server) CreateProjectEnvironmentBranch(w http.ResponseWriter, req *http.Request, acct state.Account) {
	r.createProjectEnvironmentBranch(w, req, acct)
}

// ReconcileEnvironmentBranchData runs one pass of the branch data reconciler.
func (r *server) ReconcileEnvironmentBranchData(ctx context.Context, now time.Time) error {
	return r.reconcileEnvironmentBranchData(ctx, r.store.(state.ProjectEnvironmentBranchDataStore), now)
}

// EnvironmentBranchDatabaseTTL is the TTL a branch's database copy carries.
func EnvironmentBranchDatabaseTTL(branch state.ProjectEnvironmentBranch, point time.Time) time.Duration {
	return environmentBranchDatabaseTTL(branch, point)
}

// EnvironmentBranchLifetimeProblem refuses an extend past a branch's longest
// lifetime.
func EnvironmentBranchLifetimeProblem(plan api.Plan, branch state.ProjectEnvironmentBranch, hasCopies bool, expiresAt time.Time) *api.Problem {
	return environmentBranchLifetimeProblem(api.MustLimitsFor(plan), branch, hasCopies, expiresAt)
}

// Branch data copies still in progress (environment_branch_data.go).
var (
	ErrDatabaseCopyInProgress           = errDatabaseCopyInProgress
	ErrEnvironmentBranchDataInProgress  = errEnvironmentBranchDataInProgress
	ErrEnvironmentBranchBucketLimit     = errEnvironmentBranchBucketLimit
	EnvironmentBranchDataInProgress     = environmentBranchDataInProgress
	EnvironmentBranchDataInProgressWait = environmentBranchDataInProgressDelay
	EnvironmentBranchDataInProgressFrom = environmentBranchDataInProgressSince
	EnvironmentBranchPointLag           = environmentBranchPointLag
	EnvironmentBranchCopyPoint          = environmentBranchCopyPoint
	CopyStarted                         = copyStarted
)

func (r *server) WakeEnvironmentBranchData() { r.wakeEnvironmentBranchData() }

// EnvironmentBranchDataWakeChannel is the reconciler's wake-up channel.
func (r *server) EnvironmentBranchDataWakeChannel() <-chan struct{} {
	return r.environmentBranchDataWakeChannel()
}

// DescribeUnservedEnvironmentBranchWorkload reports a branch workload with no
// live deployment as the branch status does at now.
func (r *server) DescribeUnservedEnvironmentBranchWorkload(ctx context.Context, branch state.ProjectEnvironmentBranch, appID string, now time.Time) (api.ProjectEnvironmentBranchWorkload, error) {
	var workload api.ProjectEnvironmentBranchWorkload
	err := r.describeUnservedEnvironmentBranchWorkload(ctx, branch, appID, &workload, now)
	return workload, err
}

// DatabaseCopyRestoreError classifies a failed restore of the copy of source
// at point.
func DatabaseCopyRestoreError(cloned, source managedpostgres.Database, point time.Time, err error) error {
	return projectEnvironmentDatabaseCopyRestoreError(cloned, projectEnvironmentDatabaseCopy{source: source, pointInTime: point}, err)
}

func (s *server) ResetProjectEnvironmentBranch(w http.ResponseWriter, r *http.Request, acct state.Account) {
	s.resetProjectEnvironmentBranch(w, r, acct)
}

// EnvironmentBranchLifetimeEnd clamps an expiry to a branch's lifetime.
func EnvironmentBranchLifetimeEnd(plan api.Plan, branch state.ProjectEnvironmentBranch, hasCopies bool, expiresAt time.Time) time.Time {
	return environmentBranchLifetimeEnd(api.MustLimitsFor(plan), branch, hasCopies, expiresAt)
}
