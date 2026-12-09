package githubd

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/githubdgrpc"
	"github.com/onebox-faas/faas/pkg/state"
)

func TestReleaseJobUsesExactWorkflowCommitAndLatestAttempt(t *testing.T) {
	account, commit := uuid.NewString(), strings.Repeat("a", 40)
	target := githubdgrpc.ReleaseJobTarget{AccountID: account, InstallationID: 7, RepositoryID: 8,
		Repository: "octo/shop", Branch: "main", CommitSHA: commit, Selector: ".github/workflows/ci.yml:tests"}
	run := func(id, number, attempt int64, sha string, repository int64) releaseJobRun {
		result := releaseJobRun{ID: id, Number: number, Attempt: attempt, Path: ".github/workflows/ci.yml@main",
			Status: "completed", Event: "push", HeadSHA: sha, HeadBranch: "main",
			HeadRepository: struct{ ID int64 }{repository}}
		result.Repository.ID = 8
		return result
	}
	runs := []releaseJobRun{run(1, 1, 1, commit, 8), run(2, 2, 1, commit, 8),
		run(3, 3, 1, strings.Repeat("b", 40), 8), run(4, 4, 1, commit, 9)}
	job := releaseJobAttempt{ID: 1, RunID: 2, HeadSHA: commit, Name: "tests", Status: "completed", Conclusion: "failure"}
	jobs := []releaseJobAttempt{job}
	previousJobs := []releaseJobAttempt{}
	attemptPath := "/repos/octo/shop/actions/runs/2/attempts/1/jobs"
	jobStatus := http.StatusOK
	remote := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("Authorization") != "Bearer fixture-install" {
			t.Errorf("GitHub request is missing its installation authorization")
		}
		switch r.URL.Path {
		case "/repos/octo/shop":
			_ = json.NewEncoder(w).Encode(map[string]any{"id": 8, "full_name": "octo/shop"})
		case "/repos/octo/shop/actions/workflows/ci.yml/runs":
			branch := "main"
			event := ""
			if target.GitHubDeploymentID > 0 {
				branch, event = "", "deployment_status"
			}
			if r.URL.Query().Get("head_sha") != commit || r.URL.Query().Get("branch") != branch || r.URL.Query().Get("event") != event {
				t.Errorf("GitHub lookup must use the full commit and branch: %s", r.URL.RawQuery)
			}
			_ = json.NewEncoder(w).Encode(map[string]any{"workflow_runs": runs, "total_count": len(runs)})
		case attemptPath:
			w.WriteHeader(jobStatus)
			_ = json.NewEncoder(w).Encode(map[string]any{"jobs": jobs, "total_count": len(jobs)})
		case "/repos/octo/shop/actions/runs/12/attempts/1/jobs":
			_ = json.NewEncoder(w).Encode(map[string]any{"jobs": previousJobs, "total_count": len(previousJobs)})
		default:
			t.Errorf("unexpected GitHub endpoint %s", r.URL.Path)
			w.WriteHeader(http.StatusNotFound)
		}
	}))
	defer remote.Close()
	installs := newMemStoreInstalls()
	if err := installs.Upsert(t.Context(), state.GitHubInstall{AccountID: account, InstallationID: 7, AuditGithubLogin: "octo"}); err != nil {
		t.Fatal(err)
	}
	tokens := NewTokenCache(fakeFetcher(func(context.Context, int64) (string, time.Time, error) {
		return "fixture-install", time.Now().Add(time.Hour), nil
	}), time.Minute)
	svc := NewRecoveryService(&RealService{Auth: &AppAuth{HTTPClient: &singleHostClient{base: remote.Client(), api: remote.URL}}, Tokens: tokens, Installs: installs}, nil, nil)
	check := func(status string, attempt int64) {
		t.Helper()
		got, err := svc.GetReleaseJob(t.Context(), target)
		if err != nil || got != (githubdgrpc.ReleaseJob{Status: status, Attempt: attempt, RunID: 2}) {
			t.Fatalf("required job = %+v (%v), want %s from attempt %d", got, err, status, attempt)
		}
	}
	check(api.GitHubReleaseCheckFailed, 1)
	runs[1].Attempt, runs[1].Status = 2, "queued"
	check(api.GitHubReleaseCheckPending, 2)
	attemptPath, runs[1].Status = "/repos/octo/shop/actions/runs/2/attempts/2/jobs", "completed"
	jobs[0].Conclusion = "success"
	check(api.GitHubReleaseCheckPassed, 2)
	jobs = append(jobs, jobs[0])
	check(api.GitHubReleaseCheckUnavailable, 2)
	jobs = jobs[:1]
	jobs[0].HeadSHA = strings.Repeat("b", 40)
	check(api.GitHubReleaseCheckUnavailable, 2)
	jobStatus = http.StatusForbidden
	check(api.GitHubReleaseCheckUnavailable, 2)
	runs = runs[2:]
	if got, err := svc.GetReleaseJob(t.Context(), target); err != nil || got != (githubdgrpc.ReleaseJob{Status: api.GitHubReleaseCheckPending}) {
		t.Fatalf("older commit or fork supplied evidence: %+v (%v)", got, err)
	}

	target.GitHubDeploymentID = 52
	past, desired := run(11, 9, 1, commit, 8), run(12, 8, 2, commit, 8)
	past.Event, past.Title = "deployment_status", api.StagedDeploymentCheckRunPrefix+"51"
	desired.Event, desired.Title, desired.HeadBranch, desired.Status = "deployment_status", api.StagedDeploymentCheckRunPrefix+"52", "", "in_progress"
	runs = []releaseJobRun{past}
	if got, err := svc.GetReleaseJob(t.Context(), target); err != nil || got != (githubdgrpc.ReleaseJob{Status: api.GitHubReleaseCheckPending}) {
		t.Fatalf("same-commit deployment 51 supplied evidence for deployment 52: %+v (%v)", got, err)
	}
	runs = append(runs, desired)
	jobStatus, attemptPath = http.StatusOK, "/repos/octo/shop/actions/runs/12/attempts/2/jobs"
	jobs = []releaseJobAttempt{{ID: 91, RunID: 12, HeadSHA: commit, Name: "tests", Status: "in_progress",
		CheckRunURL: GitHubAPI + "/repos/octo/shop/check-runs/92"}}
	want := githubdgrpc.ReleaseJob{Status: api.GitHubReleaseCheckPending, RunID: 12, Attempt: 2, JobID: 91, CheckRunID: 92}
	if got, err := svc.GetReleaseJob(t.Context(), target); err != nil || got != want {
		t.Fatalf("running deployment job lost its exact IDs: %+v (%v)", got, err)
	}
	runs[1].Status, jobs[0].Status, jobs[0].Conclusion = "completed", "completed", "success"
	want.Status = api.GitHubReleaseCheckPassed
	if got, err := svc.GetReleaseJob(t.Context(), target); err != nil || got != want {
		t.Fatalf("exact deployment retry did not pass: %+v (%v)", got, err)
	}
	previousJobs = []releaseJobAttempt{{ID: 81, RunID: 12, HeadSHA: commit, Name: "contract", Status: "completed", Conclusion: "success",
		CheckRunURL: GitHubAPI + "/repos/octo/shop/check-runs/82"}}
	target.Selector = ".github/workflows/ci.yml:contract"
	want = githubdgrpc.ReleaseJob{Status: api.GitHubReleaseCheckPassed, RunID: 12, Attempt: 1, JobID: 81, CheckRunID: 82}
	if got, err := svc.GetReleaseJob(t.Context(), target); err != nil || got != want {
		t.Fatalf("partial rerun lost the passing sibling job on the same deployment: %+v (%v)", got, err)
	}
	runs[1].Status = "in_progress"
	want = githubdgrpc.ReleaseJob{Status: api.GitHubReleaseCheckPending, RunID: 12, Attempt: 2}
	if got, err := svc.GetReleaseJob(t.Context(), target); err != nil || got != want {
		t.Fatalf("in-progress rerun reused a previous job before scheduling finished: %+v (%v)", got, err)
	}
}
