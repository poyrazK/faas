package sandboxpatch_test

import (
	"bytes"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/sandboxpatch"
	"github.com/onebox-faas/faas/pkg/workspacearchive"
)

func TestSandboxJobPatchAppliesToBaseline(t *testing.T) {
	git, err := exec.LookPath("git")
	if err != nil {
		t.Skip("Git is required to check the generated patch")
	}
	base, edited := t.TempDir(), t.TempDir()
	before := map[string]string{
		"réview path.txt": "keep\nold line\ncommon\nold ending",
		"gone.txt":        "remove me\n",
		"empty-gone":      "",
		"mode.sh":         "echo hello\n",
	}
	after := map[string]string{
		"réview path.txt": "keep\nnew line\ncommon\nnew ending\n",
		"new.txt":         "added without a final newline",
		"empty-new":       "",
		"mode.sh":         "echo hello\n",
	}
	writePatchTree(t, base, before)
	writePatchTree(t, edited, after)
	if err := os.Chmod(filepath.Join(edited, "mode.sh"), 0o700); err != nil {
		t.Fatal(err)
	}
	patch, err := sandboxpatch.Build(t.Context(), indexPatchTree(t, base), indexPatchTree(t, edited), false)
	if err != nil || !patch.Complete || patch.ChangedFiles != 6 || len(patch.Files) != 6 {
		t.Fatalf("patch = %+v, %v", patch, err)
	}
	runGit := func(args ...string) {
		t.Helper()
		cmd := exec.CommandContext(t.Context(), git, args...)
		cmd.Dir = base
		cmd.Stdin = strings.NewReader(patch.Patch)
		if out, err := cmd.CombinedOutput(); err != nil {
			t.Fatalf("git %v: %v\n%s\n%s", args, err, out, patch.Patch)
		}
	}
	runGit("init", "--quiet")
	runGit("apply", "--check")
	runGit("apply")
	for name, want := range after {
		got, err := os.ReadFile(filepath.Join(base, name))
		if err != nil || string(got) != want {
			t.Fatalf("%q = %q, %v, want %q", name, got, err, want)
		}
	}
	for _, name := range []string{"gone.txt", "empty-gone"} {
		if _, err := os.Stat(filepath.Join(base, name)); !os.IsNotExist(err) {
			t.Fatalf("%q after patch: %v", name, err)
		}
	}
	info, err := os.Stat(filepath.Join(base, "mode.sh"))
	if err != nil || info.Mode()&0o100 == 0 {
		t.Fatalf("mode change missing: %v, %v", info, err)
	}
}

func TestSandboxJobPatchReportsBinaryAndClipsWholeFiles(t *testing.T) {
	base, edited := t.TempDir(), t.TempDir()
	writePatchTree(t, base, map[string]string{"asset.bin": "\x00old"})
	writePatchTree(t, edited, map[string]string{
		"asset.bin": "\x00new",
		"bulky.bin": "\x00" + strings.Repeat("b", api.SandboxJobPatchMaxFileBytes),
		"a-small":   "included\n",
		"z-large":   strings.Repeat("diff preview line\n", 600),
	})
	before, after := indexPatchTree(t, base), indexPatchTree(t, edited)
	preview, err := sandboxpatch.Build(t.Context(), before, after, true)
	if err != nil || !preview.Preview || preview.Complete || !preview.PatchTruncated || preview.UnsupportedFiles != 2 ||
		preview.ChangedFiles != 4 || len(preview.Patch) > api.SandboxJobPatchPreviewMaxBytes {
		t.Fatalf("bounded preview = %+v, %v", preview, err)
	}
	if len(preview.Files) != 4 || preview.Files[1].Path != "asset.bin" || preview.Files[1].Format != "binary" ||
		preview.Files[2].Path != "bulky.bin" || preview.Files[2].Format != "binary" ||
		!strings.Contains(preview.Patch, "+included\n") || strings.Contains(preview.Patch, "z-large") ||
		strings.Contains(preview.Patch, "\x00") {
		t.Fatalf("preview included a partial or binary section: %+v", preview)
	}
	full, err := sandboxpatch.Build(t.Context(), before, after, false)
	if err != nil || full.Complete || full.PatchTruncated || !strings.Contains(full.Patch, "z-large") {
		t.Fatalf("full source comparison = %+v, %v", full, err)
	}
}

func writePatchTree(t *testing.T, dir string, files map[string]string) {
	t.Helper()
	for name, data := range files {
		if err := os.WriteFile(filepath.Join(dir, name), []byte(data), 0o600); err != nil {
			t.Fatal(err)
		}
	}
}

func indexPatchTree(t *testing.T, dir string) sandboxpatch.Tree {
	t.Helper()
	var archive bytes.Buffer
	if err := workspacearchive.Create(&archive, dir, api.SandboxJobPatchArchiveMaxBytes, api.SandboxJobPatchMaxEntries); err != nil {
		t.Fatal(err)
	}
	tree, err := sandboxpatch.ReadTree(t.Context(), &archive, "")
	if err != nil {
		t.Fatal(err)
	}
	return tree
}
