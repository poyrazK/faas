package main_test

import (
	"bytes"
	"crypto/sha256"
	"encoding/json"
	"fmt"
	"net/http"
	"os"
	"path/filepath"
	"strconv"
	"sync/atomic"
	"testing"
	"time"

	"github.com/onebox-faas/faas/cmd/gregale"
	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/workspacearchive"
)

func TestSandboxSessionDirectoryImport(t *testing.T) {
	source := t.TempDir()
	if err := os.Mkdir(filepath.Join(source, "nested"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(source, "nested", "input"), []byte("from local\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	guest, err := os.OpenRoot(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	defer guest.Close()
	stdout, stderr := commandSandboxCLI(t, func(w http.ResponseWriter, r *http.Request) {
		if sandboxCommandRoute(t, w, r, "sandbox-import-token") {
			return
		}
		if r.Method != http.MethodPost || r.URL.Path != commandSandbox+"/workspace:import" ||
			r.URL.Query().Get("path") != "fixtures" || r.Header.Get("Content-Type") != "application/gzip" {
			t.Errorf("unexpected import request %s %s", r.Method, r.URL)
			http.NotFound(w, r)
			return
		}
		if err := workspacearchive.Extract(r.Body, guest, 1<<20, 10); err != nil {
			t.Errorf("invalid uploaded archive: %v", err)
			http.Error(w, "invalid archive", http.StatusBadRequest)
			return
		}
		_ = json.NewEncoder(w).Encode(api.HydrateSandboxWorkspaceResponse{Entries: 2, Bytes: 11})
	})
	if code := main.Run([]string{"sandbox", "session", "import", commandSandboxID, source, "--to", "/workspace/fixtures"}); code != 0 {
		t.Fatalf("import exited %d: %s %s", code, stdout, stderr)
	}
	if got, err := guest.ReadFile("nested/input"); err != nil || string(got) != "from local\n" {
		t.Fatalf("uploaded fixture = %q, %v", got, err)
	}
}

func TestSandboxSessionDirectoryExport(t *testing.T) {
	source := t.TempDir()
	if err := os.Mkdir(filepath.Join(source, "nested"), 0o755); err != nil {
		t.Fatal(err)
	}
	sourceScript := filepath.Join(source, "nested", "run.sh")
	if err := os.WriteFile(sourceScript, []byte("#!/bin/sh\necho report\n"), 0o755); err != nil {
		t.Fatal(err)
	}
	sourceInfo, err := os.Stat(sourceScript)
	if err != nil {
		t.Fatal(err)
	}
	var archive bytes.Buffer
	if err := workspacearchive.Create(&archive, source, 1<<20, 10); err != nil {
		t.Fatal(err)
	}
	snap := api.PersistSandboxWorkspaceResponse{SnapshotID: "193cacae-17d5-41b7-a351-47e4a9d077cc",
		Bytes: int64(archive.Len()), Entries: 2, SHA256: fmt.Sprintf("%x", sha256.Sum256(archive.Bytes()))}
	snapshot := "/v1/sandbox-snapshots/" + snap.SnapshotID
	link := api.SandboxArchiveLink{SnapshotID: snap.SnapshotID, Bytes: snap.Bytes, SHA256: snap.SHA256,
		ExpiresAt: time.Now().Add(time.Minute), URL: snapshot + "/archive?" + api.SandboxFileLinkTokenParam + "=fixture-ticket"}
	for _, test := range []struct {
		name     string
		truncate bool
	}{
		{name: "complete"},
		{name: "truncated", truncate: true},
	} {
		t.Run(test.name, func(t *testing.T) {
			var cleaned atomic.Bool
			stdout, stderr := commandSandboxCLI(t, func(w http.ResponseWriter, r *http.Request) {
				w.Header().Set("Content-Type", "application/json")
				switch {
				case r.Method == http.MethodGet && r.URL.Path == commandSandbox:
					checkSandboxDirectoryAuthorization(t, r, "Bearer fp_command_fixture")
					_ = json.NewEncoder(w).Encode(api.Sandbox{ID: commandSandboxID, Token: "sandbox-export-token", State: "ready"})
				case r.Method == http.MethodPost && r.URL.Path == commandSandbox+"/workspace:persist":
					checkSandboxDirectoryAuthorization(t, r, "Bearer sandbox-export-token")
					var body api.PersistSandboxWorkspaceRequest
					if err := json.NewDecoder(r.Body).Decode(&body); err != nil || body.Path != "results" {
						t.Errorf("archive request = %+v, %v", body, err)
					}
					_ = json.NewEncoder(w).Encode(snap)
				case r.Method == http.MethodPost && r.URL.Path == snapshot+"/archive-link":
					checkSandboxDirectoryAuthorization(t, r, "Bearer fp_command_fixture")
					_ = json.NewEncoder(w).Encode(link)
				case r.Method == http.MethodGet && r.URL.Path == snapshot+"/archive":
					checkSandboxDirectoryAuthorization(t, r, "")
					if r.URL.Query().Get(api.SandboxFileLinkTokenParam) != "fixture-ticket" {
						t.Error("download omitted the signed ticket")
					}
					w.Header().Set("Content-Type", "application/gzip")
					w.Header().Set("Content-Length", strconv.Itoa(archive.Len()))
					body := archive.Bytes()
					if test.truncate {
						body = body[:len(body)-8]
					}
					_, _ = w.Write(body)
				case r.Method == http.MethodDelete && r.URL.Path == snapshot:
					checkSandboxDirectoryAuthorization(t, r, "Bearer fp_command_fixture")
					cleaned.Store(true)
					w.WriteHeader(http.StatusNoContent)
				default:
					t.Errorf("unexpected request %s %s", r.Method, r.URL)
					http.NotFound(w, r)
				}
			})
			parent := t.TempDir()
			output := filepath.Join(parent, "results")
			code := main.Run([]string{"sandbox", "session", "export", commandSandboxID, "/workspace/results", "--out", output, "--directory"})
			if (code != 0) != test.truncate || !cleaned.Load() {
				t.Fatalf("export exited %d, cleaned = %v: %s %s", code, cleaned.Load(), stdout, stderr)
			}
			if test.truncate {
				entries, err := os.ReadDir(parent)
				if err != nil || len(entries) != 0 {
					t.Fatalf("interrupted export left %v behind, %v", entries, err)
				}
				return
			}
			path := filepath.Join(output, "nested", "run.sh")
			if info, err := os.Stat(path); err != nil || info.Mode().Perm() != sourceInfo.Mode().Perm() {
				t.Fatalf("exported mode = %v, %v", info, err)
			}
			if got, err := os.ReadFile(path); err != nil || string(got) != "#!/bin/sh\necho report\n" {
				t.Fatalf("exported content = %q, %v", got, err)
			}
		})
	}
}

func checkSandboxDirectoryAuthorization(t *testing.T, r *http.Request, want string) {
	t.Helper()
	if got := r.Header.Get("Authorization"); got != want {
		t.Errorf("unexpected authorization on %s %s", r.Method, r.URL.Path)
	}
}
