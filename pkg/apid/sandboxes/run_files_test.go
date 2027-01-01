// adr: 20261215080439 amendment 8 — the files of a one-call desktop run:
// which runs keep them, how a run lists them and the route that serves one.
package sandboxes_test

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/state"
	agentstore "github.com/onebox-faas/faas/pkg/state/agents"
	"github.com/onebox-faas/faas/pkg/storage"
)

func TestOneCallDesktopRunFilesMode(t *testing.T) {
	for name, tc := range map[string]struct {
		on          bool
		extra, want string
	}{
		"off":             {want: ""},
		"on":              {on: true, want: api.SandboxDesktopRunFilesDownloads},
		"a saved profile": {on: true, extra: `,"desktop_profile":{"name":"work"}`, want: api.SandboxDesktopRunFilesFolder},
	} {
		t.Run(name, func(t *testing.T) {
			f, store := desktopRunsFixture(t)
			f.h.DesktopRunFiles, f.h.DesktopProfiles = tc.on, true
			if w := f.oneCallDesktopRun(pro(), tc.extra); w.Code != http.StatusAccepted || store.created[0].FilesMode != tc.want {
				t.Fatalf("= %d %s with %+v, want files %q", w.Code, w.Body, store.created, tc.want)
			}
		})
	}
	// A browser run and a run on a session keep none, and no caller asks.
	f, store := desktopRunsFixture(t)
	f.h.DesktopRunFiles = true
	if w := f.oneCallRun(pro(), `,"start_url":"https://shop.example.com/a"`); w.Code != http.StatusAccepted || store.created[0].FilesMode != "" {
		t.Errorf("a browser run = %d %+v", w.Code, store.created)
	}
	if w := f.startRun("sbx-desk", ""); w.Code != http.StatusAccepted || store.created[len(store.created)-1].FilesMode != "" {
		t.Errorf("a run on a session = %d %+v", w.Code, store.created)
	}
}

func (f *fixture) runFile(acct state.Account, run, name string) *httptest.ResponseRecorder {
	r := httptest.NewRequest(http.MethodGet, "/v1/sandboxes/sbx-desk/runs/"+run+"/files/x", nil)
	r.SetPathValue("id", "sbx-desk")
	r.SetPathValue("run_id", run)
	r.SetPathValue("name", name)
	w := httptest.NewRecorder()
	f.h.GetRunFile(w, r, acct)
	return w
}

func TestDesktopRunFiles(t *testing.T) {
	f, store := desktopRunsFixture(t)
	files, err := storage.NewLocalStorageBackend(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	f.h.Files = files
	const page = "<script>alert(1)</script>"
	if err := files.Put(t.Context(), "sandbox-run-files/k1", strings.NewReader(page)); err != nil {
		t.Fatal(err)
	}
	ended := time.Date(2026, 12, 1, 9, 0, 0, 0, time.UTC)
	run := agentstore.SandboxDesktopRun{ID: "run-1", SessionID: "sbx-desk", AccountID: account, State: api.SandboxDesktopRunSucceeded, FinishedAt: &ended,
		Files: agentstore.SandboxDesktopRunFiles{LeftOut: 2, Kept: []agentstore.SandboxDesktopRunFile{
			{Name: "q4/leads #1.html", Size: int64(len(page)), SHA256: "sha256:aa", Key: "sandbox-run-files/k1"}}}}
	store.stored = &run

	r := httptest.NewRequest(http.MethodGet, "/v1/sandboxes/sbx-desk/runs/run-1", nil)
	r.SetPathValue("id", "sbx-desk")
	r.SetPathValue("run_id", "run-1")
	w := httptest.NewRecorder()
	f.h.GetRun(w, r, pro())
	var view api.SandboxDesktopRun
	if err := json.Unmarshal(w.Body.Bytes(), &view); err != nil || len(view.Files) != 1 || view.FilesLeftOut != 2 ||
		view.FilesExpireAt == nil || !view.FilesExpireAt.Equal(ended.AddDate(0, 0, api.SandboxDesktopRunFilesRetentionDays)) {
		t.Fatalf("the run = %s, %v", w.Body, err)
	}
	if got := view.Files[0]; got.Name != "q4/leads #1.html" || got.URL != "/v1/sandboxes/sbx-desk/runs/run-1/files/q4/leads%20%231.html" {
		t.Errorf("its file = %+v", got)
	}
	if strings.Contains(w.Body.String(), "sandbox-run-files") {
		t.Errorf("the run shows a storage key: %s", w.Body)
	}

	w = f.runFile(pro(), "run-1", "q4/leads #1.html")
	if h := w.Header(); w.Code != http.StatusOK || w.Body.String() != page || h.Get("Content-Type") != "application/octet-stream" ||
		h.Get("Content-Disposition") != "attachment" || h.Get("X-Content-Type-Options") != "nosniff" {
		t.Errorf("the file = %d %s %v", w.Code, w.Body, h)
	}
	other := pro()
	other.ID = "00000000-0000-4000-8000-00000000000b"
	for name, tc := range map[string]struct {
		w    *httptest.ResponseRecorder
		code string
	}{
		"an unknown file":   {f.runFile(pro(), "run-1", "leads.csv"), api.CodeSandboxDesktopRunFileNotFound},
		"an unknown run":    {f.runFile(pro(), "run-2", "q4/leads #1.html"), api.CodeSandboxDesktopRunNotFound},
		"another account's": {f.runFile(other, "run-1", "q4/leads #1.html"), api.CodeSandboxDesktopRunNotFound},
	} {
		if tc.w.Code != http.StatusNotFound || !strings.Contains(tc.w.Body.String(), `"`+tc.code+`"`) {
			t.Errorf("%s = %d %s", name, tc.w.Code, tc.w.Body)
		}
	}
	run.Files.Deleted = true
	if w := f.runFile(pro(), "run-1", "q4/leads #1.html"); w.Code != http.StatusNotFound || !strings.Contains(w.Body.String(), "7 days") {
		t.Errorf("an expired file = %d %s", w.Code, w.Body)
	}
}
