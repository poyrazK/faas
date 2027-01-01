package apidserver_test

import (
	"context"
	"net/http"
	"strings"
	"testing"
	"time"

	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/apid/apidserver"
	"github.com/onebox-faas/faas/pkg/apid/releasecause"
	"github.com/onebox-faas/faas/pkg/githubd"
	"github.com/onebox-faas/faas/pkg/githubdgrpc"
	"github.com/onebox-faas/faas/pkg/state"
	"github.com/onebox-faas/faas/pkg/state/sqlc"
	"github.com/onebox-faas/faas/pkg/state/statetest"
)

// causeIssues is a store whose newest release raised one new error.
type causeIssues struct{ MemStore *state.MemStore }

func (causeIssues) ReleaseCauseIssues(context.Context, string, string, string, int) ([]state.ReleaseCauseIssue, error) {
	return []state.ReleaseCauseIssue{{ID: "0f8fad5b-d9cb-469f-a165-70867728950e", Title: "TypeError: secret customer text", Events: 31,
		Event: api.IssueEvent{Frames: []api.IssueFrame{{File: "/app/src/orders.js", Line: 11, InApp: true}}}}}, nil
}

// The in-memory store keeps no request telemetry; this release's is clean.
func (causeIssues) RequestTelemetryErrorsByRoute(context.Context, sqlc.RequestTelemetryErrorsByRouteParams) ([]sqlc.RequestTelemetryErrorsByRouteRow, error) {
	return nil, nil
}

func (causeIssues) RequestTelemetryBaselineP95ByRoute(context.Context, sqlc.RequestTelemetryBaselineP95ByRouteParams) ([]sqlc.RequestTelemetryBaselineP95ByRouteRow, error) {
	return nil, nil
}

const causeOtherCommit = "3333333333333333333333333333333333333333"

// causeFixture rolls the second release back to the first and answers
// GitHub's reads: two pull requests, one of which changed the failing line.
func causeFixture(t *testing.T) (e apidserver.TestEnv, path string, opened *apidserver.ReleaseCausePullRequest, gh *releasecause.GitHub, refuse *error) {
	t.Helper()
	e, path, app := notesFixture(t)
	path = strings.TrimSuffix(path, "release-notes") + "release-cause"
	store, ctx := *e.Store(), context.Background()
	deployments, err := store.ListDeploymentsForApp(ctx, app.ID, 10, 0)
	if err != nil || len(deployments) != 2 {
		t.Fatalf("deployments = %d, %v", len(deployments), err)
	}
	from, to := deployments[1], deployments[0]
	if from.CommitSHA == notesNewCommit {
		from, to = to, from
	}
	record, err := store.RecordRollbackRequest(ctx, state.RollbackRecord{AccountID: app.AccountID, AppID: app.ID, Scope: to.Scope,
		TargetDeploymentID: from.ID, FromDeploymentID: to.ID, Trigger: state.RollbackTriggerPostRelease, RequestedAt: time.Now()})
	if err != nil {
		t.Fatal(err)
	}
	ms := int64(900)
	if _, _, err := store.FinishRollback(ctx, record.ID, state.RollbackOutcome{Status: state.RollbackStatusComplete, FinishedAt: time.Now(), RecoveryMS: &ms}); err != nil {
		t.Fatal(err)
	}
	apidserver.SetReleaseCauseStore(e, statetest.NewMem(causeIssues{MemStore: store}))
	opened, refuse = &apidserver.ReleaseCausePullRequest{}, new(error)
	gh = &releasecause.GitHub{
		Compare: func(_ context.Context, token, repository, base, head string) (githubd.CommitComparison, error) {
			if token != "install-token" || repository != "acme/shop" || base != notesOldCommit || head != notesNewCommit {
				t.Errorf("compared %s...%s of %s with token %q", base, head, repository, token)
			}
			return githubd.CommitComparison{Total: 2, Commits: []githubd.ComparedCommit{
				{SHA: causeOtherCommit, Message: "Faster list (#11)", Author: "bo", Parents: []string{notesOldCommit}},
				{SHA: notesNewCommit, Message: "Add gift cards (#12)", Author: "ada", Parents: []string{causeOtherCommit}}}}, nil
		},
		ReadCommit: func(_ context.Context, _, _, commit string) (githubd.CommitChange, error) {
			file := githubd.CommitFile{Path: "src/list.js", Patch: "@@ -1 +1 @@\n+x\n"}
			if commit == notesNewCommit {
				file = githubd.CommitFile{Path: "src/orders.js", Patch: "@@ -11,0 +11 @@\n+broken()\n"}
			}
			return githubd.CommitChange{SHA: commit, Files: []githubd.CommitFile{file}}, nil
		},
		Revert: func(_ context.Context, _, _, branch, commit string) (githubd.Revert, error) {
			return githubd.Revert{Branch: branch, Head: causeOtherCommit, Files: []githubdgrpc.AgentFileChange{{Path: "src/orders.js", Mode: "100644", Content: []byte("old")}}}, nil
		},
	}
	apidserver.SetReleaseCauseGitHub(e, *gh, opened, refuse)
	return e, path, opened, gh, refuse
}

// adr: 20270101150000
func TestReleaseCauseAPI(t *testing.T) {
	e, path, opened, _, _ := causeFixture(t)
	var cause api.ReleaseCause
	if rec := guardDo(t, e, http.MethodGet, path, nil, &cause); rec.Code != http.StatusOK {
		t.Fatalf("cause = %d %s", rec.Code, rec.Body)
	}
	if cause.Status != api.ReleaseCauseLikely || !cause.RolledBack || cause.RolledBackAt == nil || len(cause.Failures) != 1 || cause.ChangesChecked != 2 || cause.TotalChanges != 2 ||
		len(cause.Suspects) != 1 || cause.Suspects[0].PullRequest != 12 || cause.Suspects[0].Confidence != api.ReleaseCauseHigh || !strings.Contains(cause.Summary, "#12") {
		t.Fatalf("cause = %+v", cause)
	}
	if opened.Draft.Branch != "" {
		t.Fatal("reading the cause opened a pull request")
	}

	var revert api.ReleaseRevert
	if rec := guardDo(t, e, http.MethodPost, path+"/revert", api.OpenReleaseRevertRequest{CommitSHA: notesNewCommit}, &revert); rec.Code != http.StatusOK {
		t.Fatalf("revert = %d %s", rec.Code, rec.Body)
	}
	if revert.PullRequest != 130 || revert.BaseBranch != "main" || revert.CommitSHA != notesNewCommit {
		t.Errorf("revert = %+v", revert)
	}
	pr := opened.Draft
	if !pr.Draft || pr.Base != "main" || pr.Title != `Revert "Add gift cards"` || !strings.HasPrefix(pr.Body, "Reverts #12,") || len(pr.Files) != 1 ||
		opened.Target.Repository != "acme/shop" || opened.Target.Commit != causeOtherCommit || opened.Target.InstallationID != 7 {
		t.Errorf("pull request = %+v at %+v", pr, opened.Target)
	}
	if strings.Contains(pr.Body, "secret customer text") {
		t.Error("the pull request repeats an error's text, which can hold customer data")
	}
}

func TestReleaseRevertRefusals(t *testing.T) {
	e, path, opened, gh, refuse := causeFixture(t)
	ask := func(commit string, want int, code string) {
		t.Helper()
		rec := guardDo(t, e, http.MethodPost, path+"/revert", api.OpenReleaseRevertRequest{CommitSHA: commit}, nil)
		if rec.Code != want || decodeProblem(t, rec.Body.Bytes()).Code != code {
			t.Errorf("revert of %.7s = %d %s; want %d %s", commit, rec.Code, rec.Body, want, code)
		}
	}
	ask("main", http.StatusBadRequest, api.CodeValidation)
	ask(strings.Repeat("9", 40), http.StatusNotFound, api.CodeReleaseRevertChange)
	gh.Revert = func(context.Context, string, string, string, string) (githubd.Revert, error) {
		return githubd.Revert{}, &githubd.RevertRefusedError{Reason: "later commits changed the same files: a.js", Conflicts: []string{"a.js"}}
	}
	apidserver.SetReleaseCauseGitHub(e, *gh, opened, refuse)
	ask(causeOtherCommit, http.StatusConflict, api.CodeReleaseRevertRefused)
	if opened.Draft.Branch != "" {
		t.Error("a refused revert was opened")
	}
	gh.Revert = func(context.Context, string, string, string, string) (githubd.Revert, error) {
		return githubd.Revert{Branch: "main"}, nil
	}
	apidserver.SetReleaseCauseGitHub(e, *gh, opened, refuse)
	*refuse = status.Error(codes.PermissionDenied, "githubd: the App needs Contents write access")
	ask(causeOtherCommit, http.StatusConflict, api.CodeReleaseRevertRefused)
	*refuse = status.Error(codes.Unavailable, "down")
	ask(causeOtherCommit, http.StatusBadGateway, api.CodeReleaseRevertGitHub)
}

func TestReleaseCauseOfAFirstRelease(t *testing.T) {
	e, _, app := notesFixture(t)
	deployments, err := (*e.Store()).ListDeploymentsForApp(context.Background(), app.ID, 10, 0)
	if err != nil {
		t.Fatal(err)
	}
	for _, d := range deployments {
		if d.CommitSHA != notesOldCommit {
			continue
		}
		var cause api.ReleaseCause
		if rec := guardDo(t, e, http.MethodGet, "/v1/deployments/"+d.ID+"/release-cause", nil, &cause); rec.Code != http.StatusOK || cause.Status != api.ReleaseCauseFirstRelease {
			t.Errorf("cause of the first release = %d %+v", rec.Code, cause)
		}
	}
}
