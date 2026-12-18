package main_test

import (
	"encoding/json"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"

	"github.com/onebox-faas/faas/cmd/gregale"
	"github.com/onebox-faas/faas/pkg/api"
)

func TestSandboxJobCLIPatchWritesOnlyCompleteNewFile(t *testing.T) {
	const id = "bef22c06-0500-4a76-a27d-1e7cd32096d7"
	const patch = "diff --git a/a.txt b/a.txt\n--- a/a.txt\n+++ b/a.txt\n@@ -1 +1 @@\n-old\n+new\n"
	var binaryChange atomic.Bool
	stdout, stderr := commandSandboxCLI(t, func(w http.ResponseWriter, r *http.Request) {
		checkSandboxDirectoryAuthorization(t, r, "Bearer fp_command_fixture")
		if r.Method != http.MethodGet || r.URL.Path != "/v1/sandbox-jobs/"+id+"/patch" || r.URL.RawQuery != "" {
			t.Errorf("unexpected patch request %s %s", r.Method, r.URL)
			http.NotFound(w, r)
			return
		}
		out := api.SandboxJobPatch{JobID: id, Patch: patch, ChangedFiles: 1, Complete: true,
			Files: []api.SandboxJobPatchFile{{Path: "a.txt", Change: "modified", Format: "text"}}}
		if binaryChange.Load() {
			out.Complete, out.UnsupportedFiles, out.ChangedFiles = false, 1, 2
			out.Files = append(out.Files, api.SandboxJobPatchFile{Path: "asset.bin", Change: "modified", Format: "binary"})
		}
		_ = json.NewEncoder(w).Encode(out)
	})
	path := filepath.Join(t.TempDir(), "fix.patch")
	args := []string{"--json", "sandbox", "job", "patch", id, "--out", path}
	if code := main.Run(args); code != 0 || !strings.Contains(stdout.String(), "fix.patch") || strings.Contains(stdout.String(), "diff --git") {
		t.Fatalf("patch export exited %d, output = %s %s", code, stdout, stderr)
	}
	if got, err := os.ReadFile(path); err != nil || string(got) != patch {
		t.Fatalf("patch file = %q, %v", got, err)
	}
	if code := main.Run(args); code == 0 {
		t.Fatal("existing patch was overwritten")
	}
	if got, err := os.ReadFile(path); err != nil || string(got) != patch {
		t.Fatalf("existing patch file = %q, %v", got, err)
	}
	binaryChange.Store(true)
	stdout.Reset()
	args[len(args)-1] = filepath.Join(t.TempDir(), "incomplete.patch")
	if code := main.Run(args); code == 0 || !strings.Contains(stdout.String(), "asset.bin") || !strings.Contains(stdout.String(), "binary") {
		t.Fatalf("incomplete patch exited %d, output = %s %s", code, stdout, stderr)
	}
	if _, err := os.Stat(args[len(args)-1]); !os.IsNotExist(err) {
		t.Fatalf("partial patch file: %v", err)
	}
}
