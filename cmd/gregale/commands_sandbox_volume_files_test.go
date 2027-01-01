package main_test

// adr: 20261228053000 — the CLI rolls a volume back and waits for it, lists
// and downloads a stored version's files, and uploads one and waits until it
// is in the volume.

import (
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/onebox-faas/faas/pkg/api"
)

// volumeFiles lists two pages; the second must ask for the first's version.
func (f *fakeCheckpointAPI) volumeFiles(w http.ResponseWriter, r *http.Request) {
	q := r.URL.Query()
	out := api.SandboxVolumeFileList{Version: "ver-9", Path: q.Get("path")}
	switch {
	case q.Get("cursor") == "":
		out.Items, out.NextCursor = []api.SandboxVolumeFile{{Name: "a\x1b[31m", Type: "file", Mode: "0644", SizeBytes: 3}}, "a"
	case q.Get("version") == "ver-9":
		out.Items = []api.SandboxVolumeFile{{Name: "dir", Type: "dir", Mode: "0755"}, {Name: "l", Type: "symlink", Mode: "0777", Target: "a"}}
	default:
		http.Error(w, "the second page is of another version", http.StatusConflict)
		return
	}
	_ = json.NewEncoder(w).Encode(out)
}

func TestSandboxVolumeRollbackWaits(t *testing.T) {
	f := &fakeCheckpointAPI{}
	srv := f.serve(t)
	code, out := runCheckpointCLI(t, srv, "sandbox", "volume", "rollback", "data", "--to", "ver-1")
	if code != 0 || !strings.Contains(out, "ver-9") || strings.Contains(out, "copying") || f.vpolls < 2 {
		t.Fatalf("rollback: code %d out %q after %d polls", code, out, f.vpolls)
	}
	var req api.RollbackSandboxVolumeRequest
	_ = json.Unmarshal(f.bodies["POST /v1/sandbox-volumes/data/rollback"], &req)
	if req.Version != "ver-1" {
		t.Fatalf("request = %+v", req)
	}
	if code, _ := runCheckpointCLI(t, srv, "sandbox", "volume", "rollback", "data"); code == 0 {
		t.Fatal("a rollback without --to succeeded")
	}
}

// The version cannot be read any more: the volume keeps its newest, ver-9.
func TestSandboxVolumeRollbackDropped(t *testing.T) {
	f := &fakeCheckpointAPI{latest: "ver-9"}
	if code, out := runCheckpointCLI(t, f.serve(t), "sandbox", "volume", "rollback", "data", "--to", "ver-1"); code == 0 || strings.Contains(out, "ver-9") {
		t.Fatalf("rollback: code %d out %q", code, out)
	}
	f = &fakeCheckpointAPI{latest: "ver-9"}
	if code, out := runCheckpointCLI(t, f.serve(t), "sandbox", "volume", "rollback", "data", "--to", "ver-9"); code == 0 {
		t.Fatalf("rollback to the newest: code %d out %q", code, out)
	}
	f = &fakeCheckpointAPI{latest: "ver-8"}
	if code, out := runCheckpointCLI(t, f.serve(t), "sandbox", "volume", "rollback", "data", "--to", "ver-1"); code != 0 {
		t.Fatalf("rollback: code %d out %q", code, out)
	}
}

func TestSandboxVolumeFileListAndDownload(t *testing.T) {
	f := &fakeCheckpointAPI{}
	srv := f.serve(t)
	code, out := runCheckpointCLI(t, srv, "sandbox", "volume", "file", "list", "data", "/models")
	if code != 0 || !strings.Contains(out, "dir/") || !strings.Contains(out, "l -> a") || strings.Contains(out, "\x1b") {
		t.Fatalf("list: code %d out %q", code, out)
	}
	dir := t.TempDir()
	local := filepath.Join(dir, "saved")
	if code, out := runCheckpointCLI(t, srv, "sandbox", "volume", "file", "download", "data", "/m/w.bin", local); code != 0 || !strings.Contains(out, "ver-9") {
		t.Fatalf("download: code %d out %q", code, out)
	}
	if got, err := os.ReadFile(local); err != nil || string(got) != "contents of /m/w.bin" {
		t.Fatalf("saved %q, %v", got, err)
	}
	if code, _ := runCheckpointCLI(t, srv, "sandbox", "volume", "file", "download", "data", "/other", local); code == 0 {
		t.Fatal("a download replaced a local file")
	}
	if left, _ := os.ReadDir(dir); len(left) != 1 {
		t.Fatalf("left behind: %v", left)
	}
	if code, out := runCheckpointCLI(t, srv, "sandbox", "volume", "file", "download", "data", "/m/w.bin", "-"); code != 0 || out != "contents of /m/w.bin" {
		t.Fatalf("to stdout: code %d out %q", code, out)
	}
}

func TestSandboxVolumeFileUpload(t *testing.T) {
	var got struct{ path, mode, body string }
	state, polls := api.SandboxVolumeUploadApplied, 0
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		u := api.SandboxVolumeUpload{ID: "up-1", Path: "/m/w.bin", SizeBytes: 4, State: api.SandboxVolumeUploadPending}
		switch r.Method + " " + r.URL.Path {
		case "PUT /v1/sandbox-volumes/data/files":
			b, _ := io.ReadAll(r.Body)
			got.path, got.mode, got.body = r.URL.Query().Get("path"), r.URL.Query().Get("mode"), string(b)
			w.WriteHeader(http.StatusAccepted)
		case "GET /v1/sandbox-volumes/data/uploads/up-1":
			if polls++; polls >= 2 {
				u.State = state
				if state == api.SandboxVolumeUploadFailed {
					u.Error = "the volume is full"
				} else {
					u.Version = "ver-9"
				}
			}
		default:
			t.Errorf("unexpected %s %s", r.Method, r.URL.Path)
		}
		_ = json.NewEncoder(w).Encode(u)
	}))
	t.Cleanup(srv.Close)
	local := filepath.Join(t.TempDir(), "w.bin")
	if err := os.WriteFile(local, []byte("data"), 0o600); err != nil {
		t.Fatal(err)
	}
	args := []string{"sandbox", "volume", "file", "upload", "data", local, "/m/w.bin"}
	if code, out := runCheckpointCLI(t, srv, args...); code != 0 || !strings.Contains(out, "ver-9") || polls != 2 {
		t.Fatalf("upload: code %d out %q after %d polls", code, out, polls)
	}
	if got.path != "/m/w.bin" || got.mode != "600" || got.body != "data" {
		t.Fatalf("request = %+v", got)
	}
	state, polls = api.SandboxVolumeUploadFailed, 0
	if code, _ := runCheckpointCLI(t, srv, args...); code == 0 {
		t.Fatal("a failed upload succeeded")
	}
	polls = 0
	if code, _ := runCheckpointCLI(t, srv, append(args, "--no-wait")...); code != 0 || polls != 0 {
		t.Fatalf("--no-wait: code %d after %d polls", code, polls)
	}
	// An empty file is one.
	if err := os.Truncate(local, 0); err != nil {
		t.Fatal(err)
	}
	if code, _ := runCheckpointCLI(t, srv, append(args, "--no-wait")...); code != 0 || got.body != "" {
		t.Fatalf("an empty file: code %d, body %q", code, got.body)
	}
	if err := os.Truncate(local, int64(api.SandboxVolumeUploadMaxBytes)+1); err != nil {
		t.Fatal(err)
	}
	if code, _ := runCheckpointCLI(t, srv, args...); code == 0 {
		t.Fatal("a file over the limit was sent")
	}
}
