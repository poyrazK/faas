//go:build metal

// adr: 20261224211500 — a run can be rewound: what guest-init kept before any
// of its model calls is enough for a new VM to go on from there.
package fcvm

import (
	"bytes"
	_ "embed"
	"fmt"
	"io"
	"log/slog"
	"net"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/onebox-faas/faas/pkg/agentpresets"
	"github.com/onebox-faas/faas/pkg/agentrunproto"
	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/storage"
	"github.com/onebox-faas/faas/pkg/wire"
)

//go:embed testdata/agent_step_stub.py
var agentStepStub []byte

// rewindSteps is how many files each harness writes, one per model call.
const rewindSteps = 8

// rewindRunner runs harnesses whose relay ends at a stand-in model server on
// the host, where outboundd would be.
type rewindRunner struct {
	workspaceRunner
	stub string // path of the server's script
	port int    // the current server's
}

// TestMetalAgentRunRewind has each preset harness take rewindSteps steps with
// checkpoints on. New VMs then go on from several of its model calls with a
// new prompt. Each must find the files and the conversation as they were at
// that call, and nothing of what the first run did after it.
// FAAS_TEST_REWIND_ALL=1 goes back to every call.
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
	vmm := newMetalVMM(t, 120*time.Second).WithStorage(store)
	r := &rewindRunner{stub: filepath.Join(t.TempDir(), "model.py"), workspaceRunner: workspaceRunner{base: base, layer: agentRunLayer(t),
		m: NewManager(wire.ExecRunner{}, vmm, Paths{Kernel: kernel}, os.Getenv("FAAS_TEST_FC_VERSION"), slog.Default(), nil)}}
	if err := os.WriteFile(r.stub, agentStepStub, 0o600); err != nil {
		t.Fatal(err)
	}
	if err := vmm.RegisterGuestVsockStreamHandler(VsockOutboundRelayHostPort, r.relay); err != nil {
		t.Fatal(err)
	}
	t.Run("cost", func(t *testing.T) { rewindCost(t, r) })
	t.Run("limit", func(t *testing.T) { rewindLimit(t, r) })
	for _, name := range agentpresets.Names() {
		t.Run(name, func(t *testing.T) { presetRewinds(t, r, name) })
	}
}

func (r *rewindRunner) relay(_ string, guest net.Conn) (string, error) {
	host, err := net.Dial("tcp", net.JoinHostPort("127.0.0.1", strconv.Itoa(r.port)))
	if err != nil {
		return "", err
	}
	defer func() { _ = host.Close() }()
	go func() {
		_, _ = io.Copy(host, guest)
		_ = host.(*net.TCPConn).CloseWrite()
	}()
	_, err = io.Copy(guest, host)
	return "", err
}

// serve starts a model server and returns what reads its log.
func (r *rewindRunner) serve(t *testing.T) (requests func() []string) {
	t.Helper()
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	r.port = ln.Addr().(*net.TCPAddr).Port
	_ = ln.Close()
	log := filepath.Join(t.TempDir(), "requests")
	cmd := exec.Command("python3", "-I", r.stub, strconv.Itoa(r.port), log, strconv.Itoa(rewindSteps))
	cmd.Stderr = os.Stderr
	if err := cmd.Start(); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = cmd.Process.Kill(); _ = cmd.Wait() })
	for i := 0; ; i++ {
		conn, err := net.Dial("tcp", net.JoinHostPort("127.0.0.1", strconv.Itoa(r.port)))
		if err == nil {
			_ = conn.Close()
			break
		}
		if i == 100 {
			t.Fatal(err)
		}
		time.Sleep(50 * time.Millisecond)
	}
	return func() []string {
		raw, err := os.ReadFile(log)
		if err != nil {
			t.Fatal(err)
		}
		return strings.Split(strings.TrimSpace(string(raw)), "\n")
	}
}

// askForCheckpoints adds Pro's checkpoints to req.
func askForCheckpoints(req *agentrunproto.Request, sessionResultKey string) {
	req.Checkpoints = &agentrunproto.Checkpoints{SessionResultKey: sessionResultKey, MaxBytes: agentrunproto.InputDriveBytes - agentrunproto.InputHeaderBytes, MaxSteps: api.AgentRunCheckpointsMax}
}

// at is the run as it was at a step: every checkpoint up to it, in order.
func (k kept) at(t *testing.T, step int) (_ kept, layers int) {
	t.Helper()
	i := slices.IndexFunc(k.steps, func(c checkpoint) bool { return c.Step == step })
	if i < 0 {
		t.Fatalf("the run left no checkpoint %d", step)
	}
	var archive []byte
	for _, c := range k.steps[:i+1] {
		archive = append(archive, c.archive...)
	}
	return kept{archive: archive}, i + 1
}

func presetRewinds(t *testing.T, r *rewindRunner, name string) {
	preset, _ := agentpresets.Lookup(name)
	run := func(t *testing.T, id string, command []string, prompt string, from *kept, layers int) (kept, []string) {
		requests := r.serve(t)
		args, env := presetCommand(preset, command, prompt, agentrunproto.OutboundRelayEndpoint+"/i/stub")
		req := workspaceRequest(180, preset.SessionPaths, append([]string{"sh", "-c", `"$@" </dev/null; rc=$?; ls -v /work; exit $rc`, "sh"}, args...)...)
		req.Env = env
		askForCheckpoints(&req, preset.SessionResultKey)
		input := ""
		if from != nil {
			input = from.continueFrom(t, &req)
			req.Restore.Layers = layers
		}
		out := r.run(t, id, req, input, nil, nil)
		out.requireKept(t, agentrunproto.StatusSucceeded)
		if out.CheckpointsStopped != "" {
			t.Fatalf("checkpoints stopped: %s", out.CheckpointsStopped)
		}
		return out, slices.DeleteFunc(requests(), func(l string) bool { return !strings.HasPrefix(l, "REQUEST ") })
	}
	first, requests := run(t, "agent-rw-"+name, preset.Run, "FIRSTWORD", nil, 0)
	if want := conversations("FIRSTWORD", 0, rewindSteps); !slices.Equal(requests, want) {
		t.Fatalf("requests %q, want %q\nstdout %s\nstderr %s", requests, want, first.Stdout, first.Stderr)
	}
	requireSteps(t, first, rewindSteps)
	// A harness may make calls of its own beside its steps, such as one for a
	// title, so the call that carried n results is found from the end.
	calls := first.steps[len(first.steps)-1].Step
	sizes := make([]string, len(first.steps))
	for i, c := range first.steps {
		sizes[i] = fmt.Sprintf("%d:%d", c.Step, len(c.archive))
	}
	t.Logf("%s: %d calls, %s, step:bytes %s", name, calls, first.took, strings.Join(sizes, " "))

	results := []int{1, rewindSteps / 2, rewindSteps - 1}
	if os.Getenv("FAAS_TEST_REWIND_ALL") == "1" {
		results = results[:0]
		for n := 1; n < rewindSteps; n++ {
			results = append(results, n)
		}
	}
	for _, n := range results {
		t.Run(fmt.Sprintf("after %d results", n), func(t *testing.T) {
			at, layers := first.at(t, calls-rewindSteps+n)
			next, requests := run(t, fmt.Sprintf("agent-rw-%s-%d", name, n), preset.Continue, "SECONDWORD", &at, layers)
			if want := conversations("FIRSTWORD,SECONDWORD", n, n); !slices.Equal(requests, want) {
				t.Fatalf("requests %q, want %q\nstdout %s\nstderr %s", requests, want, next.Stdout, next.Stderr)
			}
			requireSteps(t, next, n)
			t.Logf("%s: from %d KiB in %d archives, %s", name, len(at.archive)>>10, layers, next.took)
		})
	}
}

// conversations is the server's log of one request for each count of tool
// results between from and to.
func conversations(marks string, from, to int) (lines []string) {
	for n := from; n <= to; n++ {
		line := "REQUEST " + marks
		for i := 1; i <= n; i++ {
			line += fmt.Sprintf(",call%d", i)
		}
		lines = append(lines, line)
	}
	return lines
}

// requireSteps fails unless /work held exactly the files of steps 1 to n.
func requireSteps(t *testing.T, k kept, n int) {
	t.Helper()
	var got []string
	for _, line := range strings.Fields(string(k.Stdout)) {
		if strings.HasPrefix(line, "step") {
			got = append(got, line)
		}
	}
	var want []string
	for i := 1; i <= n; i++ {
		want = append(want, fmt.Sprintf("step%d", i))
	}
	if !slices.Equal(got, want) {
		t.Fatalf("files %q, want %q\nstdout %s\nstderr %s", got, want, k.Stdout, k.Stderr)
	}
}

// rewindCost times model calls from inside the VM, with and without
// checkpoints, on a tree of 20,000 files of which each step changes ten.
func rewindCost(t *testing.T, r *rewindRunner) {
	const script = `import http.client, os, time
root = "/work/node_modules"
for d in range(200):
    os.makedirs(f"{root}/p{d}")
    for f in range(100):
        open(f"{root}/p{d}/{f}.js", "w").write("module.exports = %d\n" % f * 40)
def call():
    c = http.client.HTTPConnection("127.0.0.1", 2774)
    begun = time.monotonic()
    c.request("POST", "/i/stub/v1/messages", "{}", {"Content-Type": "application/json"})
    c.getresponse().read()
    return time.monotonic() - begun
first, times = call(), []
for step in range(20):
    for f in range(10):
        open(f"{root}/p{step}/{f}.js", "a").write("// edit\n")
    times.append(call())
times.sort()
print(f"first call {first * 1000:.1f} ms, then median {times[10] * 1000:.1f} ms, worst {times[-1] * 1000:.1f} ms")
`
	for _, on := range []bool{false, true} {
		r.serve(t)
		req := workspaceRequest(120, []string{".session"}, "python3", "-c", script)
		if on {
			askForCheckpoints(&req, "")
		}
		got := r.run(t, fmt.Sprintf("agent-rw-cost-%t", on), req, "", nil, nil)
		if got.Status != agentrunproto.StatusSucceeded || got.CheckpointsStopped != "" || (on && len(got.steps) != 22) {
			t.Fatalf("checkpoints %t: %d taken, %+v", on, len(got.steps), got.Result)
		}
		t.Logf("checkpoints %t: %s", on, bytes.TrimSpace(got.Stdout))
	}
}

// rewindLimit checks that a run past its checkpoints' cap goes on, says so,
// and can still go back to the steps it kept.
func rewindLimit(t *testing.T, r *rewindRunner) {
	r.serve(t)
	call := `node -e 'fetch("` + agentrunproto.OutboundRelayEndpoint + `/i/stub/v1/messages",{method:"POST",body:"{}"}).then(()=>0)'; `
	req := workspaceRequest(120, []string{".session"}, "sh", "-ec",
		`echo 1 > /work/n; `+call+`echo 2 > /work/n; head -c 3000000 /dev/urandom > /work/big; `+call+`echo 3 > /work/n; `+call+`echo end`)
	askForCheckpoints(&req, "")
	req.Checkpoints.MaxBytes = 1 << 20
	first := r.run(t, "agent-rw-limit", req, "", nil, nil)
	first.requireKept(t, agentrunproto.StatusSucceeded)
	if first.CheckpointsStopped != agentrunproto.CheckpointsTooLarge || len(first.steps) != 2 {
		t.Fatalf("%d checkpoints, stopped %q\nstderr %s", len(first.steps), first.CheckpointsStopped, first.Stderr)
	}
	at, layers := first.at(t, 1)
	req = workspaceRequest(60, nil, "sh", "-ec", "cat /work/n; ls /work")
	input := at.continueFrom(t, &req)
	req.Restore.Layers = layers
	if next := r.run(t, "agent-rw-limit-next", req, input, nil, nil); string(next.Stdout) != "1\nn\noutput\n" {
		t.Fatalf("restored %q, %+v", next.Stdout, next.Result)
	}

	// An archive count the drive does not hold starts nothing.
	input = at.continueFrom(t, &req)
	req.Restore.Layers = layers + 1
	if wrong := r.run(t, "agent-rw-limit-wrong", req, input, nil, nil); wrong.FailureCode != agentrunproto.FailureWorkspace {
		t.Fatalf("a missing archive: %+v", wrong.Result)
	}
}
