package sandboxes_test

// adr: 20261226180000 amendment 1 — an account starts at most
// SandboxCreatesPerMinute sessions a minute, by create and batch create
// together, however few it holds open.

import (
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/state"
	agentstore "github.com/onebox-faas/faas/pkg/state/agents"
)

func TestCreatePaceBoundsChurn(t *testing.T) {
	f := newFixture(t)
	perMinute := api.SandboxCreatesPerMinute[api.PlanPro.PlanIndex()]
	create := func() (int, api.Problem) {
		t.Helper()
		code, p, _ := createWith(t, f, pro(), `{"preset":"codex"}`)
		// The session ends at once, so no cap on open sessions is near.
		f.store.sessions = nil
		return code, p
	}
	for i := range perMinute {
		if code, p := create(); code != http.StatusCreated {
			t.Fatalf("create %d of %d a minute = %d %+v", i+1, perMinute, code, p)
		}
	}
	code, p := create()
	if code != http.StatusTooManyRequests || p.Code != api.CodeAgentLimit ||
		!strings.Contains(p.Detail, fmt.Sprintf("%d new sandbox sessions a minute", perMinute)) ||
		!strings.Contains(p.Detail, "SandboxCreatesPerMinute") {
		t.Fatalf("a create past the pace = %d %+v", code, p)
	}
	// A batch draws on the same pace, and a refused one uses none of it.
	if code := f.call(t, f.h.BatchCreate, pro(), http.MethodPost, "/v1/sandboxes:batch_create", `{"count":2,"preset":"codex"}`, "", &p); code != http.StatusTooManyRequests {
		t.Fatalf("a batch past the pace = %d %+v", code, p)
	}
	// The pace refills with time: a second gives back a sixtieth of it.
	f.now = f.now.Add(time.Second + time.Millisecond)
	for i := range perMinute / 60 {
		if code, p := create(); code != http.StatusCreated {
			t.Fatalf("create %d after a second = %d %+v", i+1, code, p)
		}
	}
	if code, p := create(); code != http.StatusTooManyRequests {
		t.Fatalf("a create past the refilled pace = %d %+v", code, p)
	}
}

// A create the store refuses started no VM, so it uses none of the pace: a
// client retrying at a cap on open sessions is not then refused for pace.
func TestCreatePaceGivesBackWhatTheStoreRefused(t *testing.T) {
	f := newFixture(t)
	idx := api.PlanPro.PlanIndex()
	f.store.queued = api.AgentRunQueuedPerAccount[idx]
	for range api.SandboxCreatesPerMinute[idx] + 1 {
		if code, p, _ := createWith(t, f, pro(), `{"preset":"codex"}`); code != http.StatusTooManyRequests || strings.Contains(p.Detail, "SandboxCreatesPerMinute") {
			t.Fatalf("a create at the queued cap = %d %+v", code, p)
		}
	}
	f.store.queued = 0
	if code, p, _ := createWith(t, f, pro(), `{"preset":"codex"}`); code != http.StatusCreated {
		t.Fatalf("a create after the refusals = %d %+v", code, p)
	}
}

func TestCreatePaceAnswersWhenToRetry(t *testing.T) {
	p := api.ErrSandboxCreateRate(api.PlanFree, 10, 5500*time.Millisecond)
	if p.Status != http.StatusTooManyRequests || len(p.HasHeader("Retry-After")) != 1 || p.HasHeader("Retry-After")[0] != "6" || !strings.Contains(p.Detail, "retry after 6 s") {
		t.Fatalf("problem = %+v", p)
	}
}

func wantPaced(t *testing.T, what string, code int, p api.Problem) {
	t.Helper()
	if code != http.StatusTooManyRequests || p.Code != api.CodeAgentLimit || !strings.Contains(p.Detail, "SandboxCreatesPerMinute") {
		t.Fatalf("%s past the pace = %d %+v, want 429 for SandboxCreatesPerMinute", what, code, p)
	}
}

// Forks draw on the pace by their count, and a refused fork starts none.
func TestCreatePaceCoversForks(t *testing.T) {
	f := newFixture(t)
	f.h.Persistent = true
	src, _ := f.create(t, pro(), `{"preset":"codex","kind":"persistent"}`)
	for i := range f.store.sessions {
		f.store.sessions[i].State = agentstore.SandboxReady
	}
	held := len(f.store.sessions)
	f.h.UseUpCreatePace(pro())
	var p api.Problem
	code := f.call(t, f.h.Fork, pro(), http.MethodPost, "", `{"count":2,"kind":"persistent"}`, src.ID, &p)
	wantPaced(t, "a fork", code, p)
	if len(f.store.sessions) != held {
		t.Fatalf("a refused fork left %d sessions, want %d", len(f.store.sessions), held)
	}
	f.now = f.now.Add(time.Minute)
	var got api.ForkSandboxResponse
	if code := f.call(t, f.h.Fork, pro(), http.MethodPost, "", `{"count":2,"kind":"persistent"}`, src.ID, &got); code != http.StatusAccepted || len(got.Forks) != 2 {
		t.Fatalf("a fork a minute later = %d %+v", code, got)
	}
}

// A start from a checkpoint draws on the pace too.
func TestCreatePaceCoversCheckpointStarts(t *testing.T) {
	f, cs := checkpointFixture(t, readyCheckpoint())
	f.h.UseUpCreatePace(pro())
	var p api.Problem
	code := f.call(t, f.h.StartCheckpoint, pro(), http.MethodPost, "/v1/sandbox-checkpoints/warm/start", `{"count":2}`, "warm", &p)
	wantPaced(t, "a checkpoint start", code, p)
	if cs.started != nil {
		t.Fatalf("a refused start reached the store: %+v", cs.started)
	}
	f.now = f.now.Add(time.Minute)
	if _, code := f.create(t, pro(), `{"checkpoint":"warm"}`); code != http.StatusCreated {
		t.Fatalf("a session from the checkpoint a minute later = %d", code)
	}
}

// A job submitted over the API is a VM start: it draws on the pace, and a
// refused one admits nothing. A rerun is one too: without it one job rerun
// under new keys starts VMs without end.
func TestCreatePaceCoversJobSubmits(t *testing.T) {
	const snapshotID = "5d0f6b8e-3f43-4c43-9f5e-0b8f0c1d2e3f"
	f := newFixture(t)
	unpacked := int64(1024)
	f.store.snapshots = []agentstore.SandboxSnapshot{{
		ID: snapshotID, AccountID: account, SandboxID: uuid.Nil.String(), State: agentstore.SandboxSnapshotReady,
		StorageKey: agentstore.SandboxSnapshotKey(account, snapshotID), Bytes: 512, SHA256: strings.Repeat("b", 64),
		UnpackedBytes: &unpacked, ExpiresAt: f.now.Add(time.Hour),
	}}
	f.h.Jobs = &sandboxJobFixtureStore{sessions: f.store}
	f.h.JobClient = api.NewClient("http://127.0.0.1:1", "")
	post := func(handler func(http.ResponseWriter, *http.Request, state.Account), target, id, key, body string) (int, api.Problem, api.SandboxJob) {
		t.Helper()
		r := httptest.NewRequest(http.MethodPost, target, strings.NewReader(body))
		r.Header.Set("Idempotency-Key", key)
		if id != "" {
			r.SetPathValue("id", id)
		}
		w := httptest.NewRecorder()
		handler(w, r, pro())
		var p api.Problem
		var job api.SandboxJob
		if w.Code >= 300 {
			_ = json.Unmarshal(w.Body.Bytes(), &p)
		} else if err := json.Unmarshal(w.Body.Bytes(), &job); err != nil {
			t.Fatalf("%s = %d %s", target, w.Code, w.Body)
		}
		return w.Code, p, job
	}
	body := `{"snapshot_id":"` + snapshotID + `","command":["true"]}`
	code, p, job := post(f.h.CreateJob, "/v1/sandbox-jobs", "", "first", body)
	if code != http.StatusAccepted {
		t.Fatalf("a job within the pace = %d %+v", code, p)
	}
	admitted := len(f.store.sessions)
	f.h.UseUpCreatePace(pro())
	code, p, _ = post(f.h.CreateJob, "/v1/sandbox-jobs", "", "second", body)
	wantPaced(t, "a job submit", code, p)
	code, p, _ = post(f.h.RerunJob, "/v1/sandbox-jobs/"+job.ID+"/rerun", job.ID, "rerun", "")
	wantPaced(t, "a rerun", code, p)
	if len(f.store.sessions) != admitted {
		t.Fatalf("refused jobs left %d sessions, want %d", len(f.store.sessions), admitted)
	}
	// A replay of a key that was admitted is answered, not paced.
	if code, p, again := post(f.h.CreateJob, "/v1/sandbox-jobs", "", "first", body); code != http.StatusAccepted || again.ID != job.ID {
		t.Fatalf("a replay past the pace = %d %+v", code, p)
	}
}
