// adr: 20261207161113 §1 — docker: true is admitted where the operator
// turned it on, for ephemeral and persistent agent, ubuntu, image and
// template sessions with at least SandboxDockerRAMMBMin, and is shown on
// reads.
package sandboxes_test

import (
	"net/http"
	"strings"
	"testing"

	"github.com/onebox-faas/faas/pkg/api"
)

func TestCreateStoresDocker(t *testing.T) {
	f := newFixture(t)
	f.h.Docker = true
	sb, code := f.create(t, pro(), `{"preset":"codex","docker":true}`)
	if code != http.StatusCreated || !f.store.admitted.Docker || !sb.Docker || f.store.admitted.RAMMB < api.SandboxDockerRAMMBMin {
		t.Fatalf("create = %d admitted %v (ram %d) view %v", code, f.store.admitted.Docker, f.store.admitted.RAMMB, sb.Docker)
	}
	if _, code := f.create(t, pro(), `{"preset":"codex"}`); code != http.StatusCreated || f.store.admitted.Docker {
		t.Fatalf("unset = %d admitted %v", code, f.store.admitted.Docker)
	}
	// §4: a persistent session keeps Docker's data on its volume.
	f.h.Persistent = true
	sb, code = f.create(t, pro(), `{"preset":"codex","kind":"persistent","docker":true}`)
	if code != http.StatusCreated || !f.store.admitted.Docker || !sb.Docker || f.store.admitted.RAMMB < api.SandboxDockerRAMMBMin {
		t.Fatalf("persistent = %d admitted %v (ram %d) view %v", code, f.store.admitted.Docker, f.store.admitted.RAMMB, sb.Docker)
	}
}

func TestCreateRefusesDocker(t *testing.T) {
	f := newFixture(t)
	refused := func(body string) (int, string) {
		t.Helper()
		var p api.Problem
		code := f.call(t, f.h.Create, pro(), http.MethodPost, "/v1/sandboxes", body, "", &p)
		return code, p.Detail
	}
	if code, detail := refused(`{"preset":"codex","docker":true}`); code != http.StatusUnprocessableEntity || !strings.Contains(detail, "not on for this control plane") {
		t.Fatalf("flag off = %d %q, want 422 sandbox_unsupported", code, detail)
	}
	f.h.Docker = true
	f.h.Persistent = true
	for _, tc := range []struct {
		name, body string
		code       int
		detail     string
	}{
		{"persistent with too little RAM", `{"preset":"codex","kind":"persistent","ram_mb":512,"docker":true}`, http.StatusBadRequest, "at least 1024"},
		{"too little RAM", `{"preset":"codex","ram_mb":512,"docker":true}`, http.StatusBadRequest, "at least 1024"},
	} {
		if code, detail := refused(tc.body); code != tc.code || !strings.Contains(detail, tc.detail) {
			t.Errorf("%s = %d %q, want %d naming %q", tc.name, code, detail, tc.code, tc.detail)
		}
	}
	// A plan whose RAM cap is under Docker's minimum is a limit error that
	// names the cap (CLAUDE.md: limit, observed value, docs URL).
	f.h.EphemeralShape = func(api.Plan) api.SandboxEphemeralShape { return api.SandboxEphemeralShape{RAMMBMax: 512} }
	var p api.Problem
	code := f.call(t, f.h.Create, pro(), http.MethodPost, "/v1/sandboxes", `{"preset":"codex","docker":true}`, "", &p)
	if code != http.StatusForbidden || p.Code != "agent_limit" || !strings.Contains(p.Detail+p.Title, "AgentRunRAMMBMax") {
		t.Fatalf("plan cap under the minimum = %d %+v, want 403 agent_limit naming AgentRunRAMMBMax", code, p)
	}
}
