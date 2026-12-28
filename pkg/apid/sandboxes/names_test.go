package sandboxes_test

// adr: 20261224200000 §1 — a name finds the account's open session, and
// get_or_create answers with it or creates one.

import (
	"net/http"
	"slices"
	"strings"
	"testing"

	"github.com/onebox-faas/faas/pkg/api"
	agentstore "github.com/onebox-faas/faas/pkg/state/agents"
)

func TestCreateGetOrCreate(t *testing.T) {
	f := newFixture(t)
	const body = `{"preset":"codex","name":"triage-1","get_or_create":true}`
	first, code := f.create(t, pro(), body)
	if code != http.StatusCreated || first.Name != "triage-1" || first.Token == "" || first.Reused {
		t.Fatalf("first create = %d %+v", code, first)
	}
	again, code := f.create(t, pro(), body)
	if code != http.StatusOK || again.ID != first.ID || again.Token == "" || !again.Reused {
		t.Fatalf("second create = %d %+v, want the open session with a token", code, again)
	}
	if _, code = f.create(t, pro(), `{"preset":"codex","name":"triage-1"}`); code != http.StatusConflict {
		t.Fatalf("a taken name without get_or_create = %d, want 409", code)
	}
	// A create that wins between the lookup and the insert is answered with.
	f.store.nameRace = true
	if raced, code := f.create(t, pro(), body); code != http.StatusOK || raced.ID != first.ID {
		t.Fatalf("raced create = %d %+v", code, raced)
	}
	// Another tenant's session is never handed over.
	if _, code = f.create(t, pro(), `{"preset":"codex","name":"triage-1","get_or_create":true,"tenant":"`+tenant+`"}`); code != http.StatusConflict {
		t.Fatalf("another tenant's name = %d, want 409", code)
	}
	// A close request frees the name.
	now := f.now
	f.store.sessions[0].CloseRequestedAt = &now
	if next, code := f.create(t, pro(), body); code != http.StatusCreated || next.ID == first.ID {
		t.Fatalf("create after close = %d %+v", code, next)
	}
}

func TestCreateNameRules(t *testing.T) {
	f := newFixture(t)
	for _, body := range []string{
		`{"preset":"codex","get_or_create":true}`,
		`{"preset":"codex","name":"Triage"}`,
		`{"preset":"codex","name":"-a"}`,
		`{"preset":"codex","name":"a_b"}`,
		`{"checkpoint":"warm","get_or_create":true}`,
	} {
		if _, code := f.create(t, pro(), body); code/100 != 4 {
			t.Errorf("%s: create = %d, want a 4xx", body, code)
		}
	}
	if len(f.store.sessions) != 0 {
		t.Fatalf("refused creates left sessions: %+v", f.store.sessions)
	}
}

// wantNames checks sessions' names in order.
func wantNames(t *testing.T, got []api.Sandbox, want ...string) {
	t.Helper()
	var names []string
	for _, sb := range got {
		names = append(names, sb.Name)
	}
	if !slices.Equal(names, want) {
		t.Fatalf("names = %q, want %q", names, want)
	}
}

// adr: 20261224200000 amendment 2 — a fork, a batch and a checkpoint start
// take a name, numbered for several sessions; one taken name starts none.
func TestForkNames(t *testing.T) {
	f := newFixture(t)
	f.h.Persistent = true
	src, _ := f.create(t, pro(), `{"preset":"codex","kind":"persistent","name":"src"}`)
	f.store.sessions[0].State = agentstore.SandboxReady
	fork := func(body string, out any) int {
		return f.call(t, f.h.Fork, pro(), http.MethodPost, "", body, src.ID, out)
	}
	var got api.ForkSandboxResponse
	if code := fork(`{"name":"idea"}`, &got); code != http.StatusAccepted {
		t.Fatalf("a named fork = %d", code)
	}
	wantNames(t, got.Forks, "idea")
	got = api.ForkSandboxResponse{}
	if code := fork(`{"name":"idea","count":2}`, &got); code != http.StatusAccepted {
		t.Fatalf("two named forks = %d", code)
	}
	wantNames(t, got.Forks, "idea-1", "idea-2")
	got = api.ForkSandboxResponse{}
	if code := fork(`{}`, &got); code != http.StatusAccepted {
		t.Fatalf("an unnamed fork = %d", code)
	}
	wantNames(t, got.Forks, "")
	open := len(f.store.sessions)
	var p api.Problem
	if code := fork(`{"name":"idea","count":3}`, &p); code != http.StatusConflict || p.Code != api.CodeSandboxNameTaken || !strings.Contains(p.Detail, `"idea-1"`) {
		t.Fatalf("a taken numbered name = %d %+v", code, p)
	}
	for _, body := range []string{`{"name":"Idea"}`, `{"count":2,"name":"` + strings.Repeat("a", 62) + `"}`} {
		if code := fork(body, &p); code != http.StatusBadRequest {
			t.Errorf("%s = %d, want 400", body, code)
		}
	}
	if len(f.store.sessions) != open {
		t.Fatal("a refused fork left sessions")
	}
}

func TestBatchNames(t *testing.T) {
	f := newFixture(t)
	batch := func(body string, out any) int {
		return f.call(t, f.h.BatchCreate, pro(), http.MethodPost, "/v1/sandboxes:batch_create", body, "", out)
	}
	var got api.CreateSandboxesResponse
	if code := batch(`{"preset":"codex","name":"eval","count":2}`, &got); code != http.StatusCreated {
		t.Fatalf("a named batch = %d", code)
	}
	wantNames(t, got.Sandboxes, "eval-1", "eval-2")
	now := f.now
	for i := range f.store.sessions {
		if f.store.sessions[i].Name == "eval-1" {
			f.store.sessions[i].CloseRequestedAt = &now
		}
	}
	var p api.Problem
	if code := batch(`{"preset":"codex","name":"eval","count":2}`, &p); code != http.StatusConflict || !strings.Contains(p.Detail, `"eval-2"`) || len(f.store.sessions) != 2 {
		t.Fatalf("a batch with one taken name = %d %+v, %d sessions", code, p, len(f.store.sessions))
	}
	if code := batch(`{"preset":"codex","name":"x","get_or_create":true,"count":1}`, &p); code != http.StatusBadRequest {
		t.Fatalf("get_or_create in a batch = %d", code)
	}
}

func TestCheckpointStartNames(t *testing.T) {
	f, cs := checkpointFixture(t, readyCheckpoint())
	var got api.StartSandboxCheckpointResponse
	if code := f.call(t, f.h.StartCheckpoint, pro(), http.MethodPost, "", `{"name":"run","count":2}`, "warm", &got); code != http.StatusAccepted {
		t.Fatalf("a named start = %d", code)
	}
	wantNames(t, got.Sessions, "run-1", "run-2")
	var p api.Problem
	if code := f.call(t, f.h.StartCheckpoint, pro(), http.MethodPost, "", `{"name":"run-2"}`, "warm", &p); code != http.StatusConflict || p.Code != api.CodeSandboxNameTaken {
		t.Fatalf("a start under a taken name = %d %+v", code, p)
	}
	// Through create it also gets the open session of the name.
	const body = `{"checkpoint":"warm","name":"solo","get_or_create":true}`
	first, code := f.create(t, pro(), body)
	if code != http.StatusCreated || first.Name != "solo" {
		t.Fatalf("create from a checkpoint = %d %+v", code, first)
	}
	cs.started = nil
	if again, code := f.create(t, pro(), body); code != http.StatusOK || again.ID != first.ID || !again.Reused || cs.started != nil {
		t.Fatalf("get_or_create = %d %+v", code, again)
	}
	if _, code := f.create(t, pro(), `{"checkpoint":"warm","name":"solo"}`); code != http.StatusConflict {
		t.Fatalf("a taken name = %d", code)
	}
}

// A session from a tenant's checkpoint has that tenant: the same request finds
// it again, and one for no tenant or from another's checkpoint does not.
func TestCheckpointGetOrCreateOfATenant(t *testing.T) {
	k := readyCheckpoint()
	k.TenantID = tenant
	f, cs := checkpointFixture(t, k)
	const body = `{"checkpoint":"warm","name":"solo","get_or_create":true}`
	first, code := f.create(t, pro(), body)
	if code != http.StatusCreated {
		t.Fatalf("create = %d", code)
	}
	if again, code := f.create(t, pro(), body); code != http.StatusOK || again.ID != first.ID || !again.Reused {
		t.Fatalf("get_or_create = %d %+v", code, again)
	}
	if _, code := f.create(t, pro(), `{"checkpoint":"warm","name":"solo","get_or_create":true,"tenant":"`+tenant+`"}`); code != http.StatusBadRequest {
		t.Fatalf("a tenant with a checkpoint = %d, want 400 whether or not the name is open", code)
	}
	if _, code := f.create(t, pro(), `{"preset":"codex","name":"solo","get_or_create":true}`); code != http.StatusConflict {
		t.Fatalf("a request for no tenant = %d, want 409", code)
	}
	cs.k.TenantID = ""
	if _, code := f.create(t, pro(), body); code != http.StatusConflict {
		t.Fatalf("another source's checkpoint = %d, want 409", code)
	}
}

func TestListByName(t *testing.T) {
	f := newFixture(t)
	sb, _ := f.create(t, pro(), `{"preset":"codex","name":"one"}`)
	f.create(t, pro(), `{"preset":"codex"}`)
	list := func(name string) api.SandboxList {
		var out api.SandboxList
		if code := f.call(t, f.h.List, pro(), http.MethodGet, "/v1/sandboxes?name="+name, "", "", &out); code != http.StatusOK {
			t.Fatalf("list %s = %d", name, code)
		}
		return out
	}
	if got := list("one"); len(got.Items) != 1 || got.Items[0].ID != sb.ID || got.Items[0].Token != "" {
		t.Fatalf("list one = %+v", got)
	}
	if got := list("two"); len(got.Items) != 0 {
		t.Fatalf("list two = %+v", got)
	}
	f.store.sessions[1].State = agentstore.SandboxClosed
	if got := list("one"); len(got.Items) != 0 {
		t.Fatalf("list of an ended session's name = %+v", got)
	}
}
