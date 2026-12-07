package main_test

// adr: 20261124075005 — amendment 10: `gregale sandbox desktop profiles
// list|rm` list and delete the account's saved desktop profiles.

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

type fakeDesktopAPI struct {
	mu      sync.Mutex
	deleted []string
}

func (f *fakeDesktopAPI) serve(t *testing.T) {
	t.Helper()
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		f.mu.Lock()
		defer f.mu.Unlock()
		switch {
		case r.Method == http.MethodGet && r.URL.Path == "/v1/desktop-profiles":
			_ = json.NewEncoder(w).Encode(api.SandboxDesktopProfileList{Items: []api.SandboxBrowserProfile{
				{Name: "work", Bytes: 5 << 20, Generation: 2, LastUsedAt: time.Now(), InUseBy: "sbx-2"}}})
		case r.Method == http.MethodDelete && strings.HasPrefix(r.URL.Path, "/v1/desktop-profiles/"):
			f.deleted = append(f.deleted, strings.TrimPrefix(r.URL.Path, "/v1/desktop-profiles/"))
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

func TestSandboxDesktopProfilesListAndRm(t *testing.T) {
	f := &fakeDesktopAPI{}
	f.serve(t)
	out, restore := main.CaptureStdout(t)
	code := main.Run([]string{"sandbox-desktop", "profiles", "list"})
	restore()
	if code != 0 || !strings.Contains(out.String(), "work") || !strings.Contains(out.String(), "held by sbx-2") {
		t.Fatalf("exit %d, output:\n%s", code, out)
	}
	if code := main.Run([]string{"sandbox-desktop", "profiles", "rm", "work"}); code != 0 || len(f.deleted) != 1 || f.deleted[0] != "work" {
		t.Fatalf("rm exit %d, deleted %v", code, f.deleted)
	}
}

func TestSandboxDesktopProfilesListJSON(t *testing.T) {
	f := &fakeDesktopAPI{}
	f.serve(t)
	out, restore := main.CaptureStdout(t)
	code := main.Run([]string{"--json", "sandbox-desktop", "profiles", "list"})
	restore()
	if code != 0 || !json.Valid(out.Bytes()) || !strings.Contains(out.String(), "work") {
		t.Fatalf("exit %d, output:\n%s", code, out)
	}
}
