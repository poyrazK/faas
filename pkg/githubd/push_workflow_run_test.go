package githubd

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"reflect"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/githubdgrpc"
	"github.com/onebox-faas/faas/pkg/state"
)

func TestPushWorkflowRunPinsGitHubAttempt(t *testing.T) {
	target := githubdgrpc.PushWorkflowTarget{AccountID: uuid.NewString(), RepositoryID: 8, InstallationID: 7,
		Repository: "octo/shop", Branch: "main", CommitSHA: strings.Repeat("d", 40)}
	pushedRun := releaseJobRun{ID: 42, Attempt: 2, Status: "in_progress", Event: "push",
		Path: api.DefaultPreviewBrowserWorkflow + "@main", HeadSHA: target.CommitSHA, HeadBranch: "main",
		HeadRepository: struct{ ID int64 }{8}}
	pushedRun.Repository.ID = 8
	firstAttempt := pushedRun
	firstAttempt.Attempt, firstAttempt.Status, firstAttempt.Conclusion = 1, "completed", "failure"
	fork := pushedRun
	fork.ID, fork.HeadRepository.ID = 45, 9
	wrongWorkflow := pushedRun
	wrongWorkflow.ID, wrongWorkflow.Path = 49, ".github/workflows/unrelated.yml@main"
	runs := []releaseJobRun{fork, pushedRun, wrongWorkflow}
	job := func(id int64, status, conclusion string) map[string]any {
		return map[string]any{"id": id, "run_id": 42, "head_sha": target.CommitSHA, "status": status, "conclusion": conclusion,
			"name": "FastAPI\ncontract tests", "steps": []map[string]string{
				{"name": "Setup", "conclusion": "success"},
				{"name": "Run pytest\u202E", "conclusion": "failure"},
				{"name": "Cleanup", "conclusion": "failure"},
			}}
	}
	jobs := []map[string]any{job(101, "completed", "failure"), job(102, "completed", "cancelled"), job(103, "completed", "success")}
	var totalJobs int
	var jobsForbidden bool

	remote := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("Authorization") != "Bearer fixture-install" {
			t.Error("missing GitHub installation authorization")
		}
		switch r.URL.Path {
		case "/repos/octo/shop":
			_ = json.NewEncoder(w).Encode(map[string]any{"id": 8, "full_name": "octo/shop"})
		case "/repos/octo/shop/actions/workflows/gregale.yml/runs", "/repos/octo/shop/actions/workflows/ci.yml/runs":
			if query := r.URL.Query(); query.Get("branch") != "main" || query.Get("head_sha") != target.CommitSHA || query.Get("event") != "push" {
				t.Errorf("incorrect workflow scope: %s", r.URL.RawQuery)
			}
			_ = json.NewEncoder(w).Encode(map[string]any{"workflow_runs": runs, "total_count": len(runs)})
		case "/repos/octo/shop/actions/runs/42/attempts/1":
			_ = json.NewEncoder(w).Encode(firstAttempt)
		case "/repos/octo/shop/actions/runs/42/attempts/1/jobs":
			if jobsForbidden {
				w.WriteHeader(http.StatusForbidden)
				return
			}
			_ = json.NewEncoder(w).Encode(map[string]any{"jobs": jobs, "total_count": max(totalJobs, len(jobs))})
		default:
			t.Errorf("unexpected GitHub path %s", r.URL.Path)
			w.WriteHeader(http.StatusNotFound)
		}
	}))
	defer remote.Close()
	installs := newMemStoreInstalls()
	if err := installs.Upsert(t.Context(), state.GitHubInstall{AccountID: target.AccountID, InstallationID: 7, AuditGithubLogin: "octo"}); err != nil {
		t.Fatal(err)
	}
	tokens := NewTokenCache(fakeFetcher(func(context.Context, int64) (string, time.Time, error) {
		return "fixture-install", time.Now().Add(time.Hour), nil
	}), time.Minute)
	svc := NewRecoveryService(&RealService{Auth: &AppAuth{HTTPClient: &singleHostClient{base: remote.Client(), api: remote.URL}}, Tokens: tokens, Installs: installs}, nil, nil)
	read := func(target githubdgrpc.PushWorkflowTarget, expected githubdgrpc.PushWorkflowRun) {
		t.Helper()
		run, err := svc.GetPushWorkflowRun(t.Context(), target)
		if err != nil || !reflect.DeepEqual(run, expected) {
			t.Fatalf("push run = %+v (%v), expected %+v", run, err, expected)
		}
	}
	read(target, githubdgrpc.PushWorkflowRun{RunID: 42, Attempt: 2, Status: "running"})
	pin := target
	pin.RunID, pin.Attempt = 42, 1
	read(pin, githubdgrpc.PushWorkflowRun{RunID: 42, Attempt: 1, Status: "completed", Conclusion: "failure"})
	repeatedPush := pushedRun
	repeatedPush.ID = 43
	runs = append(runs, repeatedPush)
	read(target, githubdgrpc.PushWorkflowRun{Ambiguous: true})
	read(pin, githubdgrpc.PushWorkflowRun{RunID: 42, Attempt: 1, Status: "completed", Conclusion: "failure"})
	ci := target
	ci.Workflow = ".github/workflows/ci.yml"
	ciRun := pushedRun
	ciRun.Path = ci.Workflow + "@refs/heads/main"
	runs = []releaseJobRun{pushedRun, ciRun}
	ci.IncludeFailedJobs = true
	read(ci, githubdgrpc.PushWorkflowRun{RunID: 42, Attempt: 2, Status: "running", Workflow: ci.Workflow})

	firstAttempt.Path = ciRun.Path
	ci.RunID, ci.Attempt = 42, 1
	failed := githubdgrpc.PushWorkflowRun{RunID: 42, Attempt: 1, Status: "completed", Conclusion: "failure", Workflow: ci.Workflow}
	withJobs := failed
	withJobs.Failure = &githubdgrpc.PushWorkflowFailure{Jobs: []githubdgrpc.PushWorkflowFailedJob{
		{ID: 101, Name: "FastAPI contract tests", Conclusion: "failure", FailedStep: "Run pytest"},
	}}
	read(ci, withJobs)

	totalJobs = 150
	withJobs.Failure.Truncated = true
	read(ci, withJobs)
	totalJobs = 0
	jobs[0]["head_sha"] = strings.Repeat("e", 40)
	read(ci, failed)
	jobs[0]["head_sha"] = target.CommitSHA
	jobsForbidden = true
	read(ci, failed)

	jobsForbidden = false
	for id := int64(104); id < 113; id++ {
		jobs = append(jobs, job(id, "completed", "failure"))
		if len(withJobs.Failure.Jobs) < 8 {
			next := withJobs.Failure.Jobs[0]
			next.ID = id
			withJobs.Failure.Jobs = append(withJobs.Failure.Jobs, next)
		}
	}
	read(ci, withJobs)
}

func TestPushWorkflowRunDiscoversExactCIDeployAttempt(t *testing.T) {
	commit, downstreamSHA := strings.Repeat("a", 40), strings.Repeat("b", 40)
	title := api.GitHubCIDeployRunNamePrefix + "api/42/2/" + commit
	since := "2026-12-01T10:00:00Z"
	target := githubdgrpc.PushWorkflowTarget{
		AccountID: uuid.NewString(), RepositoryID: 8, InstallationID: 7, Repository: "octo/shop",
		Branch: "release", CommitSHA: commit, Workflow: ".github/workflows/gregale.yml",
		CITriggerTitle: title, CreatedSince: since, IncludeFailedJobs: true,
	}
	retry := releaseJobRun{ID: 84, Attempt: 2, Status: "in_progress", Event: "workflow_run", Path: target.Workflow + "@main",
		Title: title, HeadSHA: downstreamSHA, HeadBranch: "main", HeadRepository: struct{ ID int64 }{8}}
	retry.Repository.ID = 8
	first := retry
	first.Attempt, first.Status, first.Conclusion = 1, "completed", "failure"
	otherAttempt := retry
	otherAttempt.ID, otherAttempt.Title = 85, api.GitHubCIDeployRunNamePrefix+"api/42/1/"+commit
	fork := retry
	fork.ID, fork.HeadRepository.ID = 86, 9
	differentWorkflow := retry
	differentWorkflow.ID, differentWorkflow.Path = 87, ".github/workflows/other.yml@main"
	runs := []releaseJobRun{otherAttempt, fork, differentWorkflow, retry}
	var totalOverride int
	remote := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/repos/octo/shop":
			_ = json.NewEncoder(w).Encode(map[string]any{"id": 8, "full_name": "octo/shop"})
		case "/repos/octo/shop/actions/workflows/gregale.yml/runs":
			q := r.URL.Query()
			if q.Get("event") != "workflow_run" || q.Get("created") != ">="+since || q.Has("head_sha") || q.Has("branch") {
				t.Errorf("incorrect downstream search: %s", r.URL.RawQuery)
			}
			page, err := strconv.Atoi(q.Get("page"))
			if err != nil || page < 1 || page > (len(runs)+99)/100 || q.Get("per_page") != "100" {
				t.Errorf("incorrect downstream page: %s", r.URL.RawQuery)
				w.WriteHeader(http.StatusBadRequest)
				return
			}
			start := (page - 1) * 100
			_ = json.NewEncoder(w).Encode(map[string]any{
				"workflow_runs": runs[start:min(start+100, len(runs))], "total_count": max(totalOverride, len(runs)),
			})
		case "/repos/octo/shop/actions/runs/84/attempts/1":
			_ = json.NewEncoder(w).Encode(first)
		case "/repos/octo/shop/actions/runs/84/attempts/1/jobs":
			_ = json.NewEncoder(w).Encode(map[string]any{"total_count": 1, "jobs": []map[string]any{
				{"id": 817, "run_id": 84, "head_sha": downstreamSHA, "name": "deploy", "status": "completed", "conclusion": "failure",
					"steps": []map[string]string{{"name": "Authenticate with Gregale", "conclusion": "failure"}}},
			}})
		default:
			t.Errorf("unexpected GitHub path %s", r.URL.Path)
			w.WriteHeader(http.StatusNotFound)
		}
	}))
	defer remote.Close()
	installs := newMemStoreInstalls()
	if err := installs.Upsert(t.Context(), state.GitHubInstall{AccountID: target.AccountID, InstallationID: 7, AuditGithubLogin: "octo"}); err != nil {
		t.Fatal(err)
	}
	tokens := NewTokenCache(fakeFetcher(func(context.Context, int64) (string, time.Time, error) {
		return "fixture-install", time.Now().Add(time.Hour), nil
	}), time.Minute)
	svc := &RealService{Auth: &AppAuth{HTTPClient: &singleHostClient{base: remote.Client(), api: remote.URL}}, Tokens: tokens, Installs: installs}

	if got, err := svc.GetPushWorkflowRun(t.Context(), target); err != nil || got.RunID != 84 || got.Attempt != 2 || got.CITriggerTitle != title {
		t.Fatalf("unselected attempt: %+v (%v)", got, err)
	}
	pinned := target
	pinned.RunID, pinned.Attempt = 84, 1
	got, err := svc.GetPushWorkflowRun(t.Context(), pinned)
	if err != nil || got.RunID != 84 || got.Attempt != 1 || got.CITriggerTitle != title || got.Conclusion != "failure" ||
		got.Failure == nil || len(got.Failure.Jobs) != 1 || got.Failure.Jobs[0].FailedStep != "Authenticate with Gregale" {
		t.Fatalf("pinned attempt: %+v (%v)", got, err)
	}
	pinned.CITriggerTitle = otherAttempt.Title
	if got, err := svc.GetPushWorkflowRun(t.Context(), pinned); err != nil || got.RunID != 0 || got.Failure != nil {
		t.Fatalf("wrong upstream attempt matched: %+v (%v)", got, err)
	}
	duplicate := retry
	duplicate.ID = 88
	runs = append(runs, duplicate)
	if got, err := svc.GetPushWorkflowRun(t.Context(), target); err != nil || !got.Ambiguous || got.RunID != 0 {
		t.Fatalf("multiple matching downstream runs: %+v (%v)", got, err)
	}

	runs = []releaseJobRun{first, otherAttempt, fork, differentWorkflow}
	for len(runs) < 101 {
		decoy := otherAttempt
		decoy.ID = int64(100 + len(runs))
		runs = append(runs, decoy)
	}
	checkFailed := func() {
		t.Helper()
		got, err := svc.GetPushWorkflowRun(t.Context(), target)
		if err != nil || got.RunID != first.ID || got.Attempt != first.Attempt || got.Conclusion != "failure" ||
			got.Ambiguous || got.Failure == nil || len(got.Failure.Jobs) != 1 {
			t.Fatalf("failed attempt in paginated search: %+v (%v)", got, err)
		}
	}
	checkFailed()
	runs[0], runs[100] = runs[100], runs[0]
	checkFailed()
	runs[0] = duplicate
	if got, err := svc.GetPushWorkflowRun(t.Context(), target); err != nil || !got.Ambiguous || got.RunID != 0 {
		t.Fatalf("matching downstream runs on different pages: %+v (%v)", got, err)
	}
	runs[0] = first
	if got, err := svc.GetPushWorkflowRun(t.Context(), target); err == nil || got.RunID != 0 {
		t.Fatalf("moving workflow pages should not select a run: %+v (%v)", got, err)
	}
	totalOverride = 1000
	if got, err := svc.GetPushWorkflowRun(t.Context(), target); err != nil || !got.Ambiguous || got.RunID != 0 {
		t.Fatalf("capped search should require an exact attempt: %+v (%v)", got, err)
	}
}
