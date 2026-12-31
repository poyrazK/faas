//go:build metal

// adr: 171 amendment 16, 20261122132055 §7 — a release restarts vmmd under
// open code runs and a live sandbox session, and neither notices.
package runlifecycle_test

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
	"time"

	"google.golang.org/grpc"
	"google.golang.org/grpc/credentials/insecure"

	vmmdpb "github.com/onebox-faas/faas/api/proto/onebox/faas/vmmd/v1"
	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/e2etest"
	"github.com/onebox-faas/faas/pkg/runtimeconfig"
	"github.com/onebox-faas/faas/pkg/sandboxproto"
	"github.com/onebox-faas/faas/pkg/sched"
	"github.com/onebox-faas/faas/pkg/state"
	agentstore "github.com/onebox-faas/faas/pkg/state/agents"
	"github.com/onebox-faas/faas/pkg/storagekey"
)

const (
	// plannedRestartStop is faas-vmmd.service's TimeoutStopSec.
	plannedRestartStop = 90 * time.Second
	// lookupSource looks a name up every quarter second for input.ms. Each
	// lookup needs the node's DNS server to ask vmmd whose query it is.
	lookupSource = `import dns from 'node:dns/promises';
export default async input => {
  console.log('running-marker');
  const got = {ok: 0, errors: []}, end = Date.now() + input.ms;
  while (Date.now() < end) {
    try { await dns.resolve4('example.com'); got.ok++; } catch (e) { got.errors.push(e.code || e.name); }
    await new Promise(done => setTimeout(done, 250));
  }
  return got;
};`
)

// stageSandboxLayer writes the platform's sandbox session layer into the
// fixture's store and returns its key.
func stageSandboxLayer(t *testing.T, storageRoot string) string {
	t.Helper()
	dir := t.TempDir()
	marker := filepath.Join(dir, "skel", "upper", "etc", "faas", "sandbox.json")
	if err := os.MkdirAll(filepath.Dir(marker), 0o755); err != nil {
		t.Fatal(err)
	}
	// The runner's umask is 077; the guest's user must traverse these.
	for path := filepath.Dir(marker); path != dir; path = filepath.Dir(path) {
		if err := os.Chmod(path, 0o755); err != nil {
			t.Fatal(err)
		}
	}
	if err := os.WriteFile(marker, []byte(`{"kind":"sandbox","version":1}`), 0o644); err != nil {
		t.Fatal(err)
	}
	key := storagekey.SandboxLayerForArch("amd64")
	layer := filepath.Join(storageRoot, key)
	if err := os.MkdirAll(filepath.Dir(layer), 0o755); err != nil {
		t.Fatal(err)
	}
	for _, args := range [][]string{{"truncate", "-s", "512M", layer},
		{"mkfs.ext4", "-q", "-O", "^has_journal", "-d", filepath.Join(dir, "skel"), "-L", "sandbox-layer", "-F", layer}} {
		if out, err := exec.Command(args[0], args[1:]...).CombinedOutput(); err != nil {
			t.Fatalf("%s: %v %s", args[0], err, out)
		}
	}
	return key
}

// restartSession is one sandbox session with a process that writes the time
// every 200 ms.
type restartSession struct {
	f        *runFixture
	id       string
	instance string
	boot     string
	pid      string
}

func (s *restartSession) exec(ctx context.Context, background bool, script string) (string, error) {
	conn, err := grpc.NewClient("unix://"+s.f.h.VMMDSock, grpc.WithTransportCredentials(insecure.NewCredentials()))
	if err != nil {
		return "", err
	}
	defer conn.Close()
	ctx, cancel := context.WithTimeout(ctx, 20*time.Second)
	defer cancel()
	stream, err := vmmdpb.NewVmmdClient(conn).SandboxCall(ctx)
	if err != nil {
		return "", err
	}
	limit := 10 * time.Second
	if background { // It outlives every restart of the test.
		limit = 20 * time.Minute
	}
	request, err := json.Marshal(sandboxproto.Request{Op: "exec", Argv: []string{"sh", "-c", script}, RunAs: sandboxproto.RunAsUser,
		Background: background, TimeoutMillis: limit.Milliseconds(), MaxOutputBytes: 1 << 20})
	if err != nil {
		return "", err
	}
	if err := stream.Send(&vmmdpb.SandboxCallRequest{Message: &vmmdpb.SandboxCallRequest_Start{
		Start: &vmmdpb.SandboxCallStart{Instance: s.instance, SandboxId: s.id, Request: request}}}); err != nil {
		return "", err
	}
	_ = stream.CloseSend()
	var stdout, stderr strings.Builder
	for {
		event, err := stream.Recv()
		if err != nil {
			return "", fmt.Errorf("sandbox call: %w", err)
		}
		frame := event.GetFrame()
		switch frame.GetType() {
		case sandboxproto.FrameStdout:
			stdout.Write(frame.GetBody())
		case sandboxproto.FrameStderr:
			stderr.Write(frame.GetBody())
		case sandboxproto.FrameError:
			return "", fmt.Errorf("sandbox call: %s", frame.GetBody())
		case sandboxproto.FrameResult:
			var result sandboxproto.ExecResult
			if err := json.Unmarshal(frame.GetBody(), &result); err != nil {
				return "", err
			}
			if result.ExitCode != 0 {
				return "", fmt.Errorf("exit %d: %s", result.ExitCode, stderr.String())
			}
			return strings.TrimSpace(stdout.String()), nil
		}
	}
}

// openSession starts a session and its process.
func openSession(t *testing.T, f *runFixture) *restartSession {
	t.Helper()
	created, err := f.client.CreateSandbox(t.Context(), api.CreateSandboxRequest{Preset: api.AgentPresetClaudeCode,
		Network: &api.SandboxNetwork{Mode: api.SandboxNetworkWeb}, IdleTimeoutS: 600, LifetimeS: 1800})
	if err != nil {
		t.Fatalf("open a session: %v", err)
	}
	s := &restartSession{f: f, id: created.ID}
	s.instance = s.waitReady(t).InstanceID
	if s.boot, err = s.exec(t.Context(), false, "cat /proc/sys/kernel/random/boot_id"); err != nil {
		t.Fatal(err)
	}
	if _, err = s.exec(t.Context(), true, `echo $$ >/tmp/pid; while :; do date +%s%N >>/tmp/ticks; sleep 0.2; done`); err != nil {
		t.Fatal(err)
	}
	for deadline := time.Now().Add(10 * time.Second); ; time.Sleep(200 * time.Millisecond) {
		if s.pid, err = s.exec(t.Context(), false, "test -s /tmp/ticks && cat /tmp/pid"); err == nil {
			return s
		}
		if time.Now().After(deadline) {
			t.Fatalf("the session's process did not start: %v", err)
		}
	}
}

func (s *restartSession) waitReady(t *testing.T) agentstore.Sandbox {
	t.Helper()
	store := agentstore.New(s.f.h.Pool)
	for deadline := time.Now().Add(2 * time.Minute); ; time.Sleep(200 * time.Millisecond) {
		row, err := store.Sandbox(t.Context(), s.f.accountID, s.id)
		if err != nil {
			t.Fatal(err)
		}
		if row.State == agentstore.SandboxReady && row.InstanceID != "" {
			return row
		}
		if time.Now().After(deadline) || row.ClosedAt != nil {
			t.Fatalf("session %s is %s, outcome %s %s", s.id, row.State, row.OutcomeCode, row.OutcomeMessage)
		}
	}
}

// requireSame checks that the session kept its VM, its boot and its process,
// and that the process still runs.
func (s *restartSession) requireSame(t *testing.T) {
	t.Helper()
	back := time.Now()
	var got string
	for deadline := time.Now().Add(30 * time.Second); ; time.Sleep(200 * time.Millisecond) {
		var err error
		if got, err = s.exec(t.Context(), false, "cat /proc/sys/kernel/random/boot_id && kill -0 $(cat /tmp/pid) && cat /tmp/pid"); err == nil {
			break
		}
		if time.Now().After(deadline) {
			t.Fatalf("the session does not answer after the restart: %v", err)
		}
	}
	answered := time.Since(back)
	if want := s.boot + "\n" + s.pid; got != want {
		t.Fatalf("boot and process = %q, want %q", got, want)
	}
	if row := s.waitReady(t); row.InstanceID != s.instance {
		t.Fatalf("the session moved from VM %s to %s", s.instance, row.InstanceID)
	}
	// An idle session is paused in place about two seconds after its last call
	// (ADR-1151), restart or not, so the process may have stood still; it must
	// go on now.
	for deadline := time.Now().Add(10 * time.Second); ; time.Sleep(200 * time.Millisecond) {
		tick, err := s.exec(t.Context(), false, "tail -n 1 /tmp/ticks")
		if err != nil {
			t.Fatal(err)
		}
		at, err := strconv.ParseInt(tick, 10, 64)
		if err != nil {
			t.Fatal(err)
		}
		if time.Unix(0, at).After(back) {
			break
		}
		if time.Now().After(deadline) {
			t.Fatalf("the session's process has not run since %s before the restart ended", back.Sub(time.Unix(0, at)))
		}
	}
	t.Logf("session: answered %s after vmmd was back, same VM and process", answered.Round(10*time.Millisecond))
}

func (s *restartSession) close(t *testing.T) {
	t.Helper()
	if _, err := s.f.client.CloseSandbox(t.Context(), s.id); err != nil {
		t.Fatal(err)
	}
	// agentd takes the session back only when the lease from before the restart
	// has run out, and ends it then.
	asked := time.Now()
	s.f.waitRetiredWithin(t, s.instance, time.Minute)
	t.Logf("session: ended %s after it was closed", time.Since(asked).Round(100*time.Millisecond))
}

// allowSmallDisk drops the free-disk floor, which code runs share with sandboxes:
// the test host has less free disk than production keeps.
func allowSmallDisk(t *testing.T, f *runFixture) {
	t.Helper()
	if _, err := state.NewPgStore(f.h.Pool).UpsertRuntimeConfig(t.Context(), state.RuntimeConfigUpdate{Key: runtimeconfig.KeySandboxNodeMinFreeDiskGB,
		Scope: state.RuntimeConfigScopeGlobal, DesiredValue: json.RawMessage("0"), ApplyMode: state.RuntimeConfigApplyHot, Reason: "small test host"}); err != nil {
		t.Fatal(err)
	}
}

// lookups reads a lookupSource Run's result and requires every lookup to have
// been answered.
func (f *runFixture) lookups(t *testing.T, name, id string) {
	t.Helper()
	row := f.wait(t, id, api.ExecutionStatusSucceeded)
	var got struct {
		OK     int      `json:"ok"`
		Errors []string `json:"errors"`
	}
	if err := json.Unmarshal(row.Result, &got); err != nil {
		t.Fatal(err)
	}
	t.Logf("%s: queued_to_running=%s lookups=%d failed=%v", name, runStartDelay(row).Round(10*time.Millisecond), got.OK, got.Errors)
	if got.OK == 0 || len(got.Errors) != 0 {
		t.Errorf("%s: %d lookups answered, failed %v", name, got.OK, got.Errors)
	}
	if n := f.guestMarkerCount(t, id); n != 1 {
		t.Errorf("%s: its code ran %d times", name, n)
	}
}

func TestSourceNetworkPlannedRestartMetal(t *testing.T) {
	loadHostFirewall(t)
	f := startRunFixtureWithServices(t, true, []string{"FAAS_EXECUTION_NETWORK_ALLOWLIST_ENABLED=1"}, func(storageRoot string) []string {
		return []string{"FAAS_SANDBOX_WEB_NODE_EGRESS=1", "FAAS_SANDBOX_WEB_NETWORK=1",
			`FAAS_EXECUTION_NETWORKED_TEMPLATE_SHAPES=[{"runtime":"node24","memory_mb":256,"ephemeral_disk_mb":64}]`,
			// The sandbox and restart switches of production's nodes.
			"FAAS_VMMD_ADOPT_SANDBOX_SESSIONS=true", "FAAS_SANDBOX_EPHEMERAL_DETACH=1", "FAAS_VMMD_AGENT_RUNS=1",
			"FAAS_SCHEDD_AGENT_RUNS=1", "FAAS_SCHEDD_AGENT_RUN_NODES=default-local", "FAAS_SCHEDD_SANDBOXES=1", "FAAS_AGENTD_SANDBOXES=1",
			"FAAS_SCHEDD_AGENT_RUN_BASE_KEY=base/runner-node24-amd64.ext4", "FAAS_SCHEDD_SANDBOX_LAYER_KEY=" + stageSandboxLayer(t, storageRoot)}
	}, e2etest.Gatewayd|e2etest.Agentd)
	allowSmallDisk(t, f)
	waitTemplates(t, f, sched.CurrentRuntimeSnapshotFormatVersion, sched.NetworkedRuntimeSnapshotFormatVersion)
	request := func(ms, timeoutMS int) api.CreateExecutionRequest {
		r := runRequest(lookupSource)
		r.Input = json.RawMessage(fmt.Sprintf(`{"ms":%d}`, ms))
		r.Limits.TimeoutMS = timeoutMS
		r.Network = &api.ExecutionNetworkPolicy{Mode: api.ExecutionNetworkAllowlist, Allow: []string{"example.com"}}
		return r
	}
	session := openSession(t, f)

	t.Run("open_and_new_runs_finish_and_the_session_stays", func(t *testing.T) {
		open := f.submit(t, "restart-open", request(12_000, 30_000))
		f.waitGuestStarted(t, open.ID)
		type admitted struct {
			name string
			row  api.ExecutionResponse
			err  error
		}
		// One that ends inside vmmd's wait, and one whose limit reaches past it.
		late := make(chan admitted, 2)
		go func() {
			time.Sleep(2 * time.Second)
			for name, r := range map[string]api.CreateExecutionRequest{"submitted_short": request(1_000, 5_000), "submitted_long": request(1_000, 30_000)} {
				row, err := f.client.CreateExecution(api.ContextWithIdempotencyKey(t.Context(), "restart-"+name), r)
				late <- admitted{name, row, err}
			}
		}()
		began := time.Now()
		if err := f.h.PlannedRestartVMMD(plannedRestartStop); err != nil {
			t.Fatal(err)
		}
		t.Logf("planned restart with an open Run took %s", time.Since(began).Round(100*time.Millisecond))
		session.requireSame(t)
		f.lookups(t, "open", open.ID)
		for range 2 {
			run := <-late
			if run.err != nil {
				t.Fatalf("%s: %v", run.name, run.err)
			}
			f.runs[run.row.ID] = true
			f.lookups(t, run.name, run.row.ID)
		}
	})
	t.Run("a_restart_without_runs_is_quick", func(t *testing.T) {
		began := time.Now()
		if err := f.h.PlannedRestartVMMD(plannedRestartStop); err != nil {
			t.Fatal(err)
		}
		took := time.Since(began)
		t.Logf("planned restart without a Run took %s", took.Round(100*time.Millisecond))
		if took > 20*time.Second {
			t.Errorf("restart took %s", took)
		}
		session.requireSame(t)
	})
	session.close(t)
	t.Run("a_crash_never_repeats_a_run", func(t *testing.T) {
		row := f.submit(t, "restart-crash", request(20_000, 30_000))
		f.waitGuestStarted(t, row.ID)
		if err := f.h.RestartVMMD(); err != nil {
			t.Fatal(err)
		}
		ended := f.wait(t, row.ID, "terminal")
		if ended.Status == api.ExecutionStatusSucceeded || f.guestMarkerCount(t, row.ID) != 1 {
			t.Fatalf("a crash left the Run %s after %d starts", ended.Status, f.guestMarkerCount(t, row.ID))
		}
		t.Logf("crash: status=%s failure=%+v", ended.Status, ended.Failure)
		f.lookups(t, "after_crash", f.submit(t, "restart-after-crash", request(1_000, 10_000)).ID)
	})
	t.Run("payload_erasure_and_single_usage_entry", func(t *testing.T) { f.assertSettled(t) })
}
