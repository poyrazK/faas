package journeys

import (
	"crypto/rand"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

// workspaceSync drives `gregale sandbox session sync` (ADR-20261218140941)
// against the journey's session the way a coding agent's user does:
//   - a first sync pushes the directory, skipping ignored paths;
//   - an edit inside a large file sends only some of its chunks, while a
//     file the sandbox wrote comes back down in the same two-way sync;
//   - a path changed on both sides stops the sync with
//     sandbox_sync_conflict and changes nothing, and keep-both keeps the
//     sandbox's version beside the local one.
//
// Skips where the session's node or image predates workspace sync.
func (j *sandboxJourney) workspaceSync(t *testing.T) {
	local := t.TempDir()
	big := make([]byte, 1<<20)
	_, _ = rand.Read(big)
	writeJourneyFiles(t, local, map[string]string{"a.txt": "one", "src/b.txt": "b", "node_modules/x/index.js": "ignored",
		"big.bin": string(big)})
	remote := "/workspace/sync-" + j.label
	sync := func(extra ...string) cliResult {
		return j.tg.run(t, 3*time.Minute, append([]string{"sandbox", "session", "sync", j.id, local, "--to", remote, "--json"}, extra...)...)
	}
	res := sync()
	if res.problemCode() == "sandbox_unsupported" {
		t.Skipf("this session's node predates workspace sync: %s", tail(string(res.stderr), 300))
	}
	if res.exit != 0 {
		t.Fatalf("first sync: exit %d: %s", res.exit, j.tg.redact(tail(string(res.stderr), 500)))
	}
	report := object(t, res.stdout)
	if pushed, _ := report["pushed"].(map[string]any); report["applied"] != true || pushed["written"] != float64(3) {
		t.Fatalf("first sync report = %v, want 3 files pushed", report)
	}
	if got := j.mustRunIn(t, j.id, j.token, "cat "+remote+"/a.txt; test ! -e "+remote+"/node_modules && echo :skipped"); got != "one:skipped" {
		t.Fatalf("the sandbox holds %q, want one:skipped", got)
	}

	// A local edit inside big.bin and a sandbox-side file, in one sync.
	copy(big[512<<10:], "local edit in the middle")
	writeJourneyFiles(t, local, map[string]string{"big.bin": string(big)})
	j.mustRunIn(t, j.id, j.token, "echo from-sandbox > "+remote+"/r.txt")
	res = sync()
	if res.exit != 0 {
		t.Fatalf("second sync: exit %d: %s", res.exit, j.tg.redact(tail(string(res.stderr), 500)))
	}
	report = object(t, res.stdout)
	pushed, _ := report["pushed"].(map[string]any)
	pulled, _ := report["pulled"].(map[string]any)
	chunks, _ := pushed["chunks"].(map[string]any)
	if pushed["written"] != float64(1) || pulled["written"] != float64(1) {
		t.Fatalf("second sync report = %v, want big.bin up and r.txt down", report)
	}
	if reused, _ := chunks["reused"].(float64); reused == 0 {
		t.Errorf("the edited big.bin reused no chunks: %v", chunks)
	}
	if got, _ := os.ReadFile(filepath.Join(local, "r.txt")); strings.TrimSpace(string(got)) != "from-sandbox" {
		t.Fatalf("r.txt = %q", got)
	}

	// Both sides change a.txt: the sync stops, then keep-both keeps both.
	writeJourneyFiles(t, local, map[string]string{"a.txt": "local two"})
	j.mustRunIn(t, j.id, j.token, "echo sandbox-two > "+remote+"/a.txt")
	res = sync()
	if res.exit == 0 || res.problemCode() != "sandbox_sync_conflict" {
		t.Fatalf("conflicting sync: exit %d, code %q: %s", res.exit, res.problemCode(), j.tg.redact(tail(string(res.stderr), 500)))
	}
	res = sync("--on-conflict", "keep-both")
	if res.exit != 0 {
		t.Fatalf("keep-both sync: exit %d: %s", res.exit, j.tg.redact(tail(string(res.stderr), 500)))
	}
	if got, _ := os.ReadFile(filepath.Join(local, "a.txt.remote-conflict")); strings.TrimSpace(string(got)) != "sandbox-two" {
		t.Errorf("a.txt.remote-conflict = %q", got)
	}
	if got := j.mustRunIn(t, j.id, j.token, "cat "+remote+"/a.txt"); got != "local two" {
		t.Errorf("the sandbox's a.txt = %q, want the local version", got)
	}
}

func writeJourneyFiles(t *testing.T, dir string, files map[string]string) {
	t.Helper()
	for name, body := range files {
		p := filepath.Join(dir, filepath.FromSlash(name))
		if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(p, []byte(body), 0o644); err != nil {
			t.Fatal(err)
		}
	}
}
