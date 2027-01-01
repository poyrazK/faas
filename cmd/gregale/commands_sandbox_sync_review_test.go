package main_test

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/onebox-faas/faas/cmd/gregale"
)

// TestSandboxSessionSyncReview: --diff shows the sandbox's changes and makes
// none, and --only takes the picked ones at the version that was reviewed.
func TestSandboxSessionSyncReview(t *testing.T) {
	local, remote, _, sync, stdout, stderr := syncFixture(t, map[string]string{"src/a.txt": "one\ntwo\nthree\n", "b.txt": "b\n", "gone.txt": "g", "mine.txt": "m"}, nil)
	if code := sync(); code != 0 {
		t.Fatalf("first sync: %s", stderr)
	}
	writeFiles(t, remote, map[string]string{"app/src/a.txt": "one\nTWO\nthree\n", "app/b.txt": "B\n", "app/bin": "\x00\x01"})
	if err := os.Remove(filepath.Join(remote, "app/gone.txt")); err != nil {
		t.Fatal(err)
	}
	writeFiles(t, local, map[string]string{"mine.txt": "M"})

	if code := sync("--diff"); code != 0 {
		t.Fatalf("diff: %s", stderr)
	}
	for _, want := range []string{"put src/a.txt", "-two", "+TWO", "No diff: it is not text", "delete gone.txt", "1 change(s) in the sandbox"} {
		if !strings.Contains(stdout.String(), want) {
			t.Errorf("no %q in %s", want, stdout)
		}
	}
	if textOf(t, local, "src/a.txt") != "one\ntwo\nthree\n" || textOf(t, remote, "app/mine.txt") != "m" {
		t.Fatal("a review changed something")
	}

	if code := sync("--only", "src"); code != 0 || !strings.Contains(stdout.String(), "4 other changed path(s) left") {
		t.Fatalf("only src: %s %s", stdout, stderr)
	}
	if textOf(t, local, "src/a.txt") != "one\nTWO\nthree\n" || textOf(t, local, "b.txt") != "b\n" || textOf(t, local, "gone.txt") != "g" || textOf(t, remote, "app/mine.txt") != "m" {
		t.Fatal("--only src synced another path, or not src")
	}

	main.WithResetJSONOutput(t, true)
	if code := main.Run([]string{"--json", "sandbox", "session", "sync", commandSandboxID, local, "--to", "/workspace/app", "--diff"}); code != 0 {
		t.Fatalf("json diff: %s", stderr)
	}
	var review struct {
		Total, Outgoing int
		Changes         []struct{ Path, Op, Version, Diff string }
	}
	text := stdout.String()
	if err := json.Unmarshal([]byte(text[strings.Index(text, "{"):]), &review); err != nil {
		t.Fatalf("%v: %s", err, text)
	}
	version := ""
	for _, c := range review.Changes {
		if c.Path == "b.txt" && strings.Contains(c.Diff, "+B") {
			version = c.Version
		}
	}
	if review.Total != 3 || review.Outgoing != 1 || version == "" {
		t.Fatalf("review %+v", review)
	}
	*main.JsonOutput = false
	writeFiles(t, remote, map[string]string{"app/b.txt": "B2\n"})
	if code := sync("--only", version+"=b.txt"); code != 1 || !strings.Contains(stderr.String(), "changed b.txt since") || textOf(t, local, "b.txt") != "b\n" {
		t.Fatalf("a file changed since the review: exit %d, %s", code, stderr)
	}
	for _, bad := range [][]string{{"--only", "../x"}, {"--only", "src", "--watch"}, {"--diff", "--dry-run"}, {"--diff", "--", "true"}} {
		if code := sync(bad...); code != 1 {
			t.Errorf("%v: exit %d", bad, code)
		}
	}
	if code := sync(); code != 0 || textOf(t, local, "b.txt") != "B2\n" || textOf(t, remote, "app/mine.txt") != "M" {
		t.Fatalf("the rest: %s", stderr)
	}
}
