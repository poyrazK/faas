package journeys

import (
	"context"
	"encoding/json"
	"net/http"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/modelcontextprotocol/go-sdk/mcp"
)

// syncDir is one local directory and the sandbox directory it syncs with.
type syncDir struct {
	j             *sandboxJourney
	local, remote string
}

// newSyncDir makes the first sync of files with the main session. It skips
// where the session's node or the gregale CLI predates what the step checks.
func (j *sandboxJourney) newSyncDir(t *testing.T, name string, files map[string]string) syncDir {
	t.Helper()
	j.refreshToken(t)
	d := syncDir{j: j, local: t.TempDir(), remote: "/workspace/" + name + "-" + j.label}
	writeJourneyFiles(t, d.local, files)
	res := d.sync(t, j.id)
	if res.problemCode() == "sandbox_unsupported" {
		t.Skipf("this session's node predates workspace sync: %s", tail(string(res.stderr), 300))
	}
	j.report(t, "first sync", res, 0)
	if res = d.sync(t, j.id, "--diff"); res.exit != 0 && strings.Contains(string(res.stderr), "flag provided but not defined") {
		t.Skip("this gregale CLI has no sandbox session sync --diff, run or transfer")
	}
	j.report(t, "--diff of a synced directory", res, 0)
	return d
}

func (d syncDir) sync(t *testing.T, id string, extra ...string) cliResult {
	t.Helper()
	return d.j.tg.run(t, 3*time.Minute, append([]string{"sandbox", "session", "sync", id, d.local, "--to", d.remote, "--json"}, extra...)...)
}

func (d syncDir) remove(t *testing.T, name string) {
	t.Helper()
	if err := os.Remove(filepath.Join(d.local, name)); err != nil {
		t.Fatal(err)
	}
}

// here is a local file's trimmed text, empty when there is none.
func (d syncDir) here(name string) string {
	b, _ := os.ReadFile(filepath.Join(d.local, name))
	return strings.TrimSpace(string(b))
}

// report is the JSON answer of a command that must exit with want.
func (j *sandboxJourney) report(t *testing.T, what string, res cliResult, want int) map[string]any {
	t.Helper()
	if res.exit != want || len(res.stdout) == 0 {
		t.Fatalf("%s: exit %d, want %d with a report: %s", what, res.exit, want, j.tg.redact(tail(string(res.stderr), 500)))
	}
	return object(t, res.stdout)
}

// reportPaths are the sorted paths of a report's list, whose items are paths or
// objects that have one.
func reportPaths(v any, list string) []string {
	items, _ := field(v, list).([]any)
	out := []string{}
	for _, item := range items {
		if p, ok := item.(string); ok {
			out = append(out, p)
		} else {
			out = append(out, str(item, "path"))
		}
	}
	slices.Sort(out)
	return out
}

func wantPaths(t *testing.T, what string, v any, list string, want ...string) {
	t.Helper()
	if got := reportPaths(v, list); !slices.Equal(got, want) {
		t.Errorf("%s: %s = %v, want %v", what, list, got, want)
	}
}

// workspaceSyncRun drives `sync -- <program>` (ADR-20261218140941
// amendment 14), an agent's edit-and-test loop in one call:
//   - the program sees the local edit, its exit code is the command's, and
//     the file it wrote arrives here although it failed;
//   - a program past --timeout is stopped with exit 124, and what it wrote
//     until then arrives;
//   - when the first sync stops on a conflict nothing runs.
func (j *sandboxJourney) workspaceSyncRun(t *testing.T) {
	d := j.newSyncDir(t, "run", map[string]string{"in.txt": "one\n"})

	writeJourneyFiles(t, d.local, map[string]string{"in.txt": "edited\n"})
	got := j.report(t, "sync and run", d.sync(t, j.id, "--", "sh", "-c", "cat in.txt; echo warned >&2; echo built > out.txt; exit 3"), 3)
	if num(got, "command.exit_code") != 3 || strings.TrimSpace(str(got, "command.stdout")) != "edited" || strings.TrimSpace(str(got, "command.stderr")) != "warned" {
		t.Errorf("the program's outcome = %v, want exit 3, stdout edited, stderr warned", field(got, "command"))
	}
	wantPaths(t, "sync and run", got, "changed", "out.txt")
	if field(got, "after.applied") != true || d.here("out.txt") != "built" {
		t.Errorf("out.txt = %q here, want what the program wrote (after %v)", d.here("out.txt"), field(got, "after"))
	}

	got = j.report(t, "a program past its time limit", d.sync(t, j.id, "--timeout", "5s", "--", "sh", "-c", "echo partial > part.txt; sleep 120"), 124)
	if field(got, "command.timed_out") != true || d.here("part.txt") != "partial" {
		t.Errorf("after the time limit: command %v, part.txt %q here", field(got, "command"), d.here("part.txt"))
	}

	writeJourneyFiles(t, d.local, map[string]string{"in.txt": "local\n"})
	j.mustRunIn(t, j.id, j.token, "echo sandbox > "+d.remote+"/in.txt")
	res := d.sync(t, j.id, "--", "touch", "ran.txt")
	if res.exit == 0 || res.problemCode() != "sandbox_sync_conflict" {
		t.Fatalf("a run whose first sync conflicts: exit %d, code %q: %s", res.exit, res.problemCode(), j.tg.redact(tail(string(res.stderr), 500)))
	}
	if out := j.mustRunIn(t, j.id, j.token, "test -e "+d.remote+"/ran.txt && echo ran || echo not-run"); out != "not-run" {
		t.Error("the program ran on a tree the sync had refused")
	}
}

// workspaceSyncReview drives `sync --diff` and `sync --only`
// (ADR-20261218140941 amendment 15), a person checking an agent's work:
//   - --diff shows the sandbox's changes and makes none;
//   - --only with the reviewed version refuses a file changed since;
//   - reviewed again, only that file is taken, and the rest waits for the
//     next whole sync.
func (j *sandboxJourney) workspaceSyncReview(t *testing.T) {
	d := j.newSyncDir(t, "review", map[string]string{"app.txt": "one\ntwo\n", "src/lib.txt": "lib\n"})
	j.mustRunIn(t, j.id, j.token, "cd "+d.remote+" && echo agent-line >> app.txt && echo lib2 > src/lib.txt")

	review := func() string { // app.txt's version
		t.Helper()
		got := j.report(t, "sync --diff", d.sync(t, j.id, "--diff"), 0)
		wantPaths(t, "sync --diff", got, "changes", "app.txt", "src/lib.txt")
		changes, _ := field(got, "changes").([]any)
		for _, c := range changes {
			if str(c, "path") == "app.txt" {
				if !strings.Contains(str(c, "diff"), "+agent-line") {
					t.Errorf("app.txt's diff does not show the added line: %q", str(c, "diff"))
				}
				return str(c, "version")
			}
		}
		return ""
	}
	reviewed := review()
	if d.here("app.txt") != "one\ntwo" || d.here("src/lib.txt") != "lib" {
		t.Fatalf("--diff changed the files here: app.txt %q, src/lib.txt %q", d.here("app.txt"), d.here("src/lib.txt"))
	}
	if reviewed == "" {
		t.Fatal("the review names no version of app.txt")
	}

	j.mustRunIn(t, j.id, j.token, "echo unseen >> "+d.remote+"/app.txt")
	if res := d.sync(t, j.id, "--only", reviewed+"=app.txt"); res.exit == 0 || !strings.Contains(string(res.stderr), "reviewed version") {
		t.Errorf("taking a version that is gone: exit %d: %s", res.exit, j.tg.redact(tail(string(res.stderr), 500)))
	}
	if d.here("app.txt") != "one\ntwo" {
		t.Fatalf("an unreviewed edit arrived: app.txt %q", d.here("app.txt"))
	}

	got := j.report(t, "sync --only", d.sync(t, j.id, "--only", review()+"=app.txt"), 0)
	wantPaths(t, "sync --only", got, "left_out", "src/lib.txt")
	if d.here("app.txt") != "one\ntwo\nagent-line\nunseen" || d.here("src/lib.txt") != "lib" {
		t.Errorf("after --only: app.txt %q, src/lib.txt %q", d.here("app.txt"), d.here("src/lib.txt"))
	}
	j.report(t, "whole sync", d.sync(t, j.id), 0)
	if d.here("src/lib.txt") != "lib2" {
		t.Errorf("the left-out file did not arrive with the next sync: %q", d.here("src/lib.txt"))
	}
}

// workspaceForkTransfer tries an idea in a fork and keeps it
// (ADR-20261218140941 amendments 13 and 16):
//   - a fork's first sync starts from its source's last one: the fork's edit
//     comes here and the local edit goes there, with no conflict;
//   - `compare` lists the fork's changes and how a program ends in it;
//   - `transfer --dry-run` lists the fork's changes and makes none, then
//     `transfer` brings them into the source, whose own edit stays;
//   - a text file edited in both on different lines is merged;
//   - any other file changed in both stops the transfer until a side is picked, and
//     the Gregale MCP tool, on a remote connection, picks one;
//   - an edit in a large file sends only its parts, and an empty directory
//     comes along.
func (j *sandboxJourney) workspaceForkTransfer(t *testing.T) {
	d := j.newSyncDir(t, "fork", map[string]string{"a.txt": "a\n", "b.txt": "b\n", "c.txt": "c\n", "m.txt": "1\n2\n3\n4\n5\n6\n7\n"})
	// The record's time is compared with the fork's, which counts whole
	// seconds.
	time.Sleep(2 * time.Second)
	fork, token := j.forkWithCLI(t)

	j.mustRunIn(t, fork, token, "echo a-fork > "+d.remote+"/a.txt")
	writeJourneyFiles(t, d.local, map[string]string{"b.txt": "b-local\n"})
	got := j.report(t, "a fork's first sync", d.sync(t, fork), 0)
	if str(got, "inherited_from") != j.id || num(got, "pulled.written") != 1 || num(got, "pushed.written") != 1 || d.here("a.txt") != "a-fork" {
		t.Errorf("a fork's first sync = %v (a.txt %q here), want a.txt down and b.txt up, inherited from %s", got, d.here("a.txt"), j.id)
	}

	j.mustRunIn(t, j.id, j.token, "echo c-source > "+d.remote+"/c.txt")
	source := func() string {
		t.Helper()
		return j.mustRunIn(t, j.id, j.token, "cd "+d.remote+" && cat a.txt b.txt c.txt")
	}
	transfer := func(extra ...string) cliResult {
		t.Helper()
		return j.tg.run(t, 3*time.Minute, append([]string{"sandbox", "session", "transfer", fork, j.id, "--from-dir", d.remote, "--json"}, extra...)...)
	}
	// The forks are found, and a program that fails in one is an answer.
	got = j.report(t, "compare", j.tg.run(t, 3*time.Minute, "sandbox", "session", "compare", j.id, "--dir", d.remote, "--json", "--", "grep", "-q", "source", "a.txt"), 0)
	compared := map[string]any{}
	forks, _ := field(got, "forks").([]any)
	for _, f := range forks {
		if f, ok := f.(map[string]any); ok && str(f, "sandbox_id") == fork {
			compared = f
		}
	}
	wantPaths(t, "compare", compared, "changes", "a.txt", "b.txt")
	if num(compared, "command.exit_code") != 1 {
		t.Errorf("compare ran the program with %v, want exit code 1", field(compared, "command"))
	}
	got = j.report(t, "transfer --dry-run", transfer("--dry-run"), 0)
	wantPaths(t, "transfer --dry-run", got, "changes", "a.txt", "b.txt")
	if field(got, "first") == true {
		t.Error("the fork and its source have no common starting point on record")
	}
	if s := source(); s != "a\nb\nc-source" {
		t.Fatalf("the dry run changed the source: %q", s)
	}
	got = j.report(t, "transfer", transfer(), 0)
	wantPaths(t, "transfer", got, "kept", "c.txt")
	if s := source(); field(got, "applied") != true || num(got, "written") != 2 || s != "a-fork\nb-local\nc-source" {
		t.Errorf("the source holds %q after the transfer: %v", s, got)
	}

	// Edits on different lines merge, from the text the fork started with.
	j.mustRunIn(t, fork, token, "sed -i 1s/1/fork/ "+d.remote+"/m.txt")
	j.mustRunIn(t, j.id, j.token, "sed -i 7s/7/source/ "+d.remote+"/m.txt")
	got = j.report(t, "a merging transfer", transfer(), 0)
	wantPaths(t, "a merging transfer", got, "merged", "m.txt")
	if m := j.mustRunIn(t, j.id, j.token, "cat "+d.remote+"/m.txt"); m != "fork\n2\n3\n4\n5\n6\nsource" {
		t.Errorf("the merged file holds %q", m)
	}

	j.mustRunIn(t, fork, token, "echo a-fork2 > "+d.remote+"/a.txt")
	j.mustRunIn(t, j.id, j.token, "echo a-source2 > "+d.remote+"/a.txt")
	got = j.report(t, "a conflicting transfer", transfer(), 1)
	wantPaths(t, "a conflicting transfer", got, "conflicts", "a.txt")
	if s := source(); field(got, "applied") == true || s != "a-source2\nb-local\nc-source" {
		t.Errorf("a transfer that stopped left the source with %q: %v", s, got)
	}
	got = j.transferOverMCP(t, map[string]any{"from_sandbox_id": fork, "to_sandbox_id": j.id, "from_dir": d.remote, "on_conflict": "from"})
	if s := source(); field(got, "applied") != true || s != "a-fork2\nb-local\nc-source" {
		t.Errorf("the source holds %q after the MCP transfer: %v", s, got)
	}

	// Of a large file only the changed parts are sent, and an empty directory
	// is brought.
	j.mustRunIn(t, fork, token, "cd "+d.remote+" && head -c 4194304 /dev/urandom > big.bin && mkdir -p empty")
	j.report(t, "a transfer of a large file", transfer(), 0)
	j.mustRunIn(t, fork, token, "cd "+d.remote+" && printf edited | dd of=big.bin bs=1 seek=2000000 conv=notrunc 2>/dev/null")
	got = j.report(t, "a transfer of an edit in a large file", transfer(), 0)
	if num(got, "chunks.reused") == 0 || num(got, "chunks.transferred") == 0 {
		t.Errorf("an edit in a large file was sent as %v, want few of its chunks", field(got, "chunks"))
	}
	sum := "cd " + d.remote + " && sha256sum big.bin && test -d empty"
	if a, b := j.mustRunIn(t, fork, token, sum), j.mustRunIn(t, j.id, j.token, sum); a != b {
		t.Errorf("the large file differs after the transfer: %q and %q", a, b)
	}
}

// forkWithCLI forks the main session with `gregale sandbox session fork`,
// which records the starting point a transfer uses, and waits for the fork.
func (j *sandboxJourney) forkWithCLI(t *testing.T) (id, token string) {
	t.Helper()
	res := j.tg.run(t, 2*time.Minute, "sandbox", "session", "fork", j.id, "--json")
	if res.exit != 0 {
		if res.problemCode() == "agent_limit" && strings.Contains(string(res.stderr), "SandboxForkMax") && problemLimit(res.stderr) == 0 {
			t.Skipf("this account's plan has no forks: %s", tail(string(res.stderr), 300))
		}
		t.Fatalf("fork: exit %d: %s", res.exit, j.tg.redact(tail(string(res.stderr), 500)))
	}
	id = str(object(t, res.stdout), "id")
	if id == "" {
		t.Fatalf("fork answered no id: %s", j.tg.redact(tail(string(res.stdout), 300)))
	}
	t.Cleanup(func() { j.tg.apiCall(http.MethodDelete, "/v1/sandboxes/"+id, nil, j.key) })
	return id, j.waitReady(t, id)
}

// transferOverMCP calls gregale_transfer_sandbox_files on the hosted MCP
// server, which takes agent keys only.
func (j *sandboxJourney) transferOverMCP(t *testing.T, args map[string]any) map[string]any {
	t.Helper()
	ctx, cancel := context.WithTimeout(t.Context(), 3*time.Minute)
	defer cancel()
	key := j.tg.scopedKey(t, "sandbox-transfer", "agent", "apps:read", "sandboxes:write")
	session, err := mcp.NewClient(&mcp.Implementation{Name: "sandbox-transfer-journey", Version: "1"}, nil).Connect(ctx,
		&mcp.StreamableClientTransport{Endpoint: j.tg.api + "/mcp", DisableStandaloneSSE: true,
			HTTPClient: &http.Client{Transport: journeyAgentBearer{token: key, toolsets: "sandbox"}}}, nil)
	if err != nil {
		t.Fatalf("MCP connect: %v", err)
	}
	defer func() { _ = session.Close() }()
	result, err := session.CallTool(ctx, &mcp.CallToolParams{Name: "gregale_transfer_sandbox_files", Arguments: args})
	if err != nil {
		t.Fatalf("gregale_transfer_sandbox_files: %v", err)
	}
	if result.IsError {
		raw, _ := json.Marshal(result.Content)
		t.Fatalf("gregale_transfer_sandbox_files failed: %s", j.tg.redact(tail(string(raw), 500)))
	}
	raw, err := json.Marshal(result.StructuredContent)
	if err != nil {
		t.Fatal(err)
	}
	return object(t, raw)
}
