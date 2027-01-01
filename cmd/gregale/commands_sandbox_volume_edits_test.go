package main_test

// adr: 20261228053000 amendment 1 — the CLI deletes, moves and makes files in
// a volume, waits until it has the change, and compares two of its versions.

import (
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/onebox-faas/faas/pkg/api"
)

func TestSandboxVolumeFileChanges(t *testing.T) {
	var got string
	failed := false
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		u := api.SandboxVolumeUpload{ID: "up-1", Path: "/a", ToPath: "/b", State: api.SandboxVolumeUploadPending}
		if r.Method == http.MethodGet {
			if u.State, u.Version = api.SandboxVolumeUploadApplied, "ver-9"; failed {
				u.State, u.Version, u.Error = api.SandboxVolumeUploadFailed, "", "nothing is at this path"
			}
		} else {
			b, _ := io.ReadAll(r.Body)
			got = strings.TrimSpace(r.Method + " " + r.URL.RequestURI() + " " + string(b))
			w.WriteHeader(http.StatusAccepted)
		}
		_ = json.NewEncoder(w).Encode(u)
	}))
	t.Cleanup(srv.Close)
	for _, tc := range []struct {
		args []string
		want string
	}{
		{[]string{"file", "delete", "data", "/a"}, "DELETE /v1/sandbox-volumes/data/files?path=%2Fa"},
		{[]string{"file", "delete", "data", "/a", "--recursive"}, "DELETE /v1/sandbox-volumes/data/files?path=%2Fa&recursive=true"},
		{[]string{"file", "move", "data", "/a", "/b"}, `POST /v1/sandbox-volumes/data/files:move {"from":"/a","to":"/b"}`},
		{[]string{"directory", "create", "data", "/d"}, `POST /v1/sandbox-volumes/data/files:mkdir {"path":"/d"}`},
	} {
		args := append([]string{"sandbox", "volume"}, tc.args...)
		if code, out := runCheckpointCLI(t, srv, args...); code != 0 || got != tc.want || !strings.Contains(out, "ver-9") {
			t.Errorf("%v: code %d out %q, sent %s", tc.args, code, out, got)
		}
		if code, out := runCheckpointCLI(t, srv, append(args, "--no-wait")...); code != 0 || strings.Contains(out, "ver-9") {
			t.Errorf("%v --no-wait: code %d out %q", tc.args, code, out)
		}
		failed = true
		if code, _ := runCheckpointCLI(t, srv, args...); code == 0 {
			t.Errorf("%v: a failed change succeeded", tc.args)
		}
		failed = false
		if code, _ := runCheckpointCLI(t, srv, args[:len(args)-1]...); code == 0 && !strings.HasPrefix(args[len(args)-1], "--") {
			t.Errorf("%v: a missing argument succeeded", tc.args)
		}
	}
	if code, _ := runCheckpointCLI(t, srv, "sandbox", "volume", "file", "move", "data", "/a", "/b", "--recursive"); code == 0 {
		t.Error("move took --recursive")
	}
}

func TestSandboxVolumeDiff(t *testing.T) {
	file := func(kind string, size int64) *api.SandboxVolumeFile {
		return &api.SandboxVolumeFile{Type: kind, SizeBytes: size}
	}
	d := api.SandboxVolumeDiff{From: "ver-1", To: "ver-2", Items: []api.SandboxVolumeChange{
		{Path: "/a\x1b[31m", Change: "added", To: file("file", 5)}, {Path: "/d", Change: "removed", From: file("dir", 4096)},
		{Path: "/m", Change: "modified", From: file("file", 1), To: file("file", 2)}, {Path: "/k", Change: "modified", From: file("dir", 1), To: file("file", 2)}}}
	var query string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		query = r.URL.RequestURI()
		_ = json.NewEncoder(w).Encode(d)
	}))
	t.Cleanup(srv.Close)
	code, out := runCheckpointCLI(t, srv, "sandbox", "volume", "diff", "data", "ver-1")
	lines := strings.Split(strings.TrimSpace(out), "\n")
	if code != 0 || len(lines) != 4 || strings.Contains(out, "\x1b") || !strings.HasPrefix(lines[1], "D  /d/") || !strings.HasPrefix(lines[2], "M  /m  (") ||
		!strings.Contains(lines[3], "file, was dir") || query != "/v1/sandbox-volumes/data/files:diff?from=ver-1" {
		t.Fatalf("diff: code %d %q, asked %s", code, out, query)
	}
	if code, _ := runCheckpointCLI(t, srv, "sandbox", "volume", "diff", "data", "ver-1", "ver-2", "--path", "/m"); code != 0 || query != "/v1/sandbox-volumes/data/files:diff?from=ver-1&path=%2Fm&to=ver-2" {
		t.Fatalf("asked %s", query)
	}
	d.Items = nil
	if code, out := runCheckpointCLI(t, srv, "sandbox", "volume", "diff", "data", "ver-1"); code != 0 || !strings.Contains(out, "No files differ") {
		t.Fatalf("no changes: code %d %q", code, out)
	}
	if code, _ := runCheckpointCLI(t, srv, "sandbox", "volume", "diff", "data"); code == 0 {
		t.Fatal("a diff of nothing succeeded")
	}
}
