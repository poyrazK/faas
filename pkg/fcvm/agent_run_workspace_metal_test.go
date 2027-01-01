//go:build metal

// adr: 20261223080000 — a run's workspace survives its VM: it is saved however
// the run ended, a follow-up run in a new VM finds the same files, and each
// preset harness resumes its own conversation from them.
package fcvm

import (
	"bytes"
	"context"
	"crypto/sha256"
	_ "embed"
	"encoding/hex"
	"encoding/json"
	"errors"
	"log/slog"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/onebox-faas/faas/pkg/agentpresets"
	"github.com/onebox-faas/faas/pkg/agentrunproto"
	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/storage"
	"github.com/onebox-faas/faas/pkg/wire"
)

//go:embed testdata/agent_model_stub.py
var agentModelStub []byte

// workspaceRunner runs agent runs that keep and continue workspaces.
type workspaceRunner struct {
	m           *Manager
	base, layer string
	setup       string // the runs' setup image; empty: none
}

// kept is one run's result and the archive it left.
type kept struct {
	agentrunproto.Result
	archive []byte
	took    time.Duration
	steps   []checkpoint
}

// checkpoint is one checkpoint a run sent.
type checkpoint struct {
	agentrunproto.Checkpoint
	archive []byte
}

func (r workspaceRunner) wake(id, input string, snap *Snapshot) AgentRunWakeRequest {
	return AgentRunWakeRequest{Instance: id, AccountID: "acct-agent-workspace", Plan: api.PlanPro, BaseKey: r.base, LayerKey: r.layer,
		VcpuCount: 1, MemSizeMiB: 1024, CPUMillicores: 1000, InputKey: input, SetupKey: r.setup, Snapshot: snap}
}

// run boots one VM, from snap when set, and checks what it left behind.
func (r workspaceRunner) run(t *testing.T, id string, req agentrunproto.Request, input string, snap *Snapshot, cancel <-chan struct{}) kept {
	t.Helper()
	ctx := context.Background()
	inst, err := r.m.WakeAgentRun(ctx, r.wake(id, input, snap))
	if err != nil {
		t.Fatalf("wake %s: %v", id, err)
	}
	t.Cleanup(func() { _ = r.m.Destroy(context.Background(), id) })
	if want := map[bool]WakeMethod{true: WakeRestore, false: WakeColdBoot}[snap != nil]; inst.Method != want {
		t.Fatalf("%s woke by %s, want %s: %q (%s)", id, inst.Method, want, inst.RestoreError, inst.RestoreFallbackReason)
	}
	var archive bytes.Buffer
	var steps []checkpoint
	begun := time.Now()
	result, _, err := r.m.RunAgent(ctx, id, req, func(_ context.Context, stream string, chunk []byte) error {
		switch stream {
		case agentrunproto.StreamWorkspace:
			_, _ = archive.Write(chunk)
		case agentrunproto.StreamCheckpoint:
			var cp checkpoint
			steps = append(steps, cp)
			return json.Unmarshal(chunk, &steps[len(steps)-1].Checkpoint)
		case agentrunproto.StreamCheckpointData:
			last := &steps[len(steps)-1]
			last.archive = append(last.archive, chunk...)
		}
		return nil
	}, cancel)
	if err != nil {
		t.Fatalf("run %s: %v", id, err)
	}
	out := kept{Result: result, archive: archive.Bytes(), took: time.Since(begun), steps: steps}
	if live := r.m.LiveCount(); live != 0 {
		t.Fatalf("run %s left %d live VMs", id, live)
	}
	if w := result.Workspace; w != nil && w.Reason == "" {
		if sum := sha256.Sum256(out.archive); hex.EncodeToString(sum[:]) != w.SHA256 || int64(len(out.archive)) != w.Bytes {
			t.Fatalf("%s: the %d bytes received do not match the guest's report %+v", id, len(out.archive), *w)
		}
	}
	for _, cp := range steps {
		if sum := sha256.Sum256(cp.archive); hex.EncodeToString(sum[:]) != cp.SHA256 {
			t.Fatalf("%s: checkpoint %d does not match its digest", id, cp.Step)
		}
	}
	return out
}

// requireKept fails unless the run ended with status and left a workspace.
func (k kept) requireKept(t *testing.T, status agentrunproto.Status) {
	t.Helper()
	if k.Status != status || k.Workspace == nil || k.Workspace.Reason != "" {
		t.Fatalf("status %s (want %s) exit %d failure %q workspace %+v\nstdout %s\nstderr %s",
			k.Status, status, k.ExitCode, k.FailureCode, k.Workspace, k.Stdout, k.Stderr)
	}
}

// continueFrom puts k's archive on an input drive, as agentd does, and makes
// req restore it.
func (k kept) continueFrom(t *testing.T, req *agentrunproto.Request) string {
	t.Helper()
	sum := sha256.Sum256(k.archive)
	path := filepath.Join(t.TempDir(), "workspace.img")
	f, err := os.Create(path)
	if err != nil {
		t.Fatal(err)
	}
	if err := errors.Join(agentrunproto.WriteInputImage(f, bytes.NewReader(k.archive), int64(len(k.archive)), sum), f.Close()); err != nil {
		t.Fatal(err)
	}
	last := len(api.AgentCheckoutExtractedMaxBytes) - 1
	req.Restore = &agentrunproto.Checkout{SHA256: hex.EncodeToString(sum[:]), Bytes: int64(len(k.archive)),
		MaxExtractedBytes: api.AgentCheckoutExtractedMaxBytes[last], MaxEntries: api.AgentCheckoutEntriesMax}
	return path
}

// workspaceRequest is a run that keeps its workspace within Pro's limits.
func workspaceRequest(timeout int, homePaths []string, command ...string) agentrunproto.Request {
	idx := api.PlanPro.PlanIndex()
	return agentrunproto.Request{Version: agentrunproto.Version, RunID: "run-workspace", Command: command,
		Files:      []agentrunproto.File{{Path: "prompt.txt", Content: []byte("prompt")}},
		TimeoutSec: timeout, MaxLogBytes: 1 << 20, MaxResultBytes: 64 << 10, MaxOutputFiles: 8, MaxOutputBytes: 1 << 20,
		KeepWorkspace: &agentrunproto.KeepWorkspace{MaxBytes: api.AgentRunWorkspaceMaxBytes[idx],
			MaxExtractedBytes: api.AgentCheckoutExtractedMaxBytes[idx], MaxEntries: api.AgentCheckoutEntriesMax, HomePaths: homePaths}}
}

func TestMetalAgentRunWorkspace(t *testing.T) {
	kernel, base := os.Getenv("FAAS_TEST_KERNEL"), os.Getenv("FAAS_TEST_AGENT_RUN_BASE")
	if kernel == "" || base == "" {
		t.Skip("set FAAS_TEST_KERNEL and FAAS_TEST_AGENT_RUN_BASE (an agent-base ext4 with this checkout's guest-init)")
	}
	withCgroupRootAt(t, "/sys/fs/cgroup")
	snapRoot := t.TempDir()
	if err := os.Mkdir(filepath.Join(snapRoot, "snap"), 0o2770); err != nil {
		t.Fatal(err)
	}
	store, err := storage.NewLocalStorageBackend(snapRoot)
	if err != nil {
		t.Fatal(err)
	}
	r := workspaceRunner{base: base, layer: agentRunLayer(t),
		m: NewManager(wire.ExecRunner{}, newMetalVMM(t, 120*time.Second).WithStorage(store), Paths{Kernel: kernel}, os.Getenv("FAAS_TEST_FC_VERSION"), slog.Default(), nil)}

	t.Run("files", func(t *testing.T) { workspaceFiles(t, r) })
	t.Run("kept however the run ends", func(t *testing.T) { workspaceEndings(t, r) })
	t.Run("limits", func(t *testing.T) { workspaceLimits(t, r) })
	for _, name := range agentpresets.Names() {
		t.Run(name+" resumes its conversation", func(t *testing.T) { workspacePresetResumes(t, r, name) })
	}
}

// workspaceFiles edits a checkout in a run that fails, then continues it by
// cold boot, then continues that from a preset snapshot.
func workspaceFiles(t *testing.T, r workspaceRunner) {
	image, checkout := metalInputImage(t)
	req := workspaceRequest(60, []string{".session"}, "sh", "-c", `set -e
cd /input/repo
echo edited > README.md; rm bin/run; mkdir -p 'new dir/empty'; echo tool > 'new dir/tool'; chmod 0750 'new dir/tool'
cd /work
echo notes > notes.txt; touch -d '2024-03-04 05:06:07' notes.txt; ln -s /etc/shadow link; mkfifo pipe
mkdir locked; echo in > locked/f; chmod 0500 locked
echo '{"a":1}' > output/result.json; echo report > output/report.md
mkdir -p "$HOME/.session"; echo talk > "$HOME/.session/log"; echo private > "$HOME/.other"
exit 3`)
	req.Checkout = &checkout
	first := r.run(t, "agent-ws-first", req, image, nil, nil)
	first.requireKept(t, agentrunproto.StatusFailed)
	if first.ExitCode != 3 || !first.Workspace.Session {
		t.Fatalf("exit %d, workspace %+v; want exit 3 with session files", first.ExitCode, *first.Workspace)
	}

	check := `set -e
cd /input/repo
test "$(cat README.md)" = edited; test ! -e bin/run; test -d 'new dir/empty'; test "$(readlink docs/readme)" = ../README.md
test "$(stat -c '%a %u:%g' 'new dir/tool')" = '750 1000:1000'
cd /work
test "$(date -u -r notes.txt +%Y-%m-%dT%H:%M:%S)" = 2024-03-04T05:06:07; test "$(readlink link)" = /etc/shadow; test ! -e pipe
test "$(stat -c %a locked)" = 500; test "$(cat locked/f)" = in
test ! -e output/result.json; test "$(cat output/report.md)" = report
test "$(cat "$HOME/.session/log")" = talk; test ! -e "$HOME/.other"
test "$(find /work /input/repo "$HOME/.session" ! -user 1000 | wc -l)" = 0
`
	req = workspaceRequest(60, []string{".session"}, "sh", "-ec", check+`echo second >> notes.txt; touch -d '2024-03-04 05:06:07' notes.txt; echo ok`)
	second := r.run(t, "agent-ws-second", req, first.continueFrom(t, &req), nil, nil)
	second.requireKept(t, agentrunproto.StatusSucceeded)

	snap, _, err := r.m.CaptureAgentRunSnapshot(context.Background(), AgentRunCapture{Namespace: "agent-workspace-metal", CaptureID: "capture-1",
		Wake: r.wake("agent-ws-capture", "", nil)})
	if err != nil {
		t.Fatalf("capture: %v", err)
	}
	req = workspaceRequest(60, []string{".session"}, "sh", "-ec", check+`test "$(tail -1 notes.txt)" = second; echo ok`)
	third := r.run(t, "agent-ws-third", req, second.continueFrom(t, &req), snap, nil)
	third.requireKept(t, agentrunproto.StatusSucceeded)

	// A drive that is not the workspace the request names starts nothing.
	path := second.continueFrom(t, &req)
	req.Restore.SHA256 = strings.Repeat("0", 64)
	if wrong := r.run(t, "agent-ws-wrong", req, path, nil, nil); wrong.Status != agentrunproto.StatusFailed ||
		wrong.FailureCode != agentrunproto.FailureWorkspace || wrong.Workspace != nil {
		t.Fatalf("a mismatched drive: %+v", wrong.Result)
	}
}

// workspaceEndings stops runs from outside the harness; each still leaves
// what it had written.
func workspaceEndings(t *testing.T, r workspaceRunner) {
	cancel := make(chan struct{})
	for _, tc := range []struct {
		name, script string
		status       agentrunproto.Status
		timeout      int
		cancel       chan struct{}
	}{
		{"timeout", `echo partial > /work/partial; trap '' TERM; sleep 600`, agentrunproto.StatusTimedOut, 3, nil},
		{"cancel", `echo partial > /work/partial; sleep 600`, agentrunproto.StatusCancelled, 300, cancel},
		{"oom", `echo partial > /work/partial; exec node -e 'const a = []; for (;;) a.push(Buffer.alloc(32 << 20, 1))'`, agentrunproto.StatusOutOfMemory, 120, nil},
	} {
		if tc.cancel != nil {
			time.AfterFunc(5*time.Second, func() { close(cancel) })
		}
		req := workspaceRequest(tc.timeout, nil, "sh", "-c", tc.script)
		first := r.run(t, "agent-ws-"+tc.name, req, "", nil, tc.cancel)
		first.requireKept(t, tc.status)
		req = workspaceRequest(60, nil, "cat", "/work/partial")
		next := r.run(t, "agent-ws-"+tc.name+"-next", req, first.continueFrom(t, &req), nil, nil)
		if next.Status != agentrunproto.StatusSucceeded || string(next.Stdout) != "partial\n" {
			t.Fatalf("%s: continued run %+v", tc.name, next.Result)
		}
	}
}

// workspaceLimits checks a workspace at the plan's cap and one with a
// dependency tree's file count come back in time, and that one over the cap
// costs the run only its workspace.
func workspaceLimits(t *testing.T, r workspaceRunner) {
	for _, tc := range []struct{ name, fill, check string }{
		{"large", `head -c 125829120 /dev/urandom > /work/blob; sha256sum /work/blob`, `sha256sum /work/blob`},
		{"many", `python3 -c '
import os
for d in range(200):
    os.makedirs(f"/input/repo/node_modules/p{d}")
    for f in range(100):
        open(f"/input/repo/node_modules/p{d}/{f}.js", "w").write("module.exports = %d\n" % f * 40)
'; find /input/repo -type f | wc -l`, `find /input/repo -type f | wc -l`},
	} {
		req := workspaceRequest(120, nil, "sh", "-ec", tc.fill)
		var image string
		if tc.name == "many" {
			var checkout agentrunproto.Checkout
			image, checkout = metalInputImage(t)
			req.Checkout = &checkout
		}
		first := r.run(t, "agent-ws-"+tc.name, req, image, nil, nil)
		first.requireKept(t, agentrunproto.StatusSucceeded)
		saved := first.took - time.Duration(first.FinishedAtUnixNano-first.StartedAtUnixNano)
		req = workspaceRequest(120, nil, "sh", "-ec", tc.check)
		next := r.run(t, "agent-ws-"+tc.name+"-next", req, first.continueFrom(t, &req), nil, nil)
		next.requireKept(t, agentrunproto.StatusSucceeded)
		if !bytes.Equal(first.Stdout, next.Stdout) {
			t.Fatalf("%s: wrote %s, found %s", tc.name, first.Stdout, next.Stdout)
		}
		t.Logf("%s: %d MiB archive, %s outside the harness to save, %s for the continued run", tc.name, len(first.archive)>>20, saved, next.took)
	}

	req := workspaceRequest(60, nil, "sh", "-ec", `head -c 4194304 /dev/urandom > /work/blob; echo '{"ok":true}' > /work/output/result.json`)
	req.KeepWorkspace.MaxBytes = 1 << 20
	if over := r.run(t, "agent-ws-over", req, "", nil, nil); over.Status != agentrunproto.StatusSucceeded || len(over.Result.Result) == 0 ||
		over.Workspace == nil || over.Workspace.Reason != agentrunproto.WorkspaceTooLarge {
		t.Fatalf("a workspace over the limit: %+v, workspace %+v", over.Result, over.Workspace)
	}
}

// workspacePresetResumes runs a preset's own commands against a stand-in
// model server inside each VM. The continued run's model request must hold
// the first run's prompt and answer, which only its session files carry.
func workspacePresetResumes(t *testing.T, r workspaceRunner, name string) {
	preset, _ := agentpresets.Lookup(name)
	const origin = "http://127.0.0.1:8099"
	const script = `python3 /input/model.py 8099 /tmp/requests & 
i=0; until node -e 'fetch("` + origin + `").then(()=>process.exit(0),()=>process.exit(1))'; do i=$((i+1)); [ $i -lt 50 ] || exit 90; sleep 0.2; done
"$@" </dev/null; rc=$?; cat /tmp/requests; exit $rc`
	request := func(command []string, prompt string) agentrunproto.Request {
		args, env := presetCommand(preset, command, prompt, origin)
		req := workspaceRequest(180, preset.SessionPaths, append([]string{"sh", "-c", script, "sh"}, args...)...)
		req.Files, req.Env = append(req.Files, agentrunproto.File{Path: "model.py", Content: agentModelStub}), env
		return req
	}
	first := r.run(t, "agent-ws-"+name, request(preset.Run, "FIRSTWORD"), "", nil, nil)
	first.requireKept(t, agentrunproto.StatusSucceeded)
	if !first.Workspace.Session {
		t.Fatalf("no session files under %v\nstdout %s\nstderr %s", preset.SessionPaths, first.Stdout, first.Stderr)
	}
	req := request(preset.Continue, "SECONDWORD")
	next := r.run(t, "agent-ws-"+name+"-next", req, first.continueFrom(t, &req), nil, nil)
	next.requireKept(t, agentrunproto.StatusSucceeded)
	if !strings.Contains(string(next.Stdout), "FIRSTWORD,MODELREPLY,SECONDWORD\n") {
		t.Fatalf("no model request held the whole conversation\nstdout %s\nstderr %s", next.Stdout, next.Stderr)
	}
	t.Logf("%s: %d KiB archive; first run %s, continued run %s", name, len(first.archive)>>10, first.took, next.took)
}

// presetCommand is a preset's own command line with prompt, and its
// environment, for a stand-in model server at origin, as agentd wires them.
func presetCommand(preset agentpresets.Preset, command []string, prompt, origin string) (args []string, env map[string]string) {
	args = []string{command[0]}
	if preset.Name == "codex" { // as agentd's wireModels routes it to the relay
		args = append(args, "-c", `model_provider="stub"`, "-c", `model_providers.stub.name="stub"`, "-c", `model_providers.stub.base_url="`+origin+`/v1"`,
			"-c", `model_providers.stub.env_key="OPENAI_API_KEY"`, "-c", `model_providers.stub.wire_api="responses"`, "-c", "model_providers.stub.supports_websockets=false")
	}
	for _, arg := range command[1:] {
		args = append(args, strings.ReplaceAll(arg, agentpresets.PromptPlaceholder, prompt))
	}
	anthropic := origin
	if preset.Name == "opencode" {
		anthropic += "/v1"
	}
	env = map[string]string{"OPENAI_API_KEY": "stub", "ANTHROPIC_API_KEY": "stub", "ANTHROPIC_BASE_URL": anthropic}
	for k, v := range preset.Env {
		env[k] = v
	}
	return args, env
}
