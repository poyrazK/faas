package main_test

// adr: 20261128180713 — `gregale sandbox browser live` asks for a view or
// control link and prints only the URL on stdout; `profiles list|rm` list
// and delete the account's saved browser profiles.

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/onebox-faas/faas/cmd/gregale"
	"github.com/onebox-faas/faas/pkg/api"
)

type fakeBrowserAPI struct {
	mu      sync.Mutex
	live    []api.SandboxLiveRequest
	deleted []string
}

func (f *fakeBrowserAPI) serve(t *testing.T) {
	t.Helper()
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		f.mu.Lock()
		defer f.mu.Unlock()
		switch {
		case r.Method == http.MethodPost && r.URL.Path == "/v1/sandboxes/sbx-1/live":
			var req api.SandboxLiveRequest
			_ = json.NewDecoder(r.Body).Decode(&req)
			f.live = append(f.live, req)
			mode := "view"
			if req.Control {
				mode = "control"
			}
			w.WriteHeader(http.StatusCreated)
			_ = json.NewEncoder(w).Encode(api.SandboxLive{URL: "https://9223-sbx-1.preview.test/?t=tok", Mode: mode, ExpiresAt: time.Now().Add(10 * time.Minute)})
		case r.Method == http.MethodGet && r.URL.Path == "/v1/browser-profiles":
			_ = json.NewEncoder(w).Encode(api.SandboxBrowserProfileList{Items: []api.SandboxBrowserProfile{
				{Name: "shop", Bytes: 2 << 20, Generation: 3, LastUsedAt: time.Now(), InUseBy: "sbx-1"},
				{Name: "stale", Bytes: 1 << 20, Generation: 1, LastUsedAt: time.Now(), ExpiresAt: &profileExpiresAt}}})
		case r.Method == http.MethodDelete && strings.HasPrefix(r.URL.Path, "/v1/browser-profiles/"):
			f.deleted = append(f.deleted, strings.TrimPrefix(r.URL.Path, "/v1/browser-profiles/"))
			w.WriteHeader(http.StatusNoContent)
		default:
			http.Error(w, "unexpected "+r.Method+" "+r.URL.Path, http.StatusNotFound)
		}
	}))
	t.Cleanup(srv.Close)
	main.ResetJSONOut(t)
	t.Setenv("HOME", t.TempDir())
	t.Setenv("XDG_CONFIG_HOME", t.TempDir())
	t.Setenv("FAAS_API", srv.URL)
	t.Setenv("FAAS_TOKEN", "fp_test_x")
}

func TestSandboxBrowserLivePrintsTheLink(t *testing.T) {
	f := &fakeBrowserAPI{}
	f.serve(t)
	out, restore := main.CaptureStdout(t)
	code := main.Run([]string{"sandbox-browser", "live", "sbx-1", "--control"})
	restore()
	if code != 0 || strings.TrimSpace(out.String()) != "https://9223-sbx-1.preview.test/?t=tok" {
		t.Fatalf("exit %d, output:\n%s", code, out)
	}
	if len(f.live) != 1 || !f.live[0].Control {
		t.Fatalf("live requests %+v", f.live)
	}
	if code := main.Run([]string{"sandbox-browser", "watch", "sbx-1"}); code != 0 || len(f.live) != 2 || f.live[1].Control {
		t.Fatalf("watch = %d, live requests %+v", code, f.live)
	}
	if code := main.Run([]string{"sandbox-browser", "live"}); code == 0 {
		t.Fatal("live without a session id succeeded")
	}
}

// profileExpiresAt is when the fake API's unused profile is deleted.
var profileExpiresAt = time.Date(2027, 1, 10, 12, 0, 0, 0, time.Local)

func TestSandboxBrowserProfilesListAndRm(t *testing.T) {
	f := &fakeBrowserAPI{}
	f.serve(t)
	out, restore := main.CaptureStdout(t)
	code := main.Run([]string{"sandbox-browser", "profiles", "list"})
	restore()
	if code != 0 || !strings.Contains(out.String(), "shop") || !strings.Contains(out.String(), "held by sbx-1") ||
		!strings.Contains(out.String(), "deleted if unused 2027-01-10") {
		t.Fatalf("exit %d, output:\n%s", code, out)
	}
	if code := main.Run([]string{"sandbox-browser", "profiles", "rm", "shop"}); code != 0 || len(f.deleted) != 1 || f.deleted[0] != "shop" {
		t.Fatalf("rm exit %d, deleted %v", code, f.deleted)
	}
}

func TestSandboxBrowserProfilesListJSON(t *testing.T) {
	f := &fakeBrowserAPI{}
	f.serve(t)
	out, restore := main.CaptureStdout(t)
	code := main.Run([]string{"--json", "sandbox-browser", "profiles", "list"})
	restore()
	lines := strings.Split(strings.TrimSpace(out.String()), "\n") // One profile a line.
	if code != 0 || len(lines) != 2 || !json.Valid([]byte(lines[0])) || !strings.Contains(lines[0], "shop") || strings.Contains(lines[0], "expires_at") ||
		!json.Valid([]byte(lines[1])) || !strings.Contains(lines[1], `"expires_at"`) {
		t.Fatalf("exit %d, output:\n%s", code, out)
	}
}
