// adr: 20261027090010
package fcvm

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/onebox-faas/faas/pkg/agentrunproto"
	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/executionproto"
)

// agentRunTestVMM serves agentrunproto on an in-memory pipe in place of the
// guest.
type agentRunTestVMM struct {
	*fakeVMM
	dialErr error
	// handler replaces the default guest when set.
	handler agentrunproto.Handler
}

func (v *agentRunTestVMM) DialAgentRun(ctx context.Context, _ Lease) (net.Conn, error) {
	if v.dialErr != nil {
		return nil, v.dialErr
	}
	host, guest := net.Pipe()
	// The guest outlives the dial call, as a real VM does.
	guestCtx := context.WithoutCancel(ctx)
	go func() {
		defer guest.Close()
		handler := v.handler
		if handler == nil {
			handler = func(_ context.Context, req agentrunproto.Request, stdout, _ io.Writer, _ <-chan struct{}) (agentrunproto.Result, error) {
				fmt.Fprintf(stdout, "ran %s", req.Command[0])
				return agentrunproto.Result{Status: agentrunproto.StatusSucceeded, Result: json.RawMessage(`{"ok":true}`)}, nil
			}
		}
		_ = agentrunproto.Serve(guestCtx, guest, handler)
	}()
	return host, nil
}

func agentRunTestRequest() agentrunproto.Request {
	return agentrunproto.Request{Version: agentrunproto.Version, RunID: "run-1", Command: []string{"codex"}, TimeoutSec: 30,
		MaxLogBytes: 1024, MaxResultBytes: 1024, MaxOutputFiles: 1, MaxOutputBytes: 1024}
}

func agentRunTestManager(t *testing.T, vmm VMM, inst *Instance) *Manager {
	t.Helper()
	m := NewManager(&fakeRunner{}, vmm, Paths{}, "1.0.0", nil, nil)
	lease, err := m.alloc.Acquire("agent-vm-1")
	if err != nil {
		t.Fatal(err)
	}
	lease.Networkless = true
	inst.Lease = lease
	m.live["agent-vm-1"] = inst
	return m
}

func TestRunAgentStreamsAndDestroys(t *testing.T) {
	vmm := &agentRunTestVMM{fakeVMM: &fakeVMM{}}
	m := agentRunTestManager(t, vmm, &Instance{ExecutionOnly: true, AgentRunOnly: true})
	var streamed string
	result, _, err := m.RunAgent(context.Background(), "agent-vm-1", agentRunTestRequest(), func(_ context.Context, _ string, chunk []byte) error {
		streamed += string(chunk)
		return nil
	}, nil)
	if err != nil || result.Status != agentrunproto.StatusSucceeded || string(result.Result) != `{"ok":true}` {
		t.Fatalf("result %+v, %v", result, err)
	}
	if streamed != "ran codex" {
		t.Fatalf("streamed %q", streamed)
	}
	if got := m.LiveCount(); got != 0 {
		t.Fatalf("live count %d after the run, want 0", got)
	}
}

func TestRunAgentDestroysAfterDialFailure(t *testing.T) {
	vmm := &agentRunTestVMM{fakeVMM: &fakeVMM{}, dialErr: errors.New("guest never listened")}
	m := agentRunTestManager(t, vmm, &Instance{ExecutionOnly: true, AgentRunOnly: true})
	if _, _, err := m.RunAgent(context.Background(), "agent-vm-1", agentRunTestRequest(), nil, nil); err == nil {
		t.Fatal("dial failure not reported")
	}
	if got := m.LiveCount(); got != 0 {
		t.Fatalf("live count %d after a failed dial, want 0", got)
	}
}

// Agent run VMs and execution VMs share the execution-only boot path, but
// neither protocol accepts the other's instance.
func TestAgentRunAndExecutionInstancesStayApart(t *testing.T) {
	vmm := &agentRunTestVMM{fakeVMM: &fakeVMM{}}
	m := agentRunTestManager(t, vmm, &Instance{ExecutionOnly: true})
	if _, _, err := m.RunAgent(context.Background(), "agent-vm-1", agentRunTestRequest(), nil, nil); !errors.Is(err, ErrAgentRunInstanceNotFound) {
		t.Fatalf("execution instance accepted for an agent run: %v", err)
	}
	m = agentRunTestManager(t, vmm, &Instance{ExecutionOnly: true, AgentRunOnly: true})
	_, err := m.ExecuteExecution(context.Background(), "agent-vm-1", executionproto.Request{Version: executionproto.Version,
		ExecutionID: "e", Runtime: api.ExecutionRuntimeNode22, Source: "1", Input: json.RawMessage(`null`), TimeoutMS: 1000,
		MaxOutput: 1024, NetworkMode: api.ExecutionNetworkNone})
	if !errors.Is(err, ErrExecutionInstanceNotFound) {
		t.Fatalf("agent run instance accepted for an execution: %v", err)
	}
	m = agentRunTestManager(t, vmm, &Instance{})
	if _, _, err := m.RunAgent(context.Background(), "agent-vm-1", agentRunTestRequest(), nil, nil); !errors.Is(err, ErrAgentRunInstanceNotFound) {
		t.Fatalf("app instance accepted for an agent run: %v", err)
	}
}

func TestWakeAgentRunRejectsIncompleteRequests(t *testing.T) {
	m := NewManager(&fakeRunner{}, &fakeVMM{}, Paths{}, "1.0.0", nil, nil)
	full := AgentRunWakeRequest{Instance: "a", AccountID: "acct", Plan: api.PlanPro, BaseKey: "base/agent-base-amd64.ext4",
		LayerKey: "layer/agent.ext4", VcpuCount: 1, MemSizeMiB: 1024, CPUMillicores: 1000}
	for name, mutate := range map[string]func(*AgentRunWakeRequest){
		"no instance": func(r *AgentRunWakeRequest) { r.Instance = "" },
		"no account":  func(r *AgentRunWakeRequest) { r.AccountID = "" },
		"bad plan":    func(r *AgentRunWakeRequest) { r.Plan = "gold" },
		"no base":     func(r *AgentRunWakeRequest) { r.BaseKey = "" },
		"no layer":    func(r *AgentRunWakeRequest) { r.LayerKey = "" },
		"no memory":   func(r *AgentRunWakeRequest) { r.MemSizeMiB = 0 },
		"image and snapshot": func(r *AgentRunWakeRequest) {
			r.ImageKey, r.Snapshot = "apps/sbt-a/x.ext4", &Snapshot{Networkless: true}
		},
		"bad relay": func(r *AgentRunWakeRequest) { r.Relay = &AgentRunRelay{RunID: "run-1"} },
	} {
		req := full
		mutate(&req)
		if _, err := m.WakeAgentRun(context.Background(), req); err == nil {
			t.Errorf("%s: accepted", name)
		}
	}
}

// Firecracker 1.7's --config-file parser rejects "network-interfaces": null,
// so a networkless guest's config carries an empty list.
func TestNetworklessConfigListsNoInterfaces(t *testing.T) {
	cfg := BuildColdBootConfig(ColdBootSpec{Networkless: true, VcpuCount: 1, MemSizeMiB: 512}, 3)
	body, err := json.Marshal(cfg)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(body), `"network-interfaces":[]`) {
		t.Fatalf("networkless config: %s", body)
	}
}

// Only an agent run VM with a relay principal has a relay identity, and it
// is the principal the wake bound.
func TestAgentRunRelayIdentity(t *testing.T) {
	relay := &AgentRunRelay{RunID: "11111111-2222-3333-4444-555555555555", LeaseToken: "66666666-2222-3333-4444-555555555555",
		TenantID: "77777777-2222-3333-4444-555555555555", AgentID: "88888888-2222-3333-4444-555555555555", AgentVersion: 2}
	m := agentRunTestManager(t, &fakeVMM{}, &Instance{AgentRunOnly: true, ExecutionOnly: true, AccountID: "acct", AgentRunRelay: relay})
	account, got, err := m.AgentRunRelayIdentity("agent-vm-1")
	if err != nil || account != "acct" || got != *relay {
		t.Fatalf("identity %q %+v %v", account, got, err)
	}
	m.live["agent-vm-1"].AgentRunRelay = nil
	if _, _, err := m.AgentRunRelayIdentity("agent-vm-1"); err == nil {
		t.Fatal("a run without a relay principal got a relay identity")
	}
	m.live["agent-vm-1"].AgentRunRelay, m.live["agent-vm-1"].AgentRunOnly = relay, false
	if _, _, err := m.AgentRunRelayIdentity("agent-vm-1"); err == nil {
		t.Fatal("a VM that is not an agent run got a relay identity")
	}
}

// The input drive is read-only and follows the base and the agent layer,
// so the guest finds it as drive 2; only networkless single-layer guests
// may carry one.
func TestColdBootInputDrive(t *testing.T) {
	spec := ColdBootSpec{KernelKey: "k", BaseKey: "b", LayerKey: "l", VcpuCount: 1, MemSizeMiB: 512, Networkless: true, SkipReady: true,
		AgentInput: true, InputKey: "agents/inputs/images/acct/bbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbb.img"}
	if err := spec.Validate(); err != nil {
		t.Fatal(err)
	}
	drives := BuildColdBootConfig(spec, 3).Drives
	if len(drives) != 3 || drives[2].DriveID != DriveAgentInput || !drives[2].IsReadOnly || drives[2].PathOnHost != spec.InputKey {
		t.Fatalf("drives %+v", drives)
	}
	networked := spec
	networked.Networkless, networked.Tap = false, "tap0"
	if err := networked.Validate(); err == nil {
		t.Fatal("a networked guest got an input drive")
	}
	stray := spec
	stray.AgentInput = false
	if err := stray.Validate(); err == nil {
		t.Fatal("an input image without the input drive was accepted")
	}
	empty := spec
	empty.InputKey = ""
	if drives := BuildColdBootConfig(empty, 3).Drives; len(drives) != 3 || drives[2].DriveID != DriveAgentInput || drives[2].PathOnHost != "" {
		t.Fatalf("a run without a checkout still gets the zero input drive: %+v", drives)
	}
}

// A setup image is the read-only drive agentrunproto.SetupDrive of an agent
// run guest, and never next to context drives.
func TestColdBootSetupDrive(t *testing.T) {
	spec := ColdBootSpec{KernelKey: "k", BaseKey: "b", LayerKey: "l", VcpuCount: 1, MemSizeMiB: 512, Networkless: true, SkipReady: true,
		AgentInput: true, InputKey: "agents/inputs/images/acct/b.img", SetupKey: agentrunproto.SetupImageKey("acct", "c")}
	if err := spec.Validate(); err != nil {
		t.Fatal(err)
	}
	drives := BuildColdBootConfig(spec, 3).Drives
	if at := agentrunproto.SetupDrive; len(drives) != at+1 || drives[at].DriveID != DriveAgentSetup || drives[at].PathOnHost != spec.SetupKey || !drives[at].IsReadOnly {
		t.Fatalf("drives %+v", drives)
	}
	for name, change := range map[string]func(*ColdBootSpec){
		"no agent input": func(s *ColdBootSpec) { s.AgentInput, s.InputKey = false, "" },
		"with a context": func(s *ColdBootSpec) { s.ContextSrcKey = "agent-contexts/acct/images/src/a.ext4" },
	} {
		bad := spec
		change(&bad)
		if err := bad.Validate(); err == nil {
			t.Errorf("%s: accepted", name)
		}
	}
}

// Context images are read-only and follow the input drive, so the guest
// finds them as drives agentrunproto.ContextSourceDrive and ContextDepsDrive;
// only an agent run guest may carry them, and deps needs src.
func TestColdBootContextDrives(t *testing.T) {
	spec := ColdBootSpec{KernelKey: "k", BaseKey: "b", LayerKey: "l", VcpuCount: 1, MemSizeMiB: 512, Networkless: true, SkipReady: true,
		AgentInput: true, ContextSrcKey: "agent-contexts/acct/images/src/a.ext4", ContextDepsKey: "agent-contexts/acct/images/deps/b.ext4"}
	if err := spec.Validate(); err != nil {
		t.Fatal(err)
	}
	drives := BuildColdBootConfig(spec, 3).Drives
	if len(drives) != 5 || drives[2].DriveID != DriveAgentInput ||
		drives[agentrunproto.ContextSourceDrive].DriveID != DriveContextSrc || drives[agentrunproto.ContextSourceDrive].PathOnHost != spec.ContextSrcKey ||
		drives[agentrunproto.ContextDepsDrive].DriveID != DriveContextDeps || drives[agentrunproto.ContextDepsDrive].PathOnHost != spec.ContextDepsKey ||
		!drives[3].IsReadOnly || !drives[4].IsReadOnly {
		t.Fatalf("drives %+v", drives)
	}
	srcOnly := spec
	srcOnly.ContextDepsKey = ""
	if err := srcOnly.Validate(); err != nil {
		t.Fatal(err)
	}
	if drives := BuildColdBootConfig(srcOnly, 3).Drives; len(drives) != 4 || drives[3].DriveID != DriveContextSrc {
		t.Fatalf("source only: %+v", drives)
	}
	// The package image comes last, wherever that is.
	withPkg := spec
	withPkg.ContextPkgKey = "agent-contexts/acct/images/pkg/c.ext4"
	if err := withPkg.Validate(); err != nil {
		t.Fatal(err)
	}
	at := agentrunproto.Context{Deps: true, Packages: true}.PackagesDrive()
	if drives := BuildColdBootConfig(withPkg, 3).Drives; len(drives) != 6 || drives[at].DriveID != DriveContextPkg ||
		drives[at].PathOnHost != withPkg.ContextPkgKey || !drives[at].IsReadOnly {
		t.Fatalf("with packages: %+v", drives)
	}
	withPkg.ContextDepsKey = ""
	at = agentrunproto.Context{Packages: true}.PackagesDrive()
	if drives := BuildColdBootConfig(withPkg, 3).Drives; len(drives) != 5 || drives[at].DriveID != DriveContextPkg {
		t.Fatalf("packages without deps: %+v", drives)
	}
	withPkg.ContextSrcKey = ""
	if err := withPkg.Validate(); err == nil {
		t.Fatal("a package image without its source image was accepted")
	}
	depsOnly := spec
	depsOnly.ContextSrcKey = ""
	if err := depsOnly.Validate(); err == nil {
		t.Fatal("a dependency image without its source image was accepted")
	}
	app := spec
	app.AgentInput = false
	if err := app.Validate(); err == nil {
		t.Fatal("a guest that is not an agent run got context drives")
	}
}

// The staged input drive always has the fixed capacity, the image first,
// and sits beside the writable layer on disk.
func TestFillAgentInput(t *testing.T) {
	dir := t.TempDir()
	image := filepath.Join(dir, "image.img")
	if err := os.WriteFile(image, []byte("GRGLAIN1 image"), 0o644); err != nil {
		t.Fatal(err)
	}
	for _, src := range []string{image, ""} {
		f, err := os.CreateTemp(dir, "input-*")
		if err != nil {
			t.Fatal(err)
		}
		if err := errors.Join(fillAgentInput(f, src), f.Close()); err != nil {
			t.Fatal(err)
		}
		got, err := os.ReadFile(f.Name())
		if err != nil || int64(len(got)) != agentrunproto.InputDriveBytes {
			t.Fatalf("%q: %d bytes, %v", src, len(got), err)
		}
		if src != "" && string(got[:14]) != "GRGLAIN1 image" {
			t.Fatalf("image not first: %q", got[:14])
		}
	}
	if agentInputStagingDir([]Drive{{DriveID: DriveBase, PathOnHost: "/a/base", IsReadOnly: true}, {DriveID: DriveLayer, PathOnHost: "/cache/layer.ext4"}}) != "/cache" {
		t.Fatal("the input drive is not staged beside the writable layer")
	}
}

// ADR-20261027090016 amendment 3: a run with a seller deadline below its
// guest ceiling is stopped by vmmd at that deadline and reported timed out.
func TestRunAgentStopsAtTheSellerDeadline(t *testing.T) {
	vmm := &agentRunTestVMM{fakeVMM: &fakeVMM{}, handler: func(_ context.Context, _ agentrunproto.Request, _, _ io.Writer, cancelled <-chan struct{}) (agentrunproto.Result, error) {
		<-cancelled
		return agentrunproto.Result{Status: agentrunproto.StatusCancelled}, nil
	}}
	m := agentRunTestManager(t, vmm, &Instance{ExecutionOnly: true, AgentRunOnly: true, AgentRunDeadline: 50 * time.Millisecond})
	started := time.Now()
	result, _, err := m.RunAgent(context.Background(), "agent-vm-1", agentRunTestRequest(), nil, nil)
	if err != nil || result.Status != agentrunproto.StatusTimedOut {
		t.Fatalf("result %+v, %v; want timed_out", result, err)
	}
	if took := time.Since(started); took > 10*time.Second {
		t.Fatalf("stopped after %v, want the 50 ms deadline, not the 30 s ceiling", took)
	}
}

// Only a VM booted for a sandbox session has a session's relay identity.
func TestSandboxRelayIdentity(t *testing.T) {
	m := agentRunTestManager(t, &fakeVMM{}, &Instance{ExecutionOnly: true, AccountID: "acct", SandboxID: "session"})
	m.live["agent-vm-1"].Lease.sandboxCLI = newSandboxCLIIdentity("session")
	if account, sandbox, err := m.SandboxRelayIdentity("agent-vm-1"); err != nil || account != "acct" || sandbox != "session" {
		t.Fatalf("identity %q %q %v", account, sandbox, err)
	}
	var limited error
	for range api.SandboxMCPDialBurst + 5 {
		_, _, limited = m.SandboxRelayIdentity("agent-vm-1")
	}
	if !errors.Is(limited, ErrSandboxRelayLimited) {
		t.Fatalf("connections past the burst: %v", limited)
	}
	m.live["agent-vm-1"].SandboxID = ""
	if _, _, err := m.SandboxRelayIdentity("agent-vm-1"); err == nil {
		t.Fatal("a VM without a session got a session's identity")
	}
	if _, _, err := m.SandboxRelayIdentity("gone"); err == nil {
		t.Fatal("an unknown VM got a session's identity")
	}
}
