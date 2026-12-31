package mcpmanagement

// adr: 20261218140941 amendment 16 — gregale_transfer_sandbox_files brings one
// session's changes into another, on remote connections too.

import (
	"encoding/json"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/google/uuid"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/wsync"
)

func TestTransferSandboxFilesTool(t *testing.T) {
	dirs := map[string]string{"sbx-ready": t.TempDir(), "sbx-other": t.TempDir()}
	for _, d := range dirs {
		if err := os.MkdirAll(filepath.Join(d, "app"), 0o755); err != nil {
			t.Fatal(err)
		}
	}
	if err := os.WriteFile(filepath.Join(dirs["sbx-ready"], "app/a.txt"), []byte("theirs"), 0o644); err != nil {
		t.Fatal(err)
	}
	f := newSandboxAPI()
	f.syncRoutes = sandboxTreeRoutes(t, dirs)
	cs, ctx := connectSandboxClient(t, f, Options{AllowWrites: true, Toolsets: []string{ToolsetSandbox}}, nil)
	args := map[string]any{"from_sandbox_id": "sbx-ready", "to_sandbox_id": "sbx-other", "from_dir": "/workspace/app"}
	out := callTool(t, ctx, cs, transferSandboxFilesTool, args, false)
	data, err := os.ReadFile(filepath.Join(dirs["sbx-other"], "app/a.txt"))
	if string(out["applied"]) != "true" || string(out["written"]) != "1" || err != nil || string(data) != "theirs" {
		t.Fatalf("transfer = %v, %q %v", out, data, err)
	}
	// Without a record in common (this fake keeps none), a difference is a
	// conflict, which is an answer and not an error.
	if err := os.WriteFile(filepath.Join(dirs["sbx-other"], "app/a.txt"), []byte("ours"), 0o644); err != nil {
		t.Fatal(err)
	}
	out = callTool(t, ctx, cs, transferSandboxFilesTool, args, false)
	if string(out["applied"]) != "false" || string(out["first"]) != "true" || !strings.Contains(string(out["conflicts"]), `"a.txt"`) {
		t.Fatalf("conflict = %v", out)
	}
	for key, bad := range map[string]any{"to_sandbox_id": "sbx-ready", "to_dir": "/etc", "on_conflict": "local", "only": []map[string]string{{"path": "../x"}}} {
		call := map[string]any{"from_sandbox_id": "sbx-ready", "to_sandbox_id": "sbx-other", key: bad}
		if code := toolErrorCode(t, callTool(t, ctx, cs, transferSandboxFilesTool, call, true)); code != "invalid_argument" {
			t.Errorf("%s: code %q", key, code)
		}
	}

	remote, ctx := newLocalFixture(t, true, "").connect(t, true)
	if !listedTools(t, ctx, remote)[transferSandboxFilesTool] {
		t.Fatal("the tool needs no local CLI, yet is not listed without one")
	}
}

// sandboxTreeRoutes answers the file routes of sessions held in dirs.
func sandboxTreeRoutes(t *testing.T, dirs map[string]string) func(http.ResponseWriter, *http.Request, string) {
	return func(w http.ResponseWriter, r *http.Request, id string) {
		root, err := os.OpenRoot(dirs[id])
		if err != nil {
			t.Error(err)
			return
		}
		defer func() { _ = root.Close() }()
		dir := r.URL.Query().Get("path")
		switch {
		case strings.HasSuffix(r.URL.Path, "/files:transfer"):
			http.NotFound(w, r) // a gateway from before the route
		case strings.HasSuffix(r.URL.Path, "manifest"):
			res, err := wsync.Scan(r.Context(), root, "app", wsync.ScanOptions{Matcher: &wsync.Matcher{}})
			if err != nil {
				t.Error(err)
			}
			for _, e := range res.Entries {
				_ = json.NewEncoder(w).Encode(api.SandboxManifestLine{Path: e.Path, Type: e.Type, Mode: e.Mode, Size: e.Size, Hash: e.Hash})
			}
			_ = json.NewEncoder(w).Encode(api.SandboxManifestLine{End: &api.SandboxManifestEnd{}})
		case strings.HasSuffix(r.URL.Path, "fetch"):
			paths, _ := io.ReadAll(r.Body)
			if err := wsync.WriteFetchStream(w, root, dir, strings.Fields(string(paths)), wsync.FetchOptions{MaxBytes: 1 << 20}); err != nil {
				t.Error(err)
			}
		default:
			res, err := wsync.Apply(r.Context(), root, dir, r.Body, wsync.ApplyOptions{StagingDir: wsync.StagingPrefix + uuid.NewString(), MaxEntries: 10, MaxBytes: 1 << 20})
			if err != nil || !res.Applied {
				t.Errorf("apply: %+v %v", res, err)
			}
			_ = json.NewEncoder(w).Encode(api.SandboxSyncResult{Applied: true, Written: res.Written})
		}
	}
}

// adr: 20261218140941 amendment 19 — each fork's changes and the command's end.
func TestCompareSandboxForksTool(t *testing.T) {
	dirs := map[string]string{"sbx-ready": t.TempDir(), "sbx-other": t.TempDir(), "sbx-third": t.TempDir()}
	for id, d := range dirs {
		if err := os.MkdirAll(filepath.Join(d, "app"), 0o755); err != nil {
			t.Fatal(err)
		}
		if id != "sbx-ready" {
			if err := os.WriteFile(filepath.Join(d, "app/a.txt"), []byte(id), 0o644); err != nil {
				t.Fatal(err)
			}
		}
	}
	f := newSandboxAPI()
	f.syncRoutes = sandboxTreeRoutes(t, dirs)
	f.execAnswer = func(body map[string]any) (int, any) {
		if body["cmd"] != "npm test" || body["workdir"] != "/workspace/app" {
			t.Errorf("exec = %v", body)
		}
		return http.StatusOK, map[string]any{"exit_code": 1, "stdout": "1 failed"}
	}
	cs, ctx := connectSandboxClient(t, f, Options{AllowWrites: true, Toolsets: []string{ToolsetSandbox}}, nil)
	args := map[string]any{"source_sandbox_id": "sbx-ready", "fork_sandbox_ids": []string{"sbx-other", "sbx-third"}, "dir": "/workspace/app", "shell": "npm test"}
	out := callTool(t, ctx, cs, compareSandboxForksTool, args, false)
	var forks []struct {
		SandboxID string `json:"sandbox_id"`
		Changes   []struct{ Op, Path string }
		Command   struct {
			ExitCode int `json:"exit_code"`
		}
		Error string
	}
	if err := json.Unmarshal(out["forks"], &forks); err != nil || len(forks) != 2 || forks[0].SandboxID != "sbx-other" ||
		len(forks[1].Changes) != 1 || forks[1].Changes[0].Path != "a.txt" || forks[1].Command.ExitCode != 1 || forks[1].Error != "" {
		t.Fatalf("forks = %s %v", out["forks"], err)
	}
	if !strings.Contains(string(out["overlaps"]), `"a.txt"`) || strings.Contains(string(out["overlaps"]), "same") {
		t.Fatalf("overlaps = %s", out["overlaps"])
	}
	for key, bad := range map[string]any{"fork_sandbox_ids": []string{"sbx-ready"}, "dir": "/etc", "timeout_seconds": 61} {
		call := map[string]any{"source_sandbox_id": "sbx-ready", "fork_sandbox_ids": []string{"sbx-other"}, "shell": "true", key: bad}
		if code := toolErrorCode(t, callTool(t, ctx, cs, compareSandboxForksTool, call, true)); code != "invalid_argument" {
			t.Errorf("%s: code %q", key, code)
		}
	}
}
