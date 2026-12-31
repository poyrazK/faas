package main_test

// adr: 20261228093500 — a folder uploads into a volume through a short
// sandbox: it skips what is there, deletes only when asked, publishes one
// version and always closes the sandbox.

import (
	"bytes"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/onebox-faas/faas/cmd/gregale"
	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/wsync"
)

// volumeUploadAPI is a platform whose sandbox mounts the volume at /volume.
type volumeUploadAPI struct {
	*syncSandbox
	created           api.CreateSandboxRequest
	published, closed int
	version           string
}

func (f *volumeUploadAPI) handle(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Content-Type", "application/json")
	volume := api.SandboxVolume{ID: "vol-1", Name: "data", SizeGB: 10, LatestVersion: &api.SandboxVolumeVersion{ID: f.version, State: "stored"}}
	switch r.Method + " " + r.URL.Path {
	case "GET /v1/sandbox-volumes/data":
		_ = json.NewEncoder(w).Encode(volume)
	case "POST /v1/sandbox-volumes/data/versions":
		f.published++
		f.version = "ver-2"
		volume.LatestVersion.ID = f.version
		_ = json.NewEncoder(w).Encode(volume)
	case "POST /v1/sandboxes":
		_ = json.NewDecoder(r.Body).Decode(&f.created)
		_ = json.NewEncoder(w).Encode(api.Sandbox{ID: commandSandboxID, State: "ready"})
	case "DELETE " + commandSandbox:
		f.closed++
		_ = json.NewEncoder(w).Encode(api.Sandbox{ID: commandSandboxID, State: "closed"})
	default:
		f.toVolume(r)
		f.syncSandbox.handle(w, r)
	}
}

// toVolume makes a /volume path one of the fake's directory.
func (f *volumeUploadAPI) toVolume(r *http.Request) {
	local := func(p string) string {
		rel, ok := strings.CutPrefix(p, "/volume/")
		if !ok {
			f.t.Errorf("%s names %q, not a path in the volume", r.URL.Path, p)
		}
		return rel
	}
	if q := r.URL.Query(); q.Has("path") {
		q.Set("path", local(q.Get("path")))
		r.URL.RawQuery = q.Encode()
	}
	if strings.HasSuffix(r.URL.Path, "/files:manifest") {
		var req api.SandboxManifestRequest
		_ = json.NewDecoder(r.Body).Decode(&req)
		req.Path = local(req.Path)
		body, _ := json.Marshal(req)
		r.Body = io.NopCloser(bytes.NewReader(body))
	}
}

func TestSandboxVolumeFolderUpload(t *testing.T) {
	local, volume := t.TempDir(), t.TempDir()
	// An ignore file is data here: it hides nothing.
	writeFiles(t, local, map[string]string{".gitignore": "weights/\n", "weights/a.bin": strings.Repeat("a", 1<<20), "same.txt": "same", "changed.txt": "new"})
	writeFiles(t, volume, map[string]string{"app/same.txt": "same", "app/changed.txt": "old", "app/extra/old.txt": "old", "other.txt": "outside"})
	root, err := os.OpenRoot(volume)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = root.Close() })
	f := &volumeUploadAPI{syncSandbox: &syncSandbox{t: t, root: root}, version: "ver-1"}
	stdout, stderr := commandSandboxCLI(t, f.handle)
	run := func(want int, extra ...string) string {
		t.Helper()
		stdout.Reset()
		stderr.Reset()
		args := append([]string{"sandbox", "volume", "file", "upload", "data", local, "/app"}, extra...)
		if code := main.Run(args); code != want {
			t.Fatalf("%v = %d, want %d\n%s%s", args, code, want, stdout, stderr)
		}
		return stdout.String()
	}

	if out := run(0); !strings.Contains(out, "Uploaded 3 files") || !strings.Contains(out, "ver-2") || !strings.Contains(out, "1 only the volume has") {
		t.Fatalf("upload: %q", out)
	}
	want := []api.SandboxVolumeAttach{{Volume: "data", MountPath: "/volume", Mode: api.SandboxVolumeModeRW}}
	if !slices.Equal(f.created.Volumes, want) || f.created.Network == nil || f.created.Network.Mode != api.SandboxNetworkNone {
		t.Fatalf("session = %+v", f.created)
	}
	if got, _ := os.ReadFile(filepath.Join(volume, "app/weights/a.bin")); len(got) != 1<<20 {
		t.Fatalf("a.bin has %d bytes", len(got))
	}
	if got, _ := os.ReadFile(filepath.Join(volume, "app/changed.txt")); string(got) != "new" {
		t.Fatalf("changed.txt = %q", got)
	}
	if f.published != 1 || f.closed != 1 {
		t.Fatalf("published %d versions, closed %d sessions", f.published, f.closed)
	}

	// The same folder again changes nothing, so it stores no version.
	if out := run(0); !strings.Contains(out, "already has the folder") || f.published != 1 || f.closed != 2 {
		t.Fatalf("again: %q, %d versions, %d closed", out, f.published, f.closed)
	}

	// --delete removes what the folder lacks, under the path only.
	if out := run(0, "--delete"); !strings.Contains(out, "1 deleted") || f.published != 2 {
		t.Fatalf("delete: %q", out)
	}
	if _, err := os.Stat(filepath.Join(volume, "app/extra")); !os.IsNotExist(err) {
		t.Fatalf("extra is still there: %v", err)
	}
	if _, err := os.Stat(filepath.Join(volume, "other.txt")); err != nil {
		t.Fatal(err)
	}

	// --delete is the consent a sync asks for before many deletes.
	many := map[string]string{}
	for i := range 60 {
		many[fmt.Sprintf("app/stale/%d.txt", i)] = "old"
	}
	writeFiles(t, volume, many)
	if out := run(0, "--delete"); !strings.Contains(out, "60 deleted") || f.published != 3 {
		t.Fatalf("delete many: %q, %s", out, stderr)
	}

	// An upload that fails publishes nothing itself, closes the session and
	// says how to go back.
	writeFiles(t, local, map[string]string{"changed.txt": "newer"})
	f.failNextPush.Store(true)
	run(3)
	if f.published != 3 || f.closed != 5 || !strings.Contains(stderr.String(), "rollback data --to ver-2") {
		t.Fatalf("failed upload: %d versions, %d closed, %s", f.published, f.closed, stderr)
	}
	if code := main.Run([]string{"sandbox", "volume", "file", "upload", "data", filepath.Join(local, "same.txt"), "/x", "--delete"}); code == 0 {
		t.Fatal("--delete with one file succeeded")
	}
}

func TestSplitSandboxVolumePush(t *testing.T) {
	put := func(p string, size int64) wsync.Op {
		return wsync.Op{Kind: wsync.OpPut, Path: p, Entry: wsync.Entry{Path: p, Type: wsync.TypeFile, Size: size}}
	}
	parts := main.SplitSandboxVolumePush([]wsync.Op{put("a", 4), {Kind: wsync.OpDelete, Path: "b"}, put("c", 5), put("d", 20), put("e", 1),
		{Kind: wsync.OpRemoveDir, Path: "f"}, {Kind: wsync.OpMakeDir, Path: "g"}}, 10)
	var got []string
	for _, part := range parts {
		var names []string
		for _, op := range part {
			names = append(names, op.Path)
		}
		got = append(got, strings.Join(names, ""))
	}
	if want := []string{"bf", "ac", "d", "eg"}; !slices.Equal(got, want) {
		t.Fatalf("parts = %v, want %v", got, want)
	}
}
