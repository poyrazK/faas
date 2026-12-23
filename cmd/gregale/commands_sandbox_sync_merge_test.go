package main_test

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/onebox-faas/faas/cmd/gregale"
	"github.com/onebox-faas/faas/pkg/api"
)

func textOf(t *testing.T, dir, p string) string {
	t.Helper()
	data, err := os.ReadFile(filepath.Join(dir, p))
	if err != nil {
		t.Fatal(err)
	}
	return string(data)
}

// TestSandboxSessionSyncMerges: edits of one file on different lines are
// joined on both sides, the local version is kept, and a second sync finds
// nothing to do.
func TestSandboxSessionSyncMerges(t *testing.T) {
	const was = "one\ntwo\nthree\nfour\n"
	local, remote, _, sync, stdout, stderr := syncFixture(t, map[string]string{"dir/a.txt": was, "b.txt": "b"}, nil)
	if code := sync(); code != 0 {
		t.Fatalf("first sync: %s", stderr)
	}
	const mine, merged = "ONE\ntwo\nthree\nfour\n", "ONE\ntwo\nthree\nFOUR\n"
	edit := func() {
		writeFiles(t, local, map[string]string{"dir/a.txt": mine})
		writeFiles(t, remote, map[string]string{"app/dir/a.txt": "one\ntwo\nthree\nFOUR\n", "app/b.txt": "changed there"})
	}
	edit()
	if code := sync("--dry-run"); code != 0 || !strings.Contains(stdout.String(), "merge") || textOf(t, local, "dir/a.txt") != mine {
		t.Fatalf("dry run %d: %s%s", code, stdout, stderr)
	}
	if code := sync("--merge=false"); code != 1 || textOf(t, local, "b.txt") != "b" {
		t.Fatalf("--merge=false %d: %s", code, stderr)
	}
	if code := sync(); code != 0 || !strings.Contains(stdout.String(), "Merged your edits of dir/a.txt") {
		t.Fatalf("merge %d: %s%s", code, stdout, stderr)
	}
	if l, r := textOf(t, local, "dir/a.txt"), textOf(t, remote, "app/dir/a.txt"); l != merged || r != merged || textOf(t, local, "b.txt") != "changed there" {
		t.Fatalf("local %q, sandbox %q", l, r)
	}
	if code := sync(); code != 0 || !strings.Contains(stdout.String(), "Already in sync") {
		t.Fatalf("after the merge %d: %s%s", code, stdout, stderr)
	}
	// One run holds what the pull and the merge replaced.
	if code := main.Run([]string{"sandbox", "session", "sync-restore", local, "--from", "latest"}); code != 0 {
		t.Fatalf("restore: %s", stderr)
	}
	if a, b := textOf(t, local, "dir/a.txt"), textOf(t, local, "b.txt"); a != mine || b != "b" {
		t.Fatalf("restored %q and %q", a, b)
	}
}

// TestSandboxSessionSyncMergeAfterFailedPush: a merge whose push failed is
// finished by the next sync.
func TestSandboxSessionSyncMergeAfterFailedPush(t *testing.T) {
	local, remote, sb, sync, _, stderr := syncFixture(t, map[string]string{"a.txt": "1\n2\n3\n"}, nil)
	if code := sync(); code != 0 {
		t.Fatalf("first sync: %s", stderr)
	}
	writeFiles(t, local, map[string]string{"a.txt": "L\n2\n3\n"})
	writeFiles(t, remote, map[string]string{"app/a.txt": "1\n2\nR\n"})
	sb.failNextPush.Store(true)
	if code := sync(); code == 0 {
		t.Fatal("the failed push answered 0")
	}
	if code := sync(); code != 0 {
		t.Fatalf("the sync after: %s", stderr)
	}
	if l, r := textOf(t, local, "a.txt"), textOf(t, remote, "app/a.txt"); l != "L\n2\nR\n" || r != l {
		t.Fatalf("local %q, sandbox %q", l, r)
	}
}

// TestSandboxSessionSyncDoesNotMerge: what a line merge would guess at, or
// break, stays a conflict and changes nothing, beside files that would
// merge.
func TestSandboxSessionSyncDoesNotMerge(t *testing.T) {
	const good = "1\n2\n3\n"
	for name, tt := range map[string]struct{ file, was, mine, theirs string }{
		"the same line": {"a.txt", "1\n2\n3\n", "1\nL\n3\n", "1\nR\n3\n"},
		"binary":        {"a.bin", "1\n\x00\n3\n", "L\n\x00\n3\n", "1\n\x00\nR\n"},
		// Each side wraps some elements, and the wraps would interleave.
		"broken JSON": {"a.json", "[\n1,\n2,\n3,\n4,\n5,\n6,\n7,\n8\n]\n",
			"[\n[1,\n2,\n3,\n4,\n5],\n6,\n7,\n8\n]\n", "[\n1,\n2,\n{\"k\": [3,\n4,\n5,\n6,\n7]},\n8\n]\n"},
	} {
		t.Run(name, func(t *testing.T) {
			local, remote, _, sync, _, stderr := syncFixture(t, map[string]string{tt.file: tt.was, "good.txt": good}, nil)
			if code := sync(); code != 0 {
				t.Fatalf("first sync: %s", stderr)
			}
			writeFiles(t, local, map[string]string{tt.file: tt.mine, "good.txt": "L\n2\n3\n"})
			writeFiles(t, remote, map[string]string{"app/" + tt.file: tt.theirs, "app/good.txt": "1\n2\nR\n"})
			if code := sync("--json"); code != 1 || !strings.Contains(stderr.String(), api.CodeSandboxSyncConflict) || strings.Contains(stderr.String(), "good.txt") {
				t.Fatalf("sync %d: %s", code, stderr)
			}
			if textOf(t, local, tt.file) != tt.mine || textOf(t, local, "good.txt") != "L\n2\n3\n" || textOf(t, remote, "app/"+tt.file) != tt.theirs {
				t.Fatal("a stopped sync changed something")
			}
		})
	}
}
