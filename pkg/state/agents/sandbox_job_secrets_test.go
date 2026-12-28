package agents_test

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/google/uuid"

	"github.com/onebox-faas/faas/migrations"
	"github.com/onebox-faas/faas/pkg/agekey"
	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/apid/sandboxes"
	"github.com/onebox-faas/faas/pkg/db/pgtest"
	"github.com/onebox-faas/faas/pkg/sandboxproto"
	"github.com/onebox-faas/faas/pkg/sandboxtoken"
	"github.com/onebox-faas/faas/pkg/secretbox"
	"github.com/onebox-faas/faas/pkg/state"
	"github.com/onebox-faas/faas/pkg/state/agents"
	"github.com/onebox-faas/faas/pkg/storage"
)

type fixtureJobSecretEnvironments struct {
	project, environment string
}

func (f fixtureJobSecretEnvironments) ProjectBySlug(_ context.Context, acct, slug string) (state.Project, error) {
	if acct != account || slug != "demo" {
		return state.Project{}, state.ErrNotFound
	}
	return state.Project{ID: f.project}, nil
}

func (f fixtureJobSecretEnvironments) ProjectEnvironmentBySlug(_ context.Context, acct, project, slug string) (state.ProjectEnvironment, error) {
	if acct != account || project != f.project || slug != "test" {
		return state.ProjectEnvironment{}, state.ErrNotFound
	}
	return state.ProjectEnvironment{ID: f.environment}, nil
}

func TestSandboxJobSecretDispatchRotationAndRevocation(t *testing.T) {
	pool, store := agentdFixture(t)
	ctx := t.Context()
	env := fixtureJobSecretEnvironments{project: uuid.NewString(), environment: uuid.NewString()}
	if _, err := pool.Exec(ctx, "CREATE TABLE project_environments (id uuid PRIMARY KEY, account_id uuid NOT NULL, slug text NOT NULL)"); err != nil {
		t.Fatal(err)
	}
	if _, err := pool.Exec(ctx, "INSERT INTO project_environments (id, account_id, slug) VALUES ($1, $2, 'test')", env.environment, account); err != nil {
		t.Fatal(err)
	}
	raw, err := migrations.FS.ReadFile("20261208094833500_sandbox_job_secrets.sql")
	if err != nil {
		t.Fatal(err)
	}
	if err := pgtest.ExecMigration(ctx, t, pool, string(raw), true); err != nil {
		t.Fatal(err)
	}
	source, _, err := store.ReserveSandboxSourceSnapshot(ctx, agents.SnapshotReservation{
		AccountID: account, SnapshotID: uuid.NewString(), MaxBytes: 100, QuotaBytes: 1000, ExpiresAt: time.Now().Add(time.Hour),
	}, digest)
	if err != nil {
		t.Fatal(err)
	}
	if err := store.CompleteSandboxSourceSnapshot(ctx, source.ID, source.StorageKey, 10, digest, 10); err != nil {
		t.Fatal(err)
	}
	tokens, err := sandboxtoken.NewIssuer(bytes.Repeat([]byte{1}, 32))
	if err != nil {
		t.Fatal(err)
	}
	identity, err := agekey.GenerateClassicIdentity()
	if err != nil {
		t.Fatal(err)
	}
	files, err := storage.NewLocalStorageBackend(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	acct := state.Account{ID: account, Plan: api.PlanPro}
	var opened atomic.Int32
	h := &sandboxes.Handler{
		Store: store, Jobs: store, Tokens: tokens, Files: files,
		JobAccount: func(context.Context, string) (state.Account, error) { return acct, nil },
		JobSecrets: &sandboxes.SandboxJobSecretService{
			Enabled: true, Vault: store, Environments: env,
			Seal: func(namespace string, value []byte) ([]byte, error) {
				return secretbox.SealBytes(identity.Recipient(), namespace, value, api.SandboxJobSecretMaxBytes)
			},
			Open: func(value []byte) (string, []byte, error) {
				opened.Add(1)
				return secretbox.OpenBytesMulti([]*agekey.Identity{identity}, value)
			},
			Authorize: func(r *http.Request) *api.Problem {
				if r.Header.Get("Authorization") == "Bearer allowed" {
					return nil
				}
				return api.NewProblem(http.StatusForbidden, api.CodeForbidden, "Scope required", "secrets:read")
			},
		},
	}
	const firstValue = "test-provider-token-before-rotation"
	const secondValue = "test-provider-token-after-rotation"
	var expected atomic.Value
	expected.Store(firstValue)
	var authenticated, dispatches atomic.Int32
	provider := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("Authorization") != "Bearer "+expected.Load().(string) {
			w.WriteHeader(http.StatusUnauthorized)
			return
		}
		authenticated.Add(1)
		w.WriteHeader(http.StatusNoContent)
	}))
	defer provider.Close()

	mux := http.NewServeMux()
	hook := func(handler func(http.ResponseWriter, *http.Request, state.Account)) http.HandlerFunc {
		return func(w http.ResponseWriter, r *http.Request) { handler(w, r, acct) }
	}
	mux.HandleFunc("PUT /v1/sandbox-job-secrets/{project}/{environment}/{key}", hook(h.PutJobSecret))
	mux.HandleFunc("DELETE /v1/sandbox-job-secrets/{project}/{environment}/{key}", hook(h.RevokeJobSecret))
	mux.HandleFunc("GET /v1/sandbox-jobs/{id}", hook(h.GetJob))
	mux.HandleFunc("GET /v1/sandbox-jobs/{id}/logs", hook(h.JobLogs))
	mux.HandleFunc("POST /v1/sandbox-snapshots/{id}/archive-link", hook(h.CreateArchiveLink))
	mux.HandleFunc("POST /v1/sandbox-jobs", hook(h.CreateJob))
	mux.HandleFunc("POST /v1/sandbox-jobs/check", hook(h.CheckJob))
	mux.HandleFunc("POST /v1/sandbox-jobs/{id}/rerun", hook(h.RerunJob))
	mux.HandleFunc("POST /v1/sandboxes/{id}/exec", func(w http.ResponseWriter, r *http.Request) {
		dispatches.Add(1)
		var request struct {
			Env map[string]string `json:"env"`
		}
		if err := json.NewDecoder(r.Body).Decode(&request); err != nil || len(request.Env) != 1 {
			t.Error("unexpected command environment")
			w.WriteHeader(http.StatusBadRequest)
			return
		}
		probe, err := http.NewRequestWithContext(r.Context(), http.MethodGet, provider.URL, nil)
		if err != nil {
			w.WriteHeader(http.StatusInternalServerError)
			return
		}
		probe.Header.Set("Authorization", "Bearer "+request.Env["TOKEN"])
		res, err := provider.Client().Do(probe)
		if err != nil {
			w.WriteHeader(http.StatusBadGateway)
			return
		}
		res.Body.Close()
		if res.StatusCode != http.StatusNoContent {
			w.WriteHeader(http.StatusBadGateway)
			return
		}
		_ = json.NewEncoder(w).Encode(sandboxproto.ExecResult{Handle: "provider-test"})
	})
	mux.HandleFunc("GET /v1/sandboxes/{id}/exec/{handle}", func(w http.ResponseWriter, _ *http.Request) {
		_ = json.NewEncoder(w).Encode(sandboxproto.ExecOutput{Command: sandboxproto.Command{Handle: "provider-test"}, Stdout: []byte("provider accepted the credential")})
	})
	control := httptest.NewServer(mux)
	defer control.Close()
	h.JobClient = api.NewClient(control.URL, "worker")
	client := api.NewClient(control.URL, "allowed")
	unprivileged := api.NewClient(control.URL, "deploy-only")
	path, problem := api.ParseSandboxJobSecretPath("demo/test/PROVIDER_TOKEN")
	if problem != nil {
		t.Fatal(problem)
	}
	set := func(value string) api.SandboxJobSecret {
		t.Helper()
		binding, err := client.PutSandboxJobSecret(ctx, path, value)
		if err != nil {
			t.Fatal(err)
		}
		return binding
	}
	first := set(firstValue)
	if first.Version != 1 || first.Reference != path.String() {
		t.Fatalf("initial binding = %+v", first)
	}
	row, err := store.ReadSandboxJobSecret(ctx, account, first.BindingID)
	if err != nil || bytes.Contains(row.Ciphertext, []byte(firstValue)) || len(row.Ciphertext) == 0 {
		t.Fatal("expected a sealed value in the vault", err)
	}
	if _, err := store.ReadSandboxJobSecret(ctx, other, first.BindingID); !errors.Is(err, agents.ErrNotFound) {
		t.Fatalf("cross-account lookup = %v", err)
	}
	assertCode := func(err error, code string) {
		t.Helper()
		var problem *api.APIError
		if !errors.As(err, &problem) || problem.Problem.Code != code {
			t.Fatalf("expected %s, got %v", code, err)
		}
	}
	req := api.CreateSandboxJobRequest{SnapshotID: source.ID, Command: []string{"test-provider"},
		Secrets: []api.SandboxJobSecretRef{{Env: "TOKEN", Reference: path.String()}}}
	checkRequest := api.SandboxJobCheckRequest{CreateSandboxJobRequest: req}
	_, err = unprivileged.CheckSandboxJob(ctx, checkRequest)
	assertCode(err, api.CodeForbidden)
	check, err := client.CheckSandboxJob(ctx, checkRequest)
	if err != nil || check.Source.SnapshotID != source.ID || len(check.Secrets) != 1 || check.Secrets[0] != req.Secrets[0] {
		t.Fatalf("secret preflight = %+v, %v", check, err)
	}
	var jobRows, sessionRows int
	if err := pool.QueryRow(ctx, "SELECT (SELECT count(*) FROM sandbox_jobs), (SELECT count(*) FROM sandbox_sessions)").Scan(&jobRows, &sessionRows); err != nil {
		t.Fatal(err)
	}
	if jobRows != 0 || sessionRows != 0 || opened.Load() != 0 {
		t.Fatalf("preflight created resources or opened secrets: jobs=%d sessions=%d opens=%d", jobRows, sessionRows, opened.Load())
	}
	_, err = unprivileged.CreateSandboxJob(ctx, "denied", req)
	assertCode(err, api.CodeForbidden)
	initial, err := client.CreateSandboxJob(ctx, "initial", req)
	if err != nil {
		t.Fatal(err)
	}
	if prob := h.CheckJobSandboxAccess(ctx, account, initial.SandboxID); prob == nil || prob.Status != http.StatusForbidden {
		t.Fatalf("direct session access = %v", prob)
	}
	if prob := h.CheckJobSandboxAccess(ctx, account, uuid.NewString()); prob != nil {
		t.Fatalf("ordinary session access = %v", prob)
	}

	step := func(job api.SandboxJob) {
		t.Helper()
		if _, err := pool.Exec(ctx, "UPDATE sandbox_jobs SET next_at = now() WHERE id = $1", job.ID); err != nil {
			t.Fatal(err)
		}
		if err := h.ProcessJob(ctx); err != nil {
			t.Fatal(err)
		}
	}
	run := func(job api.SandboxJob, allowDispatch bool) api.SandboxJob {
		t.Helper()
		claim, found, err := store.ClaimSandbox(ctx, "agentd", uuid.NewString(), ttl, maxLive(10))
		if err != nil || !found || claim.ID != job.SandboxID {
			t.Fatalf("claim = %s, %t, %v", claim.ID, found, err)
		}
		if err := store.MarkSandboxReady(ctx, claim.ID, claim.LeaseToken, "test-node", "test-instance"); err != nil {
			t.Fatal(err)
		}
		step(job) // Source restored.
		step(job) // Attempt dispatch.
		if allowDispatch {
			step(job) // Read command's exit status.
		}
		if err := store.FinishSandbox(ctx, claim.ID, claim.LeaseToken, agents.SandboxClosed, "closed", ""); err != nil {
			t.Fatal(err)
		}
		step(job) // Close the job receipt.
		view, err := client.GetSandboxJob(ctx, job.ID)
		if err != nil {
			t.Fatal(err)
		}
		payload, err := json.Marshal(view)
		if err != nil || strings.Contains(string(payload), firstValue) || strings.Contains(string(payload), secondValue) {
			t.Fatal("receipt contained secret material or could not be read")
		}
		return view
	}
	initial = run(initial, true)
	if initial.State != api.SandboxJobSucceeded || len(initial.Secrets) != 1 || initial.Secrets[0].Version != 1 {
		t.Fatalf("initial receipt = %+v", initial)
	}
	_, err = unprivileged.ReadSandboxJobLogs(ctx, initial.ID, 0, 0)
	assertCode(err, api.CodeForbidden)
	_, err = unprivileged.RerunSandboxJob(ctx, initial.ID, "denied-rerun")
	assertCode(err, api.CodeForbidden)
	report, err := store.ReserveSandboxSnapshot(ctx, agents.SnapshotReservation{
		AccountID: account, SandboxID: initial.SandboxID, SnapshotID: uuid.NewString(),
		MaxBytes: 100, QuotaBytes: 1000, ExpiresAt: time.Now().Add(time.Hour),
	})
	if err != nil {
		t.Fatal(err)
	}
	if err := store.CompleteSandboxSnapshot(ctx, report.ID, 10, digest); err != nil {
		t.Fatal(err)
	}
	_, err = unprivileged.CreateSandboxArchiveLink(ctx, report.ID)
	assertCode(err, api.CodeForbidden)
	if _, err := client.CreateSandboxArchiveLink(ctx, report.ID); err != nil {
		t.Fatal(err)
	}
	_, err = store.CreateSandboxJob(ctx, sandboxAdmission(agents.SandboxAdmission{WorkspaceSnapshotID: report.ID}), "restore-confidential-report", agents.SandboxJobInput{}, time.Now().Add(time.Hour))
	if !errors.Is(err, agents.ErrSnapshotUnavailable) {
		t.Fatalf("confidential report could be used as an ordinary workspace: %v", err)
	}
	if _, err := pool.Exec(ctx, "UPDATE sandbox_jobs SET expires_at = now() WHERE id = $1", initial.ID); err != nil {
		t.Fatal(err)
	}
	if err := store.PruneSandboxJobs(ctx); err != nil {
		t.Fatal(err)
	}
	if prob := h.CheckJobSandboxAccess(ctx, account, initial.SandboxID); prob == nil || prob.Status != http.StatusForbidden {
		t.Fatalf("job isolation disappeared while the archive was retained: %v", prob)
	}

	rerun, err := client.RerunSandboxJob(ctx, initial.ID, "rerun")
	if err != nil {
		t.Fatal(err)
	}
	rotated := set(secondValue)
	if rotated.BindingID != first.BindingID || rotated.Version != 2 {
		t.Fatalf("rotation changed binding identity or failed to advance version: %+v", rotated)
	}
	expected.Store(secondValue)
	rerun = run(rerun, true)
	if rerun.State != api.SandboxJobSucceeded || len(rerun.Secrets) != 1 || rerun.Secrets[0].Version != 2 {
		t.Fatalf("rerun receipt = %+v", rerun)
	}
	queued, err := client.RerunSandboxJob(ctx, initial.ID, "queued-before-revocation")
	if err != nil {
		t.Fatal(err)
	}
	if err := client.RevokeSandboxJobSecret(ctx, path); err != nil {
		t.Fatal(err)
	}
	_, err = client.CheckSandboxJob(ctx, checkRequest)
	assertCode(err, api.CodeSandboxJobSecretUnavailable)
	_, err = client.CreateSandboxJob(ctx, "submit-revoked", req)
	assertCode(err, api.CodeSandboxJobSecretUnavailable)
	recreated := set("test-provider-recreated")
	if recreated.BindingID == first.BindingID || recreated.Version != 1 {
		t.Fatalf("recreated binding = %+v", recreated)
	}
	blocked := run(queued, false)
	if blocked.State != api.SandboxJobFailed || blocked.Failure == nil || blocked.Failure.Code != api.CodeSandboxJobSecretUnavailable {
		t.Fatalf("revoked receipt = %+v", blocked)
	}
	if dispatches.Load() != 2 || authenticated.Load() != 2 {
		t.Fatalf("dispatches=%d authenticated=%d", dispatches.Load(), authenticated.Load())
	}
	_, err = client.RerunSandboxJob(ctx, initial.ID, "recreated-with-old-binding")
	assertCode(err, api.CodeSandboxJobSecretUnavailable)
}
