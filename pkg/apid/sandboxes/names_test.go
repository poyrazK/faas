package sandboxes_test

// adr: 20261224200000 §1 — a name finds the account's open session, and
// get_or_create answers with it or creates one.

import (
	"net/http"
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
		`{"name":"a","checkpoint":"00000000-0000-0000-0000-000000000001"}`,
	} {
		if _, code := f.create(t, pro(), body); code/100 != 4 {
			t.Errorf("%s: create = %d, want a 4xx", body, code)
		}
	}
	if len(f.store.sessions) != 0 {
		t.Fatalf("refused creates left sessions: %+v", f.store.sessions)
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
