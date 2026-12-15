// adr: 20261207161113 §8 — a sandbox job takes docker: true; its session,
// a rerun and a debug session are admitted with Docker, and a daemon that
// does not start fails the job with the guest's reason.
package sandboxes_test

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"

	"github.com/onebox-faas/faas/pkg/api"
	agentstore "github.com/onebox-faas/faas/pkg/state/agents"
)

func TestSandboxJobDockerReachesItsSessions(t *testing.T) {
	const snapshotID = "5d0f6b8e-3f43-4c43-9f5e-0b8f0c1d2e3f"
	f := newFixture(t)
	f.h.Docker = true
	f.h.JobClient = api.NewClient("http://127.0.0.1:1", "")
	unpacked := int64(1024)
	f.store.snapshots = []agentstore.SandboxSnapshot{{
		ID: snapshotID, AccountID: account, SandboxID: uuid.Nil.String(), State: agentstore.SandboxSnapshotReady,
		StorageKey: agentstore.SandboxSnapshotKey(account, snapshotID), Bytes: 512, SHA256: strings.Repeat("b", 64),
		UnpackedBytes: &unpacked, ExpiresAt: f.now.Add(time.Hour),
	}}
	jobs := &sandboxJobFixtureStore{sessions: f.store}
	f.h.Jobs = jobs
	post := func(handler http.HandlerFunc, target, id, key, body string) *httptest.ResponseRecorder {
		t.Helper()
		r := httptest.NewRequest(http.MethodPost, target, strings.NewReader(body))
		r.Header.Set("Idempotency-Key", key)
		if id != "" {
			r.SetPathValue("id", id)
		}
		w := httptest.NewRecorder()
		handler(w, r)
		return w
	}
	admittedDocker := func(what string) {
		t.Helper()
		if a := f.store.admitted; !a.Docker || a.RAMMB < api.SandboxDockerRAMMBMin {
			t.Fatalf("%s admitted docker %v with %d MB", what, a.Docker, a.RAMMB)
		}
	}

	body := `{"snapshot_id":"` + snapshotID + `","command":["docker","compose","up","--abort-on-container-exit"],"docker":true}`
	w := post(func(w http.ResponseWriter, r *http.Request) { f.h.CreateJob(w, r, pro()) }, "/v1/sandbox-jobs", "", "docker-job", body)
	var job api.SandboxJob
	if w.Code != http.StatusAccepted || json.Unmarshal(w.Body.Bytes(), &job) != nil || !job.Docker {
		t.Fatalf("create = %d %s", w.Code, w.Body)
	}
	admittedDocker("job")

	f.store.admitted = agentstore.SandboxAdmission{}
	w = post(func(w http.ResponseWriter, r *http.Request) { f.h.RerunJob(w, r, pro()) },
		"/v1/sandbox-jobs/"+job.ID+"/rerun", job.ID, "docker-rerun", "")
	if w.Code != http.StatusAccepted {
		t.Fatalf("rerun = %d %s", w.Code, w.Body)
	}
	admittedDocker("rerun")

	f.store.admitted = agentstore.SandboxAdmission{}
	w = post(func(w http.ResponseWriter, r *http.Request) { f.h.DebugJob(w, r, pro()) },
		"/v1/sandbox-jobs/"+job.ID+"/debug", job.ID, "docker-debug", "")
	if w.Code != http.StatusCreated {
		t.Fatalf("debug = %d %s", w.Code, w.Body)
	}
	admittedDocker("debug session")

	// Dark until the operator turns Docker on.
	f.h.Docker = false
	w = post(func(w http.ResponseWriter, r *http.Request) { f.h.CreateJob(w, r, pro()) }, "/v1/sandbox-jobs", "", "docker-off", body)
	var problem api.Problem
	if json.Unmarshal(w.Body.Bytes(), &problem) != nil || problem.Code != api.CodeSandboxUnsupported {
		t.Fatalf("docker off = %d %s", w.Code, w.Body)
	}
}

func TestSandboxJobWhoseDockerDidNotStartShowsWhy(t *testing.T) {
	f := newFixture(t)
	f.h.Docker = true
	sb, status := f.create(t, pro(), `{"preset":"codex","docker":true}`)
	if status != http.StatusCreated {
		t.Fatalf("create sandbox = %d", status)
	}
	const reason = "this image has no Docker Engine"
	f.store.sessions[0].State = agentstore.SandboxFailed
	f.store.sessions[0].OutcomeCode, f.store.sessions[0].OutcomeMessage = "docker_unavailable", reason
	request := agentstore.SandboxJobInput{CreateSandboxJobRequest: api.CreateSandboxJobRequest{Command: []string{"make", "test"}, Docker: true}}
	f.h.Jobs = &sandboxJobFixtureStore{sessions: f.store,
		job: agentstore.SandboxJob{ID: jobID, AccountID: account, SandboxID: sb.ID, State: api.SandboxJobQueued, Request: request}}
	f.h.JobClient = api.NewClient("http://127.0.0.1:1", "")
	for range 2 {
		if err := f.h.ProcessJob(t.Context()); err != nil {
			t.Fatal(err)
		}
	}
	job, err := f.h.Jobs.SandboxJob(t.Context(), account, jobID)
	if err != nil {
		t.Fatal(err)
	}
	failure := job.View().Failure
	if job.State != api.SandboxJobFailed || failure == nil || failure.Code != api.CodeSandboxDockerUnavailable ||
		failure.Phase != api.SandboxJobPhaseProvisioning || !strings.Contains(failure.Message, reason) ||
		!strings.Contains(failure.NextAction, "docker-ce") {
		t.Fatalf("job %s failure %+v", job.State, failure)
	}
}
