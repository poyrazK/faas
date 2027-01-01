// adr: 20261215080439 amendment 7 — a desktop run that opens its own
// session: what is admitted for it, and what is refused before anything is.
package sandboxes_test

import (
	"fmt"
	"net/http"
	"net/http/httptest"
	"slices"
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
		// Amendment 9.
		"files without a snapshot": {extra: `,"files":["orders.csv"]`, code: api.CodeValidation, setup: runFilesOn},
		"a file outside":           {extra: `,"snapshot_id":"` + folderSnapshotID + `","files":["../etc/passwd"]`, code: api.CodeValidation, setup: runFilesOn},
		"a file in outputs":        {extra: `,"snapshot_id":"` + folderSnapshotID + `","files":["outputs/a.csv"]`, code: api.CodeValidation, setup: runFilesOn},
		"files switched off":       {extra: `,"snapshot_id":"` + folderSnapshotID + `"`, code: api.CodeSandboxDesktopRunUnavailable},
		"a snapshot that is gone": {extra: `,"snapshot_id":"` + folderSnapshotID + `"`, code: api.CodeSandboxSnapshotNotFound, setup: func(f *fixture, s *runFakeStore) {
			f.h.DesktopRunFiles, s.snapshotGone = true, true
		}},
		"a snapshot that is no ID": {extra: `,"snapshot_id":"orders"`, code: api.CodeValidation, setup: runFilesOn},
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

func runFilesOn(f *fixture, _ *runFakeStore) { f.h.DesktopRunFiles = true }

// adr: 20261215080439 amendment 9 — the desktop starts with the snapshot, and
// the run keeps the names its model is told.
func TestOneCallDesktopRunStartsWithFiles(t *testing.T) {
	f, store := desktopRunsFixture(t)
	f.h.DesktopRunFiles = true
	for i, tc := range []struct {
		extra string
		want  []string
	}{
		{`,"snapshot_id":"` + folderSnapshotID + `","files":["orders.csv","invoices"]`, []string{"orders.csv", "invoices"}},
		{`,"snapshot_id":"` + folderSnapshotID + `"`, []string{}},
		{``, nil},
	} {
		if w := f.oneCallDesktopRun(pro(), tc.extra); w.Code != http.StatusAccepted {
			t.Fatalf("%s = %d %s", tc.extra, w.Code, w.Body)
		}
		if got := store.created[i].InputFiles; !slices.Equal(got, tc.want) || (got == nil) != (tc.want == nil) {
			t.Errorf("%s: the run has %#v, want %#v", tc.extra, got, tc.want)
		}
		if got := store.admitted[i].WorkspaceSnapshotID; (got == folderSnapshotID) != (tc.want != nil) {
			t.Errorf("%s: the desktop starts from %q", tc.extra, got)
		}
	}
	// As many names as a run takes, at their longest, fit in a request.
	long := strings.TrimSuffix(strings.Repeat(`"`+strings.Repeat("a/", 250)+`a",`, api.SandboxDesktopRunInputFilesMax), ",")
	if w := f.oneCallDesktopRun(pro(), `,"files":[`+long+`]`); strings.Contains(w.Body.String(), "too large") || w.Code == http.StatusRequestEntityTooLarge {
		t.Errorf("%d long names = %d %s", api.SandboxDesktopRunInputFilesMax, w.Code, w.Body)
	}
	// Each use renews the files for the plan's retention.
	if kept := folderSnapshotID + " " + f.now.Add(30*24*time.Hour).UTC().Format(time.RFC3339); !slices.Equal(store.retained, []string{kept, kept}) {
		t.Errorf("renewed %v", store.retained)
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
