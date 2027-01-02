// adr: 20270101160500 — briefings go to preset agents, a session does to
// itself only what its creator allowed, and never learns a preview token.
package sandboxes_test

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/state"
	agentstore "github.com/onebox-faas/faas/pkg/state/agents"
	"github.com/onebox-faas/faas/pkg/workloadidentity"
)

func TestSandboxAgentAccessAdmission(t *testing.T) {
	key := &state.APIKey{ID: sandboxCLIAccountKeyID, Scopes: []string{api.ScopeDeployWrite}}
	run := &state.APIKey{ID: sandboxCLIAccountKeyID, AgentRunTokenID: "run", Scopes: []string{api.ScopeDeployWrite}}
	for _, tc := range []struct {
		name, body string
		key        *state.APIKey
		off        bool
		status     int
		code       string
		briefing   bool
		actions    []string
	}{
		{name: "an agent preset", body: `{"preset":"codex"}`, status: http.StatusCreated, briefing: true},
		{name: "declined", body: `{"preset":"codex","briefing":false}`, status: http.StatusCreated},
		{name: "off", body: `{"preset":"codex"}`, off: true, status: http.StatusCreated},
		{name: "asked for while off", body: `{"preset":"codex","briefing":true}`, off: true, status: http.StatusUnprocessableEntity},
		{name: "no agent in the preset", body: `{"preset":"code-interpreter","briefing":true}`, status: http.StatusBadRequest},
		{name: "actions", body: `{"preset":"codex","self_service":["ports","extend"]}`, key: key, status: http.StatusCreated, briefing: true, actions: []string{"extend", "ports"}},
		{name: "an unknown action", body: `{"preset":"codex","self_service":["delete"]}`, status: http.StatusBadRequest},
		{name: "actions while off", body: `{"preset":"codex","self_service":["ports"]}`, off: true, status: http.StatusUnprocessableEntity, code: api.CodeSandboxSelfServiceDisabled},
		{name: "a run's token", body: `{"preset":"codex","self_service":["ports"]}`, key: run, status: http.StatusBadRequest},
	} {
		t.Run(tc.name, func(t *testing.T) {
			f := newFixture(t)
			f.h.Briefing, f.h.SelfService = !tc.off, !tc.off
			f.h.CodeInterpreterImage = "ghcr.io/onebox-faas/sandbox-code-interpreter@sha256:" + strings.Repeat("ab", 32)
			status, problem, _ := f.createAs(tc.key, tc.body)
			if status != tc.status || tc.code != "" && problem.Code != tc.code {
				t.Fatalf("got %d %+v", status, problem)
			}
			if status != http.StatusCreated {
				return
			}
			a, issuer := f.store.admitted, ""
			if tc.actions != nil {
				issuer = tc.key.ID
			}
			if a.Briefing != tc.briefing || !slices.Equal(a.SelfService, tc.actions) || a.SelfServiceIssuerKeyID != issuer {
				t.Errorf("admitted briefing %v, actions %v by %q", a.Briefing, a.SelfService, a.SelfServiceIssuerKeyID)
			}
		})
	}
}

type selfStore struct {
	*toolStore
	allowed []string
	live    bool
}

func (s *selfStore) LiveSandboxSelfService(_ context.Context, c agentstore.SandboxMCPCaller) ([]string, bool, error) {
	return s.allowed, s.live && c.InstanceID == "vm", nil
}

type relayClaims struct {
	c workloadidentity.SandboxRelayClaims
}

func (v relayClaims) VerifySandboxRelay(token string, _ time.Time) (workloadidentity.SandboxRelayClaims, error) {
	if token != "signed" {
		return workloadidentity.SandboxRelayClaims{}, errors.New("not signed")
	}
	return v.c, nil
}

func TestSandboxSelfAction(t *testing.T) {
	f := newFixture(t)
	f.h.SelfService, f.h.Persistent, f.h.Checkpoints, f.h.PreviewDomain = true, true, true, previewDomain
	if status, problem, _ := f.createAs(nil, `{"preset":"codex","self_service":["ports"],"lifetime_s":3600}`); status != http.StatusCreated {
		t.Fatalf("create: %d %+v", status, problem)
	}
	sb := &f.store.sessions[0]
	sb.State = agentstore.SandboxReady
	tools := &selfStore{toolStore: newToolStore(f.store), live: true}
	f.h.Store = tools
	f.h.JobAccount = func(context.Context, string) (state.Account, error) { return pro(), nil }
	f.h.RelayVerifier = relayClaims{workloadidentity.SandboxRelayClaims{AccountID: account, SandboxID: sb.ID, InstanceID: "vm"}}
	do := func(token, body string, allowed ...string) (int, api.SandboxSelfResult, api.Problem, string) {
		t.Helper()
		tools.allowed = allowed
		r := httptest.NewRequest(http.MethodPost, api.SandboxSelfActionsPath, strings.NewReader(body))
		r.Header.Set("Authorization", "Bearer "+token)
		w := httptest.NewRecorder()
		f.h.SelfAction(w, r)
		var out api.SandboxSelfResult
		var p api.Problem
		_ = json.Unmarshal(w.Body.Bytes(), &out)
		_ = json.Unmarshal(w.Body.Bytes(), &p)
		return w.Code, out, p, w.Body.String()
	}
	const port, extend, save = `{"action":"ports","port":3000}`, `{"action":"extend","extend_s":600}`, `{"action":"checkpoint","name":"before"}`

	if status, _, _, _ := do("other", port, "ports"); status != http.StatusNotFound {
		t.Errorf("an unsigned caller = %d", status)
	}
	if status, _, p, _ := do("signed", extend, "ports", "checkpoint"); status != http.StatusForbidden || p.Code != api.CodeSandboxSelfServiceNotAllowed {
		t.Errorf("an action nobody allowed = %d %+v", status, p)
	}
	tools.live = false
	if status, _, _, _ := do("signed", port, "ports"); status != http.StatusForbidden {
		t.Errorf("a session that is over = %d", status)
	}
	tools.live = true

	status, out, _, raw := do("signed", port, "ports")
	if status != http.StatusOK || out.Port != 3000 || out.URL == "" || strings.Contains(raw, "token") {
		t.Errorf("ports = %d %s", status, raw)
	}
	if got := f.store.ports[sb.ID]; len(got) != 1 || got[0].Visibility != api.SandboxPortPrivate {
		t.Errorf("open ports = %+v", got)
	}
	// What the creator set stays.
	f.store.ports[sb.ID][0].Visibility = api.SandboxPortPublic
	if status, _, _, raw := do("signed", port, "ports"); status != http.StatusOK || f.store.ports[sb.ID][0].Visibility != api.SandboxPortPublic {
		t.Errorf("an open port = %d %s, now %+v", status, raw, f.store.ports[sb.ID])
	}

	before := sb.ExpiresAt
	if status, out, p, _ := do("signed", extend, "extend"); status != http.StatusOK || !sb.ExpiresAt.Equal(before.Add(10*time.Minute)) ||
		out.ExpiresAt != sb.ExpiresAt.UTC().Format(time.RFC3339) {
		t.Errorf("extend = %d %+v %+v: %s to %s", status, out, p, before, sb.ExpiresAt)
	}
	for _, seconds := range []string{"100000000", "9223372036854775807"} {
		before = sb.ExpiresAt
		if status, _, _, raw := do("signed", `{"action":"extend","extend_s":`+seconds+`}`, "extend"); status < 400 || !sb.ExpiresAt.Equal(before) {
			t.Errorf("extend by %s = %d %s", seconds, status, raw)
		}
	}
	if status, out, _, raw := do("signed", save, "checkpoint"); status != http.StatusOK || out.Checkpoint != "before" || out.State != agentstore.SandboxCheckpointSaving {
		t.Errorf("checkpoint = %d %s", status, raw)
	}
	f.h.SelfService = false
	if status, _, _, _ := do("signed", port, "ports"); status != http.StatusNotFound {
		t.Errorf("off = %d", status)
	}
}
