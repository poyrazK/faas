//go:build metal

// adr: 20261224190000 — a run can be rewound: what a harness left at any of
// its model calls is enough for a new VM to go on from there.
package fcvm

import (
	"archive/tar"
	"bytes"
	"compress/gzip"
	_ "embed"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/onebox-faas/faas/pkg/agentpresets"
	"github.com/onebox-faas/faas/pkg/agentrunproto"
	"github.com/onebox-faas/faas/pkg/storage"
	"github.com/onebox-faas/faas/pkg/wire"
)

//go:embed testdata/agent_step_stub.py
var agentStepStub []byte

// rewindCheckpoints is where the stand-in model server leaves checkpoints,
// under the harness's home so the run's workspace archive carries them out.
const rewindCheckpoints = ".checkpoints"

// TestMetalAgentRunRewind lets each preset harness take three steps against a
// stand-in model server that stops it at every model call and copies its files
// and session. New VMs then go on from the second and the third call with a
// new prompt. Each must find the files and the conversation as they were at
// that call, and nothing of what the first run did after it.
func TestMetalAgentRunRewind(t *testing.T) {
	kernel, base := os.Getenv("FAAS_TEST_KERNEL"), os.Getenv("FAAS_TEST_AGENT_RUN_BASE")
	if kernel == "" || base == "" {
		t.Skip("set FAAS_TEST_KERNEL and FAAS_TEST_AGENT_RUN_BASE (an agent-base ext4 with this checkout's guest-init)")
	}
	withCgroupRootAt(t, "/sys/fs/cgroup")
	store, err := storage.NewLocalStorageBackend(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	r := workspaceRunner{base: base, layer: agentRunLayer(t),
		m: NewManager(wire.ExecRunner{}, newMetalVMM(t, 120*time.Second).WithStorage(store), Paths{Kernel: kernel}, os.Getenv("FAAS_TEST_FC_VERSION"), slog.Default(), nil)}
	t.Run("cost", func(t *testing.T) {
		req := workspaceRequest(120, nil, "sh", "-c", checkpointCost)
		req.KeepWorkspace = nil
		got := r.run(t, "agent-rw-cost", req, "", nil, nil)
		if got.Status != agentrunproto.StatusSucceeded {
			t.Fatalf("%+v", got.Result)
		}
		t.Logf("20,000 files: %s", got.Stdout)
	})
	for _, name := range agentpresets.Names() {
		t.Run(name, func(t *testing.T) { presetRewinds(t, r, name) })
	}
}

// checkpointCost times what a checkpoint does while the harness is stopped, on
// a dependency tree of 20,000 files: find what changed since the last one, and
// copy that. Python's walk is an upper bound for guest-init's.
const checkpointCost = `python3 -c '
import os, shutil, time
root = "/work/node_modules"
for d in range(200):
    os.makedirs(f"{root}/p{d}")
    for f in range(100):
        open(f"{root}/p{d}/{f}.js", "w").write("module.exports = %d\n" % f * 40)
def scan():
    seen = {}
    for base, _, files in os.walk("/work"):
        for name in files:
            s = os.lstat(os.path.join(base, name))
            seen[os.path.join(base, name)] = (s.st_ino, s.st_size, s.st_mtime_ns, s.st_ctime_ns)
    return seen
begun = time.monotonic(); shutil.copytree("/work", "/tmp/full"); full = time.monotonic() - begun
before, times = scan(), []
for step in range(20):
    for f in range(10):
        open(f"{root}/p{step}/{f}.js", "a").write("// edit\n")
    begun = time.monotonic()
    after = scan()
    changed = [p for p, s in after.items() if before.get(p) != s]
    os.makedirs(f"/tmp/delta/{step}")
    for i, p in enumerate(changed):
        shutil.copy2(p, f"/tmp/delta/{step}/{i}")
    times.append(time.monotonic() - begun)
    assert len(changed) == 10, changed
    before = after
times.sort()
print(f"full copy {full * 1000:.0f} ms; changes only: median {times[10] * 1000:.0f} ms, worst {times[-1] * 1000:.0f} ms")
'`

func presetRewinds(t *testing.T, r workspaceRunner, name string) {
	preset, _ := agentpresets.Lookup(name)
	args := []string{"work=/work"}
	for _, p := range preset.SessionPaths {
		args = append(args, fmt.Sprintf(`"home/%s=$HOME/%s"`, p, p))
	}
	req := presetRequest(preset, preset.Run, "FIRSTWORD", agentStepStub, `"$HOME/`+rewindCheckpoints+`" `+strings.Join(args, " "), "ls /work")
	req.KeepWorkspace.HomePaths = []string{rewindCheckpoints}
	first := r.run(t, "agent-rw-"+name, req, "", nil, nil)
	first.requireKept(t, agentrunproto.StatusSucceeded)
	requireLines(t, first, "REQUEST FIRSTWORD", "REQUEST FIRSTWORD,call1", "REQUEST FIRSTWORD,call1,call2", "REQUEST FIRSTWORD,call1,call2,call3",
		"step1", "step2", "step3")
	for _, line := range strings.Split(string(first.Stdout), "\n") {
		if strings.HasPrefix(line, "CHECKPOINT") {
			t.Logf("%s: %s", name, line)
		}
	}

	for step, want := range map[int][]string{
		2: {"REQUEST FIRSTWORD,SECONDWORD,call1", "step1"},
		3: {"REQUEST FIRSTWORD,SECONDWORD,call1,call2", "step1", "step2"},
	} {
		at := kept{archive: checkpointArchive(t, first.archive, step)}
		req := presetRequest(preset, preset.Continue, "SECONDWORD", agentStepStub, "", "ls /work")
		next := r.run(t, fmt.Sprintf("agent-rw-%s-%d", name, step), req, at.continueFrom(t, &req), nil, nil)
		next.requireKept(t, agentrunproto.StatusSucceeded)
		requireLines(t, next, want...)
		t.Logf("%s: rewound to call %d from %d KiB in %s", name, step, len(at.archive)>>10, next.took)
	}
}

// requireLines fails unless the run printed exactly want among the lines that
// report a model request or a step's file.
func requireLines(t *testing.T, k kept, want ...string) {
	t.Helper()
	var got []string
	for _, line := range strings.Split(string(k.Stdout), "\n") {
		if strings.HasPrefix(line, "REQUEST") || (strings.HasPrefix(line, "step") && !strings.Contains(line, " ")) {
			got = append(got, line)
		}
	}
	if strings.Join(got, "\n") != strings.Join(want, "\n") {
		t.Fatalf("got %q, want %q\nstdout %s\nstderr %s", got, want, k.Stdout, k.Stderr)
	}
}

// checkpointArchive is the workspace archive of one checkpoint in a run's
// archive.
func checkpointArchive(t *testing.T, archive []byte, step int) []byte {
	t.Helper()
	in, err := gzip.NewReader(bytes.NewReader(archive))
	if err != nil {
		t.Fatal(err)
	}
	var out bytes.Buffer
	gz := gzip.NewWriter(&out)
	tr, tw := tar.NewReader(in), tar.NewWriter(gz)
	prefix := filepath.Join(agentrunproto.WorkspaceHome, rewindCheckpoints, fmt.Sprint(step)) + "/"
	entries := 0
	for {
		hdr, err := tr.Next()
		if errors.Is(err, io.EOF) {
			break
		}
		if err != nil {
			t.Fatal(err)
		}
		name, ok := strings.CutPrefix(hdr.Name, prefix)
		if !ok || !strings.Contains(strings.TrimSuffix(name, "/"), "/") {
			continue // another checkpoint, or a top-level directory
		}
		hdr.Name = name
		if err := tw.WriteHeader(hdr); err != nil {
			t.Fatal(err)
		}
		if _, err := io.Copy(tw, tr); err != nil {
			t.Fatal(err)
		}
		entries++
	}
	if err := errors.Join(tw.Close(), gz.Close()); err != nil {
		t.Fatal(err)
	}
	if entries == 0 {
		t.Fatalf("the run left no checkpoint %d", step)
	}
	return out.Bytes()
}
