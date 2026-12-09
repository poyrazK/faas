//go:build !no_pg

package main

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/db/pgtest"
	"github.com/onebox-faas/faas/pkg/githubd"
	"github.com/onebox-faas/faas/pkg/state"
)

type productionCheckToken struct{}

func (productionCheckToken) ExchangeInstallationToken(_ context.Context, installationID int64) (string, time.Time, error) {
	if installationID != 42 {
		return "", time.Time{}, fmt.Errorf("unexpected installation %d", installationID)
	}
	return "fixture-token", time.Now().Add(time.Hour), nil
}

type productionCheckHTTP struct {
	client *http.Client
	server *url.URL
}

func (c productionCheckHTTP) Do(req *http.Request) (*http.Response, error) {
	copy := req.Clone(req.Context())
	copy.URL.Scheme, copy.URL.Host = c.server.Scheme, c.server.Host
	return c.client.Do(copy)
}

type productionCheckRun struct {
	ID         int64  `json:"id"`
	HeadSHA    string `json:"head_sha"`
	Name       string `json:"name"`
	Status     string `json:"status"`
	Conclusion string `json:"conclusion"`
	ExternalID string `json:"external_id"`
	Output     struct {
		Summary string `json:"summary"`
	} `json:"output"`
	App struct {
		ID int64 `json:"id"`
	} `json:"app"`
}

func TestProductionVerificationCheckOutbox(t *testing.T) {
	ctx := t.Context()
	pool := pgtest.OpenMigrated(t)
	store := state.NewPgStore(pool)
	account, err := store.CreateAccount(ctx, "production-check@example.test", api.PlanPro)
	if err != nil {
		t.Fatal(err)
	}
	app, err := store.CreateApp(ctx, state.App{AccountID: account.ID, Slug: "production-check", Type: state.AppTypeApp, RAMMB: 128, Status: state.AppActive})
	if err != nil {
		t.Fatal(err)
	}
	if err := store.UpsertGitHubInstall(ctx, state.GitHubInstall{
		AccountID: account.ID, InstallationID: 42, AuditGithubLogin: "octocat", SealedToken: []byte("sealed"),
		TokenExpiresAt: time.Now().Add(time.Hour),
	}); err != nil {
		t.Fatal(err)
	}
	const repository = "octo/production-check"
	if err := store.UpsertGithubInstallBinding(ctx, state.GitHubBinding{
		AccountID: account.ID, AppID: app.ID, BindingID: "production-check-42", InstallID: 42, RepoFullName: repository, ProductionBranch: "main",
	}); err != nil {
		t.Fatal(err)
	}
	sha := strings.Repeat("a", 40)
	prior := uuid.NewString()
	if _, err := pool.Exec(ctx, `insert into deployments (id, app_id, image_digest, kind, status, traffic_percent, revision)
		values ($1, $2, 'sha256:fixture', 'image', 'live', 100, 1)`, prior, app.ID); err != nil {
		t.Fatal(err)
	}
	stage := func(predecessor string, revision int, workflow bool) string {
		t.Helper()
		id := uuid.NewString()
		raw, _ := json.Marshal(state.StageState{StagedResponsePath: "/healthz", StagedPredecessorID: predecessor, StagedVerificationWorkflow: workflow})
		if _, err := pool.Exec(ctx, `insert into deployments (id, app_id, image_digest, kind, status, traffic_percent,
			traffic_percent_explicit, revision, commit_sha, source_url, github_source_ref, github_installation_id, stage_state)
			values ($1, $2, 'sha256:fixture', 'github', 'live', 0, true, $3, $4, $5, 'main', 42, $6)`,
			id, app.ID, revision, sha, "github://"+repository+"@"+sha, raw); err != nil {
			t.Fatal(err)
		}
		return id
	}
	target := stage(prior, 2, true)
	var mu sync.Mutex
	runs := map[int64]productionCheckRun{}
	creates := 0
	environment := api.GitHubProductionVerifiedEnvironment(app.Slug)
	productionURL := "https://" + app.Slug + "." + githubd.AppsDomain() + "/healthz"
	var hook struct {
		Ref         string            `json:"ref"`
		Task        string            `json:"task"`
		Environment string            `json:"environment"`
		Description string            `json:"description"`
		Payload     map[string]string `json:"payload"`
	}
	var hookStatus struct {
		State          string `json:"state"`
		Description    string `json:"description"`
		EnvironmentURL string `json:"environment_url"`
		AutoInactive   bool   `json:"auto_inactive"`
	}
	deploymentPosts, statusPosts := 0, 0
	dropResponse := func(w http.ResponseWriter) {
		conn, _, err := w.(http.Hijacker).Hijack()
		if err != nil {
			t.Error(err)
			return
		}
		_ = conn.Close()
	}
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		mu.Lock()
		defer mu.Unlock()
		if r.Header.Get("Authorization") != "Bearer fixture-token" || !strings.HasPrefix(r.URL.Path, "/repos/"+repository+"/") {
			t.Errorf("unexpected check target: %s", r.URL.Path)
			w.WriteHeader(http.StatusForbidden)
			return
		}
		path := strings.TrimPrefix(r.URL.Path, "/repos/"+repository)
		switch r.Method + " " + path {
		case "GET /deployments":
			if r.URL.Query().Get("task") != api.GitHubTaskProductionVerified || r.URL.Query().Get("sha") != sha ||
				r.URL.Query().Get("environment") != environment {
				t.Error("workflow lookup escaped its exact target")
			}
			if deploymentPosts == 0 {
				_ = json.NewEncoder(w).Encode([]any{})
			} else {
				_ = json.NewEncoder(w).Encode([]map[string]any{{"id": 900, "sha": hook.Ref, "task": hook.Task,
					"environment": hook.Environment, "description": hook.Description, "payload": hook.Payload}})
			}
			return
		case "POST /deployments":
			deploymentPosts++
			if json.NewDecoder(r.Body).Decode(&hook) != nil || hook.Task != api.GitHubTaskProductionVerified ||
				hook.Ref != sha || hook.Environment != environment {
				t.Errorf("wrong GitHub workflow deployment: %+v", hook)
			}
			dropResponse(w)
			return
		case "GET /deployments/900/statuses":
			if statusPosts == 0 {
				_ = json.NewEncoder(w).Encode([]any{})
			} else {
				_ = json.NewEncoder(w).Encode([]any{hookStatus})
			}
			return
		case "POST /deployments/900/statuses":
			statusPosts++
			if json.NewDecoder(r.Body).Decode(&hookStatus) != nil || hookStatus.State != "success" ||
				hookStatus.EnvironmentURL != productionURL || hookStatus.AutoInactive {
				t.Errorf("wrong GitHub workflow status: %+v", hookStatus)
			}
			dropResponse(w)
			return
		}
		switch r.Method {
		case http.MethodGet:
			list := []productionCheckRun{}
			for _, run := range runs {
				if run.Name == r.URL.Query().Get("check_name") {
					list = append(list, run)
				}
			}
			_ = json.NewEncoder(w).Encode(map[string]any{"total_count": len(list), "check_runs": list})
		case http.MethodPost:
			var run productionCheckRun
			if err := json.NewDecoder(r.Body).Decode(&run); err != nil {
				t.Errorf("invalid check body: %v", err)
				w.WriteHeader(400)
				return
			}
			creates++
			run.ID, run.App.ID = int64(100+creates), 7
			runs[run.ID] = run
			if creates == 1 {
				dropResponse(w)
				return
			}
			w.WriteHeader(http.StatusCreated)
			_ = json.NewEncoder(w).Encode(run)
		case http.MethodPatch:
			path := strings.Split(r.URL.Path, "/")
			id, _ := strconv.ParseInt(path[len(path)-1], 10, 64)
			run := runs[id]
			if run.ID == 0 || json.NewDecoder(r.Body).Decode(&run) != nil {
				t.Errorf("invalid patch for check %d", id)
				w.WriteHeader(400)
				return
			}
			runs[id] = run
			_ = json.NewEncoder(w).Encode(run)
		default:
			w.WriteHeader(http.StatusMethodNotAllowed)
		}
	}))
	t.Cleanup(server.Close)
	serverURL, _ := url.Parse(server.URL)
	checks := func() *githubd.ChecksAPI {
		return &githubd.ChecksAPI{Tokens: githubd.NewTokenCache(productionCheckToken{}, time.Minute), AppID: 7,
			HTTP: productionCheckHTTP{client: server.Client(), server: serverURL}}
	}
	outbox := githubd.NewPGCheckUpdateStore(pool)
	tick := func(id string, drop bool) {
		t.Helper()
		update, err := outbox.Claim(ctx)
		if err != nil || update.DeploymentID != id {
			t.Fatalf("outbox claim for %s: %+v (%v)", id, update, err)
		}
		err = syncProductionVerificationCheck(ctx, pool, checks(), id)
		if drop {
			if err == nil {
				t.Fatal("lost creation response should retry")
			}
			err = outbox.Fail(ctx, update, "lost response", time.Now().Add(-time.Second), false)
		} else if err == nil {
			err = outbox.Complete(ctx, update)
		}
		if err != nil {
			t.Fatal(err)
		}
	}
	assert := func(id string, checkID int64, status, conclusion, contains string) {
		t.Helper()
		check, err := store.ReadGitHubProductionCheck(ctx, id)
		link := fmt.Sprintf("https://github.com/%s/runs/%d", repository, checkID)
		if err != nil || check.Status != status || check.URL != link {
			t.Fatalf("release evidence: %+v (%v), want %s %s", check, err, status, link)
		}
		mu.Lock()
		run := runs[checkID]
		mu.Unlock()
		if run.HeadSHA != sha || run.ExternalID != check.Key() || run.Conclusion != conclusion || !strings.Contains(run.Output.Summary, contains) {
			t.Fatalf("check run: %+v, want conclusion %q and %q", run, conclusion, contains)
		}
		if conclusion == "" && run.Status != "in_progress" {
			t.Fatalf("pending check marked %q", run.Status)
		}
	}
	assertDelivery := func(id, want string) string {
		t.Helper()
		check, err := store.ReadGitHubProductionCheck(ctx, id)
		if err != nil || check.WorkflowDelivery == nil || check.WorkflowDelivery.Status != want {
			t.Fatalf("delivery projection for %s: %+v (%v), want %s", id, check.WorkflowDelivery, err, want)
		}
		if want == "delivered" && check.WorkflowDelivery.DeliveredAt == nil {
			t.Fatal("missing durable delivery timestamp")
		}
		return check.WorkflowDelivery.EventID
	}
	shift := func(old, id string, percent, step int, rollout string, decision []byte) {
		t.Helper()
		tx, err := pool.Begin(ctx)
		if err != nil {
			t.Fatal(err)
		}
		defer tx.Rollback(ctx)
		if _, err := tx.Exec(ctx, `update deployments set traffic_percent=$2 where id=$1`, old, 100-percent); err != nil {
			t.Fatal(err)
		}
		if _, err := tx.Exec(ctx, `update deployments set traffic_percent=$2, canary_preset='balanced', canary_total_steps=4,
			canary_step=$3, rollout_state=$4, rollout_decision=$5 where id=$1`, id, percent, step, rollout, decision); err != nil {
			t.Fatal(err)
		}
		if err := tx.Commit(ctx); err != nil {
			t.Fatal(err)
		}
	}
	tick(target, true)
	tick(target, false)
	assert(target, 101, api.ReleaseGitHubCheckStaged, "", "0%")
	shift(prior, target, 1, 0, "rolling_out", nil)
	tick(target, false)
	assert(target, 101, api.ReleaseGitHubCheckRollingOut, "", "step 1 of 4")
	shift(prior, target, 100, 4, "complete", nil)
	tick(target, false)
	assert(target, 101, api.ReleaseGitHubCheckVerifying, "", "100%")
	eventID := assertDelivery(target, "waiting_for_verification")
	mu.Lock()
	if deploymentPosts != 0 || statusPosts != 0 {
		t.Error("100% traffic published a workflow before proof")
	}
	mu.Unlock()
	attempt, _ := api.NewDeploymentPromotionAttemptID()
	if _, err := pool.Exec(ctx, `insert into deployment_promotion_receipts
		(app_id, attempt_id, request_hash, deployment_id, expected_serving_deployment_id, scope, project_id, environment_id)
		values ($1,$2,$3,$4,$5,'default','','')`, app.ID, attempt, strings.Repeat("1", 64), target, prior); err != nil {
		t.Fatal(err)
	}
	receipt, err := store.DeploymentPromotionReceipt(ctx, app.ID, attempt)
	if err != nil {
		t.Fatal(err)
	}
	tx, err := pool.Begin(ctx)
	if err != nil {
		t.Fatal(err)
	}
	defer tx.Rollback(ctx)
	wrongProof, _ := json.Marshal(api.PromotionServingVerification{
		Status: api.PromotionServingVerified, ExpectedDeploymentID: target,
		ObservedDeploymentID: prior, HTTPStatus: 200, CheckedAt: time.Now().UTC(),
	})
	if _, err := tx.Exec(ctx, `update deployment_promotion_receipts
		set serving_verification=jsonb_build_object('production',$2::jsonb) where deployment_id=$1`, target, wrongProof); err != nil {
		t.Fatal(err)
	}
	wrong, err := state.ReadGitHubProductionCheck(ctx, tx, target)
	if err != nil || wrong.Status != api.ReleaseGitHubCheckVerifying {
		t.Fatalf("another deployment's response advanced the check: %+v (%v)", wrong, err)
	}
	if err := tx.Rollback(ctx); err != nil {
		t.Fatal(err)
	}
	if _, err := store.SavePromotionServingVerification(ctx, receipt, false, api.PromotionServingVerification{
		Status: api.PromotionServingVerified, ExpectedDeploymentID: target, ObservedDeploymentID: target, HTTPStatus: 200, URL: productionURL, CheckedAt: time.Now().UTC(),
	}); err != nil {
		t.Fatal(err)
	}
	// Only the retained proof triggers this generation. Reconstruct githubd
	// before consuming it to verify recovery uses the durable provider ID.
	tick(target, true) // GitHub records the deployment before losing the reply.
	tick(target, true) // GitHub records the success status before losing the reply.
	tick(target, false)
	assert(target, 101, api.ReleaseGitHubCheckVerified, "success", target)
	if deliveredID := assertDelivery(target, "delivered"); deliveredID != eventID {
		t.Fatalf("event changed across retries: %s -> %s", eventID, deliveredID)
	}

	readSmoke := func(want string) *api.ReleaseGitHubProductionSmoke {
		t.Helper()
		check, err := store.ReadGitHubProductionCheck(ctx, target)
		if err != nil || check.Status != api.ReleaseGitHubCheckVerified || check.WorkflowDelivery == nil ||
			check.WorkflowDelivery.Smoke == nil || check.WorkflowDelivery.Smoke.Status != want {
			t.Fatalf("release proof and smoke projection: %+v (%v), want %s", check, err, want)
		}
		return check.WorkflowDelivery.Smoke
	}
	readSmoke(api.GitHubProductionSmokeAwaitingRun)
	report := state.GitHubProductionSmokeTarget{AccountID: account.ID, AppID: app.ID, DeploymentID: target,
		Repository: repository, CommitSHA: sha, VerificationAttempt: attempt, GitHubDeploymentID: 900,
		RepositoryID: 320, RunID: 901, RunAttempt: 1, JobID: 902}
	record := func(status string) {
		t.Helper()
		report.Status = status
		if err := store.RecordGitHubProductionSmoke(ctx, report); err != nil {
			t.Fatalf("record %s: %v", status, err)
		}
	}
	reject := func(wrong state.GitHubProductionSmokeTarget) {
		t.Helper()
		if err := store.RecordGitHubProductionSmoke(ctx, wrong); !errors.Is(err, state.ErrConflict) {
			t.Fatalf("accepted an unbound or contradictory report: %v", err)
		}
	}
	report.Status = api.GitHubProductionSmokePassed
	reject(report)
	wrongReport := report
	wrongReport.Status, wrongReport.GitHubDeploymentID = api.GitHubProductionSmokeRunning, 901
	reject(wrongReport)
	record(api.GitHubProductionSmokeRunning)
	readSmoke(api.GitHubProductionSmokeRunning)
	record(api.GitHubProductionSmokeFailed)
	record(api.GitHubProductionSmokeRunning) // Late callback cannot overwrite a terminal result.
	readSmoke(api.GitHubProductionSmokeFailed)
	report.Status = api.GitHubProductionSmokePassed
	reject(report)
	report.RunAttempt, report.JobID = 2, 903
	record(api.GitHubProductionSmokeRunning)
	report.Status = api.GitHubProductionSmokePassed
	if status, err := store.GitHubProductionSmokeStatus(ctx, report); err != nil || status != api.GitHubProductionSmokeRunning {
		t.Fatalf("running job cannot verify production: %s (%v)", status, err)
	}
	record(api.GitHubProductionSmokePassed)
	record(api.GitHubProductionSmokePassed)
	smoke := readSmoke(api.GitHubProductionSmokePassed)
	if len(smoke.Attempts) != 2 || smoke.Attempts[0].RunAttempt != 2 || smoke.Attempts[0].RunID != "901" ||
		smoke.Attempts[0].JobURL != "https://github.com/"+repository+"/runs/901/jobs/903" ||
		smoke.Attempts[1].RunAttempt != 1 || smoke.Attempts[1].Status != api.GitHubProductionSmokeFailed {
		t.Fatalf("wrong rerun history: %+v", smoke.Attempts)
	}

	rebuilt := stage(target, 3, true)
	wrongReport = report
	wrongReport.DeploymentID, wrongReport.Status = rebuilt, api.GitHubProductionSmokeRunning
	reject(wrongReport)
	tick(rebuilt, false)
	assert(rebuilt, 102, api.ReleaseGitHubCheckStaged, "", "0%")
	shift(target, rebuilt, 1, 0, "rolling_out", nil)
	// Both deployments changed traffic. Drain either order.
	for range 2 {
		u, err := outbox.Claim(ctx)
		if err != nil {
			t.Fatal(err)
		}
		if err := syncProductionVerificationCheck(ctx, pool, checks(), u.DeploymentID); err != nil {
			t.Fatal(err)
		}
		if err := outbox.Complete(ctx, u); err != nil {
			t.Fatal(err)
		}
	}
	decision := api.ManualRolloutDecision(api.RolloutRuleAbort5xx, "5xx regression", 0, 1, time.Now().UTC())
	decision.StableDeploymentID = target
	raw, _ := json.Marshal(decision)
	if aborted, _, err := store.RecoverRolloutForDeploymentWithDecision(ctx, app.ID, rebuilt, target, "abort", "HTTP 5xx regression", raw); err != nil ||
		aborted.RolloutState != "aborted" || aborted.TrafficPercent != 0 {
		t.Fatalf("native canary abort: %+v (%v)", aborted, err)
	}
	for range 2 {
		u, err := outbox.Claim(ctx)
		if err != nil {
			t.Fatal(err)
		}
		if err := syncProductionVerificationCheck(ctx, pool, checks(), u.DeploymentID); err != nil {
			t.Fatal(err)
		}
		if err := outbox.Complete(ctx, u); err != nil {
			t.Fatal(err)
		}
	}
	assert(rebuilt, 102, api.ReleaseGitHubCheckAborted, "failure", "HTTP 5xx regression")
	assert(rebuilt, 102, api.ReleaseGitHubCheckAborted, "failure", "Restored predecessor "+target)
	if err := syncProductionVerificationCheck(ctx, pool, checks(), target); err != nil {
		t.Fatal(err)
	}
	assert(rebuilt, 102, api.ReleaseGitHubCheckAborted, "failure", "Restored predecessor "+target)
	assertDelivery(rebuilt, "suppressed")
	withoutWorkflow := stage(target, 4, false)
	check, err := store.ReadGitHubProductionCheck(ctx, withoutWorkflow)
	if err != nil || check.WorkflowDelivery != nil {
		t.Fatalf("release opted in implicitly: %+v (%v)", check.WorkflowDelivery, err)
	}
	mu.Lock()
	defer mu.Unlock()
	if creates != 2 {
		t.Fatalf("GitHub created %d runs for two exact deployments", creates)
	}
	if deploymentPosts != 1 || statusPosts != 1 || hook.Payload["gregale_event_id"] != eventID ||
		hook.Payload["gregale_deployment_id"] != target || hook.Payload["gregale_commit_sha"] != sha ||
		hook.Payload["gregale_verification_attempt_id"] != attempt || hook.Payload["gregale_production_url"] != productionURL {
		t.Fatalf("workflow publications or payload were wrong: %d deployments, %d statuses, %+v", deploymentPosts, statusPosts, hook.Payload)
	}
}
