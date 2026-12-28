// adr: 20261215080439 amendment 7 — a desktop run that opens its own
// session: what is admitted for it, and what is refused before anything is.
package sandboxes_test

import (
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/state"
	agentstore "github.com/onebox-faas/faas/pkg/state/agents"
)

func (f *fixture) oneCallDesktopRun(acct state.Account, extra string) *httptest.ResponseRecorder {
	body := `{"goal":"count the leads","integration_id":"4f6c2a51-0b8e-4c55-9d7a-2f3e1c0b9a11","model":"claude-sonnet-5-5"` + extra + `}`
	w := httptest.NewRecorder()
	f.h.CreateDesktopRun(w, httptest.NewRequest(http.MethodPost, "/v1/desktop-runs", strings.NewReader(body)), acct)
	return w
}

func desktopRunsFixture(t *testing.T) (*fixture, *runFakeStore) {
	f, store := runsFixture(t)
	f.h.DesktopBase, f.h.PreviewDomain = true, "preview.example.test"
	return f, store
}

func TestOneCallDesktopRun(t *testing.T) {
	f, store := desktopRunsFixture(t)
	w := f.oneCallDesktopRun(pro(), `,"resolution":"1280x800","labels":{"job":"leads"}`)
	if w.Code != http.StatusAccepted || !strings.Contains(w.Body.String(), `"result_url":"/v1/sandboxes/sbx-new/runs/run-1"`) {
		t.Fatalf("one call = %d %s", w.Code, w.Body)
	}
	a, idx := store.admitted[0], api.PlanPro.PlanIndex()
	if a.Browser || a.DesktopResolution != "1280x800" || a.NetworkMode != api.SandboxNetworkWeb || a.Labels["job"] != "leads" ||
		time.Until(a.ExpiresAt) < time.Duration(api.SandboxMaxLifetimeSec[idx]-60)*time.Second ||
		store.maxActive != api.SandboxDesktopRunsActiveMax[idx] || store.startURL != "" || store.created[0].View != "" {
		t.Fatalf("admitted %+v with cap %d for %+v", a, store.maxActive, store.created[0])
	}
	// The live views stay: a run that asks for help needs a person to open one.
	if len(a.Ports) != 2 {
		t.Errorf("exposed %+v, want the two live views", a.Ports)
	}
	if w := f.oneCallDesktopRun(pro(), `,"network":{"mode":"none"}`); w.Code != http.StatusAccepted || store.admitted[1].NetworkMode != api.SandboxNetworkNone {
		t.Fatalf("no network = %d %s", w.Code, w.Body)
	}
}

func TestOneCallDesktopRunRefusals(t *testing.T) {
	for name, tc := range map[string]struct {
		extra, code string
		acct        state.Account
		setup       func(*fixture, *runFakeStore)
	}{
		"a browser run's view":    {extra: `,"view":"text"`, code: api.CodeValidation},
		"a browser run's recipe":  {extra: `,"recipe":"leads"`, code: api.CodeValidation},
		"a bad resolution":        {extra: `,"resolution":"100x100"`, code: api.CodeValidation},
		"a brokered credential":   {extra: `,"credentials":[{"env":"KEY","hosts":["crm.example.com"],"value":"v-secret"}]`, code: api.CodeValidation},
		"a lifetime too long":     {extra: `,"lifetime_s":99999999`, code: api.CodeAgentLimit},
		"a plan without desktops": {code: api.CodeAgentLimit, acct: state.Account{ID: account, Plan: api.PlanHobby}},
		"too many active runs": {code: api.CodeAgentLimit, setup: func(_ *fixture, s *runFakeStore) {
			s.oneCallErr = fmt.Errorf("create the session's run: %w", &agentstore.SandboxDesktopRunsBusyError{Active: 5})
		}},
		"switched off": {code: api.CodeSandboxDesktopRunUnavailable, setup: func(f *fixture, _ *runFakeStore) { f.h.DesktopRuns = false }},
	} {
		t.Run(name, func(t *testing.T) {
			f, store := desktopRunsFixture(t)
			if tc.setup != nil {
				tc.setup(f, store)
			}
			acct := tc.acct
			if acct.ID == "" {
				acct = pro()
			}
			if w := f.oneCallDesktopRun(acct, tc.extra); !strings.Contains(w.Body.String(), `"`+tc.code+`"`) || len(store.admitted) != 0 {
				t.Fatalf("= %d %s, %d sessions; want %s and none", w.Code, w.Body, len(store.admitted), tc.code)
			}
		})
	}
}

// The run is told a typed credential's name, never its value, and only
// while desktops have type_secret.
func TestOneCallDesktopRunCredentials(t *testing.T) {
	const typed = `,"credentials":[{"use":"type","name":"crm","hosts":["crm.example.com"],"value":"hunter2-value"}]`
	for _, on := range []bool{true, false} {
		f, store := desktopRunsFixture(t)
		f.h.Credentials, f.h.TypeSecrets = true, on
		f.h.SealCredentials = func(ns string, plain []byte) ([]byte, error) { return append([]byte(ns+"|"), plain...), nil }
		w := f.oneCallDesktopRun(pro(), typed)
		if strings.Contains(w.Body.String(), "hunter2-value") {
			t.Fatalf("the answer has the value: %s", w.Body)
		}
		if !on {
			if w.Code < 400 || len(store.admitted) != 0 {
				t.Fatalf("switched off = %d %s", w.Code, w.Body)
			}
			continue
		}
		if w.Code != http.StatusAccepted || len(store.typed) != 1 || store.typed[0].Name != "crm" || len(store.admitted[0].CredentialsSealed) == 0 {
			t.Fatalf("one call = %d %s with %+v", w.Code, w.Body, store.typed)
		}
	}
}
