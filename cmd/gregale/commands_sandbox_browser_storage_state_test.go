package main_test

// adr: 20261206194509 §5 — `gregale sandbox browser load-state` writes the
// file to a temporary workspace path and imports it with remove; `save-state`
// exports to one, reads it back and deletes it. Gregale keeps no copy.

import (
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"testing"

	"github.com/onebox-faas/faas/cmd/gregale"
	"github.com/onebox-faas/faas/pkg/api"
)

const storageStateJSON = `{"cookies":[{"name":"sid","value":"s3cret","domain":"e.com","path":"/","expires":-1,"httpOnly":true,"secure":true,"sameSite":"Lax"}],"origins":[]}`

type fakeStorageStateAPI struct {
	mu      sync.Mutex
	reqs    []api.SandboxActionRequest
	files   map[string][]byte
	removed []string
	fail    bool
	created []api.CreateSandboxRequest
	closed  []string
}

func (f *fakeStorageStateAPI) serve(t *testing.T) {
	t.Helper()
	f.files = map[string][]byte{}
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		f.mu.Lock()
		defer f.mu.Unlock()
		path := r.URL.Query().Get("path")
		switch {
		case r.Method == http.MethodPost && r.URL.Path == "/v1/sandboxes":
			var req api.CreateSandboxRequest
			_ = json.NewDecoder(r.Body).Decode(&req)
			f.created = append(f.created, req)
			w.WriteHeader(http.StatusCreated)
			_ = json.NewEncoder(w).Encode(api.Sandbox{ID: "sbx-1", State: "queued", Token: "tok"})
		case r.Method == http.MethodDelete && r.URL.Path == "/v1/sandboxes/sbx-1":
			f.closed = append(f.closed, "sbx-1")
			_ = json.NewEncoder(w).Encode(api.Sandbox{ID: "sbx-1", State: "closed"})
		case r.Method == http.MethodGet && r.URL.Path == "/v1/sandboxes/sbx-1":
			_ = json.NewEncoder(w).Encode(api.Sandbox{ID: "sbx-1", State: "running", Token: "tok"})
		case r.Method == http.MethodPut && r.URL.Path == "/v1/sandboxes/sbx-1/files":
			f.files[path], _ = io.ReadAll(r.Body)
			_, _ = w.Write([]byte(`{}`))
		case r.Method == http.MethodGet && r.URL.Path == "/v1/sandboxes/sbx-1/files":
			_, _ = w.Write(f.files[path])
		case r.Method == http.MethodPost && r.URL.Path == "/v1/sandboxes/sbx-1/files:remove":
			var body struct{ Path string }
			_ = json.NewDecoder(r.Body).Decode(&body)
			f.removed = append(f.removed, body.Path)
			delete(f.files, body.Path)
			_, _ = w.Write([]byte(`{}`))
		case r.Method == http.MethodPost && r.URL.Path == "/v1/sandboxes/sbx-1/actions":
			var req api.SandboxActionRequest
			_ = json.NewDecoder(r.Body).Decode(&req)
			f.reqs = append(f.reqs, req)
			w.WriteHeader(http.StatusAccepted)
			_ = json.NewEncoder(w).Encode(api.SandboxActionAccepted{SandboxID: "sbx-1", Seq: len(f.reqs), Kind: req.Kind, State: "pending"})
		case r.Method == http.MethodGet && strings.HasPrefix(r.URL.Path, "/v1/sandboxes/sbx-1/actions/"):
			seq, _ := strconv.Atoi(strings.TrimPrefix(r.URL.Path, "/v1/sandboxes/sbx-1/actions/"))
			req := f.reqs[seq-1]
			if f.fail {
				one := 1
				_ = json.NewEncoder(w).Encode(api.SandboxActionResult{State: "done", ExitCode: &one, Output: "not a storage state"})
				return
			}
			var result string
			switch req.Kind {
			case api.SandboxBrowserActionStorageStateImport:
				if req.StorageState.Remove {
					delete(f.files, req.StorageState.Path)
				}
				result = `{"cookies":1,"origins":0,"skipped":2}`
			case api.SandboxBrowserActionStorageStateExport:
				f.files[req.StorageState.Path] = []byte(storageStateJSON)
				result = `{"path":"` + req.StorageState.Path + `","cookies":1,"origins":0,"bytes":` + strconv.Itoa(len(storageStateJSON)) + `}`
			}
			zero := 0
			_ = json.NewEncoder(w).Encode(api.SandboxActionResult{State: "done", ExitCode: &zero, Result: json.RawMessage(result)})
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

func TestSandboxBrowserLoadState(t *testing.T) {
	f := &fakeStorageStateAPI{}
	f.serve(t)
	file := filepath.Join(t.TempDir(), "state.json")
	if err := os.WriteFile(file, []byte(storageStateJSON), 0o600); err != nil {
		t.Fatal(err)
	}
	out, restore := main.CaptureStdout(t)
	code := main.Run([]string{"sandbox-browser", "load-state", "sbx-1", file})
	restore()
	if code != 0 || len(f.reqs) != 1 {
		t.Fatalf("load-state = %d, %d actions:\n%s", code, len(f.reqs), out)
	}
	req := f.reqs[0]
	if req.Kind != api.SandboxBrowserActionStorageStateImport || req.StorageState == nil || !req.StorageState.Remove ||
		!strings.HasPrefix(req.StorageState.Path, api.SandboxBrowserStorageStateTempPrefix) {
		t.Fatalf("sent %+v %+v", req, req.StorageState)
	}
	if len(f.files) != 0 || len(f.removed) != 0 {
		t.Fatalf("the import left %d files, removed %q", len(f.files), f.removed)
	}
	if got := out.String(); !strings.Contains(got, "Loaded 1 cookies") || !strings.Contains(got, "2 expired or malformed") {
		t.Fatalf("printed %q", got)
	}

	// A failed import still deletes the file it wrote.
	f.fail = true
	if code := main.Run([]string{"sandbox-browser", "load-state", "sbx-1", file}); code == 0 {
		t.Fatal("a failed import exited 0")
	}
	if len(f.files) != 0 || len(f.removed) != 1 {
		t.Fatalf("a failed import left %d files, removed %q", len(f.files), f.removed)
	}

	// A file that is not JSON is refused before any request.
	bad := filepath.Join(t.TempDir(), "bad.json")
	_ = os.WriteFile(bad, []byte("cookies=1"), 0o600)
	if code := main.Run([]string{"sandbox-browser", "load-state", "sbx-1", bad}); code == 0 || len(f.reqs) != 2 {
		t.Fatalf("not JSON = %d, %d actions", code, len(f.reqs))
	}
}

func TestSandboxBrowserSaveState(t *testing.T) {
	f := &fakeStorageStateAPI{}
	f.serve(t)
	out, restore := main.CaptureStdout(t)
	code := main.Run([]string{"sandbox-browser", "save-state", "sbx-1"})
	restore()
	if code != 0 || strings.TrimSpace(out.String()) != storageStateJSON {
		t.Fatalf("save-state = %d, stdout %q", code, out)
	}
	req := f.reqs[0]
	if req.Kind != api.SandboxBrowserActionStorageStateExport || req.StorageState == nil || req.StorageState.Remove ||
		!strings.HasPrefix(req.StorageState.Path, api.SandboxBrowserStorageStateTempPrefix) {
		t.Fatalf("sent %+v %+v", req, req.StorageState)
	}
	if len(f.files) != 0 || len(f.removed) != 1 || f.removed[0] != req.StorageState.Path {
		t.Fatalf("the export left %d files, removed %q", len(f.files), f.removed)
	}

	file := filepath.Join(t.TempDir(), "out.json")
	if code := main.Run([]string{"sandbox-browser", "save-state", "sbx-1", "--output", file}); code != 0 {
		t.Fatalf("save-state --output = %d", code)
	}
	st, err := os.Stat(file)
	if err != nil || st.Mode().Perm() != 0o600 {
		t.Fatalf("wrote %v %v, want mode 0600", st, err)
	}
	if data, _ := os.ReadFile(file); string(data) != storageStateJSON {
		t.Fatalf("wrote %q", data)
	}
}

// adr: 20261206194509 §5 — create --storage-state loads the file into the
// new session; a failed load closes the session rather than leave it
// running unseen.
func TestSandboxSessionCreateStorageState(t *testing.T) {
	f := &fakeStorageStateAPI{}
	f.serve(t)
	file := filepath.Join(t.TempDir(), "state.json")
	if err := os.WriteFile(file, []byte(storageStateJSON), 0o600); err != nil {
		t.Fatal(err)
	}
	if code := main.Run([]string{"sandbox-sessions", "create", "--storage-state", file}); code == 0 || len(f.created) != 0 {
		t.Fatalf("--storage-state without --browser = %d, %d created", code, len(f.created))
	}
	out, restore := main.CaptureStdout(t)
	code := main.Run([]string{"sandbox-sessions", "create", "--browser", "--network", "web", "--storage-state", file})
	restore()
	if code != 0 || len(f.created) != 1 || len(f.reqs) != 1 || f.reqs[0].Kind != api.SandboxBrowserActionStorageStateImport ||
		len(f.closed) != 0 || !strings.Contains(out.String(), "Loaded 1 cookies") {
		t.Fatalf("create = %d, %d created, actions %+v, closed %q:\n%s", code, len(f.created), f.reqs, f.closed, out)
	}
	if !f.created[0].Browser {
		t.Fatalf("created %+v", f.created[0])
	}

	f.fail = true
	if code := main.Run([]string{"sandbox-sessions", "create", "--browser", "--network", "web", "--storage-state", file}); code == 0 {
		t.Fatal("a failed load exited 0")
	}
	if len(f.closed) != 1 {
		t.Fatalf("a failed load closed %q, want the created session", f.closed)
	}
}
