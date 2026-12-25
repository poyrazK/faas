package journeys

import (
	"crypto/rand"
	"fmt"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/onebox-faas/faas/pkg/api"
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
	if report["applied"] != true || num(report, "pushed.written") != 3 {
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
	if num(report, "pushed.written") != 1 || num(report, "pulled.written") != 1 {
		t.Fatalf("second sync report = %v, want big.bin up and r.txt down", report)
	}
	if num(report, "pushed.chunks.reused") == 0 {
		t.Errorf("the edited big.bin reused no chunks: %v", field(report, "pushed.chunks"))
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

	// An empty directory made on each side reaches the other.
	if err := os.Mkdir(filepath.Join(local, "empty-here"), 0o755); err != nil {
		t.Fatal(err)
	}
	j.mustRunIn(t, j.id, j.token, "mkdir "+remote+"/empty-there")
	if res = sync(); res.exit != 0 {
		t.Fatalf("sync of empty directories: exit %d: %s", res.exit, j.tg.redact(tail(string(res.stderr), 500)))
	}
	if st, err := os.Stat(filepath.Join(local, "empty-there")); err != nil || !st.IsDir() {
		t.Errorf("the sandbox's empty directory did not arrive: %v", err)
	}
	if got := j.mustRunIn(t, j.id, j.token, "test -d "+remote+"/empty-here && echo made"); got != "made" {
		t.Errorf("the local empty directory did not reach the sandbox: %q", got)
	}
}

// workspaceSyncSafety drives what keeps a two-way sync from losing work
// (ADR-20261218140941 amendments 1, 3 and 5):
//   - edits of one text file on different lines merge, on both sides;
//   - a sandbox that deletes most of the tree does not empty the local
//     directory: the sync stops until --allow-deletes;
//   - `session undo` brings the deleted files back, and the next sync
//     returns them to the sandbox.
func (j *sandboxJourney) workspaceSyncSafety(t *testing.T) {
	j.refreshToken(t)
	const deleted = 12 // over wsync.BulkDeleteMin, and most of the tree
	local, remote := t.TempDir(), "/workspace/safety-"+j.label
	files := map[string]string{"notes.txt": "one\ntwo\nthree\nfour\nfive\nsix\n"}
	for i := range deleted {
		files[fmt.Sprintf("many/%02d.txt", i)] = fmt.Sprintf("file %d", i)
	}
	writeJourneyFiles(t, local, files)
	cli := func(args ...string) cliResult { return j.tg.run(t, 3*time.Minute, append(args, "--json")...) }
	sync := func(extra ...string) cliResult {
		return cli(append([]string{"sandbox", "session", "sync", j.id, local, "--to", remote}, extra...)...)
	}
	synced := func(what string, res cliResult) map[string]any {
		t.Helper()
		if res.exit != 0 {
			t.Fatalf("%s: exit %d: %s", what, res.exit, j.tg.redact(tail(string(res.stderr), 500)))
		}
		return object(t, res.stdout)
	}
	if res := cli("sandbox", "session", "undo", local); res.exit != 0 {
		if said := string(res.stderr) + string(res.stdout); !strings.Contains(said, "nknown command") && !strings.Contains(said, "nknown subcommand") {
			t.Fatalf("list kept files: exit %d: %s", res.exit, j.tg.redact(tail(said, 500)))
		}
		t.Skip("this gregale CLI has no sandbox session undo")
	}
	if res := sync(); res.problemCode() == "sandbox_unsupported" {
		t.Skipf("this session's node predates workspace sync: %s", tail(string(res.stderr), 300))
	} else {
		synced("first sync", res)
	}

	writeJourneyFiles(t, local, map[string]string{"notes.txt": "ONE\ntwo\nthree\nfour\nfive\nsix\n"})
	j.mustRunIn(t, j.id, j.token, "sed -i s/six/SIX/ "+remote+"/notes.txt")
	report := synced("merging sync", sync())
	const merged = "ONE\ntwo\nthree\nfour\nfive\nSIX"
	if got, _ := os.ReadFile(filepath.Join(local, "notes.txt")); string(got) != merged+"\n" {
		t.Errorf("the merged notes.txt = %q here (report %v)", got, report)
	}
	if got := j.mustRunIn(t, j.id, j.token, "cat "+remote+"/notes.txt"); got != merged {
		t.Errorf("the merged notes.txt = %q in the sandbox", got)
	}

	kept := func() int {
		got, _ := filepath.Glob(filepath.Join(local, "many", "*.txt"))
		return len(got)
	}
	j.mustRunIn(t, j.id, j.token, "rm -r "+remote+"/many")
	if res := sync(); res.exit == 0 || res.problemCode() != api.CodeSandboxSyncBulkDelete {
		t.Fatalf("a sync that deletes %d files: exit %d, code %q: %s", deleted, res.exit, res.problemCode(), j.tg.redact(tail(string(res.stderr), 500)))
	}
	if n := kept(); n != deleted {
		t.Fatalf("%d of %d files are left after a sync that stopped", n, deleted)
	}
	report = synced("sync --allow-deletes", sync("--allow-deletes"))
	if n := kept(); n != 0 || str(report, "kept_as") == "" {
		t.Fatalf("%d files are left after --allow-deletes, want 0 and a kept_as: %v", n, report)
	}
	synced("undo", cli("sandbox", "session", "undo", local, "--from", str(report, "kept_as")))
	if n := kept(); n != deleted {
		t.Fatalf("undo brought back %d of %d files", n, deleted)
	}
	synced("sync after undo", sync())
	if got := j.mustRunIn(t, j.id, j.token, "ls "+remote+"/many | wc -l"); strings.TrimSpace(got) != strconv.Itoa(deleted) {
		t.Errorf("the sandbox holds %s of %d restored files", got, deleted)
	}
}

var (
	sandboxDevSession = regexp.MustCompile(`(?m)^Sandbox ([0-9a-f-]{36})\.$`)
	sandboxDevForward = regexp.MustCompile(`Forwarding (http://\S+) to port`)
)

// sandboxDev drives `gregale sandbox dev` (ADR-20261218140941 amendment 4)
// as a developer would: it starts a session, serves the directory from the
// sandbox on a local port, shows a saved edit without a restart, brings back
// what the program wrote, and on Ctrl-C closes the session it started.
func (j *sandboxJourney) sandboxDev(t *testing.T) {
	const port = 8431
	local := t.TempDir()
	writeJourneyFiles(t, local, map[string]string{"index.html": "dev-v1"})
	cmd := exec.Command(j.tg.cli, "--non-interactive", "--json=false", "sandbox", "dev", local, "--port", strconv.Itoa(port),
		"--", "sh", "-c", "echo made-in-sandbox > made.txt; exec python3 -m http.server "+strconv.Itoa(port))
	cmd.Env, cmd.Dir = j.tg.cliEnv(j.tg.token), j.tg.home
	logPath := filepath.Join(t.TempDir(), "dev.log")
	logFile, err := os.Create(logPath)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = logFile.Close() }()
	cmd.Stdout, cmd.Stderr = logFile, logFile
	out := func() string {
		b, _ := os.ReadFile(logPath)
		return string(b)
	}
	if err := cmd.Start(); err != nil {
		t.Fatalf("start sandbox dev: %v", err)
	}
	exited := make(chan struct{})
	go func() { defer close(exited); _ = cmd.Wait() }()
	id := func() string {
		if m := sandboxDevSession.FindStringSubmatch(out()); m != nil {
			return m[1]
		}
		return ""
	}
	t.Cleanup(func() {
		_ = cmd.Process.Kill()
		<-exited
		if s := id(); s != "" { // closed already when the journey passed
			j.tg.apiCall(http.MethodDelete, "/v1/sandboxes/"+s, nil, j.key)
		}
	})
	said := func() string { return j.tg.redact(tail(out(), 800)) }
	ended := func() bool {
		select {
		case <-exited:
			return true
		default:
			return false
		}
	}
	serves := func(want string) func() (bool, string) {
		return func() (bool, string) {
			if ended() {
				if text := out(); strings.Contains(text, "nknown command") || strings.Contains(text, "nknown subcommand") {
					t.Skipf("this gregale CLI has no sandbox dev: %s", said())
				} else if strings.Contains(text, "capacity_unavailable") {
					t.Skipf("no room for another session: %s", said())
				}
				t.Fatalf("sandbox dev ended by itself (exit %d): %s", cmd.ProcessState.ExitCode(), said())
			}
			m := sandboxDevForward.FindStringSubmatch(out())
			if m == nil {
				return false, "no forwarded port yet: " + said()
			}
			r := send(http.MethodGet, m[1]+"/", nil, nil)
			return r.status == http.StatusOK && strings.Contains(string(r.body), want), r.String()
		}
	}
	eventually(t, "the sandbox serving the directory", 4*time.Minute, 2*time.Second, serves("dev-v1"))
	writeJourneyFiles(t, local, map[string]string{"index.html": "dev-v2 saved"})
	start := time.Now()
	eventually(t, "a saved edit served from the sandbox", time.Minute, 500*time.Millisecond, serves("dev-v2 saved"))
	t.Logf("metric sandbox_dev_edit_to_served_s=%.1f", time.Since(start).Seconds())

	if err := cmd.Process.Signal(os.Interrupt); err != nil {
		t.Fatalf("interrupt sandbox dev: %v", err)
	}
	select {
	case <-exited:
	case <-time.After(2 * time.Minute):
		t.Fatalf("sandbox dev still runs 2 minutes after Ctrl-C: %s", said())
	}
	if code := cmd.ProcessState.ExitCode(); code != 0 {
		t.Errorf("sandbox dev exited %d after Ctrl-C: %s", code, said())
	}
	if got, _ := os.ReadFile(filepath.Join(local, "made.txt")); strings.TrimSpace(string(got)) != "made-in-sandbox" {
		t.Errorf("made.txt = %q here, want what the program wrote", got)
	}
	eventually(t, "the session closing", time.Minute, 2*time.Second, func() (bool, string) {
		state := j.view(t, id()).State
		return state == "closed", "state " + state
	})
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
