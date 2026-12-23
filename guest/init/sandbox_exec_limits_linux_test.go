//go:build linux

package main

import (
	"bufio"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"syscall"
	"testing"
	"time"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/sandboxproto"
	"golang.org/x/sys/unix"
)

// Run with a dedicated cgroup v2 parent that already delegates cpu, memory
// and pids. All controller changes are confined to a new subtree.
func TestSandboxExecLimitsLinux(t *testing.T) {
	parent := os.Getenv("FAAS_TEST_CGROUP_PARENT")
	if parent == "" {
		t.Skip("requires a delegated FAAS_TEST_CGROUP_PARENT")
	}
	var st unix.Statfs_t
	if err := unix.Statfs(parent, &st); err != nil || st.Type != unix.CGROUP2_SUPER_MAGIC {
		t.Fatalf("expected cgroup2: %v", err)
	}
	root, err := os.MkdirTemp(parent, "gregale-limits-test-")
	if err != nil {
		t.Fatal(err)
	}
	old := cgroupRoot
	cgroupRoot = root
	defer func() {
		cgroupRoot = old
		if err := os.Remove(root); err != nil {
			t.Error(err)
		}
	}()
	limits := &api.SandboxCommandLimits{CPUMillicores: 500, MemoryMB: 64, PIDs: 64}
	// This new parent has no controllers enabled yet. Direct launch must
	// fail before even looking up the executable.
	if _, err := startInSandboxCgroup(exec.Command("/missing"), *limits, root); !errors.Is(err, errSandboxCommandLimits) {
		t.Fatalf("missing controllers: %v", err)
	}
	r := execRunner{uid: -1, startLimited: startLimitedSandboxCommand}
	if _, err := r.start(sandboxCommandSpec{argv: []string{"/missing"}, limits: limits}); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("failed start: %v", err)
	}
	binary, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	spec := sandboxCommandSpec{argv: []string{binary, "-test.run=^TestSandboxExecLimitsChild$"}, env: []string{"GREGALE_LIMIT_CHILD=leader"}, limits: limits}
	p, err := r.start(spec)
	if err != nil {
		t.Fatal(err)
	}
	defer p.closeOutput()
	defer p.stdin().Close()
	waited := false
	defer func() {
		if !waited {
			_ = p.signal(syscall.SIGKILL)
			p.wait()
		}
	}()
	if err := p.stdout().(*os.File).SetReadDeadline(time.Now().Add(10 * time.Second)); err != nil {
		t.Fatal(err)
	}
	scan := bufio.NewScanner(p.stdout())
	line := func() string {
		if !scan.Scan() {
			t.Fatalf("reading membership: %v", scan.Err())
		}
		return scan.Text()
	}
	leader, worker := line(), line()
	if leader != worker || !strings.Contains(leader, "/"+filepath.Base(root)+"/gregale-exec-") {
		t.Fatalf("membership leader=%q worker=%q", leader, worker)
	}
	leaf := filepath.Join(root, filepath.Base(leader))
	for file, want := range map[string]string{"cpu.max": "50000 100000", "memory.max": "67108864", "memory.oom.group": "1", "pids.max": "64"} {
		data, err := os.ReadFile(filepath.Join(leaf, file))
		if err != nil || strings.TrimSpace(string(data)) != want {
			t.Errorf("%s: %q %v", file, data, err)
		}
	}
	// The leader exits normally, leaving a worker in another session.
	// Temporarily disallow any new tasks and try to launch one into the
	// same leaf. Neither the leader nor the detached worker needs to fork.
	if err := os.WriteFile(filepath.Join(leaf, "pids.max"), []byte("1"), 0644); err != nil {
		t.Fatal(err)
	}
	denied := exec.Command(binary, "-test.run=^$")
	denied.Stdin, denied.Stdout, denied.Stderr = os.Stdin, os.Stdout, os.Stderr
	fd, err := attachWorkloadCgroup(denied, leaf)
	if err != nil {
		t.Fatal(err)
	}
	err = denied.Run()
	_ = fd.Close()
	if !errors.Is(err, syscall.EAGAIN) {
		t.Fatalf("expected denied task: %v", err)
	}
	if err := os.WriteFile(filepath.Join(leaf, "pids.max"), []byte("64"), 0644); err != nil {
		t.Fatal(err)
	}
	_ = p.stdin().Close()
	exit := p.wait()
	waited = true
	if exit.code != 0 || scan.Scan() || scan.Err() != nil {
		t.Fatalf("exit %+v, detached worker still holds stdout: %v", exit, scan.Err())
	}
	report := exit.report(false)
	d := report.Diagnostics
	if report.TerminationReason != "exited" || d == nil || d.PIDsLimitHits == nil || *d.PIDsLimitHits == 0 || d.OOMKills == nil || *d.OOMKills != 0 {
		t.Fatalf("expected task denial without an OOM kill: %+v %+v", report, d)
	}
	run := func(role string, limits api.SandboxCommandLimits) sandboxExit {
		t.Helper()
		spec.env = []string{"GREGALE_LIMIT_CHILD=" + role, "GOMAXPROCS=1"}
		spec.limits = &limits
		child, err := r.start(spec)
		if err != nil {
			t.Fatal(err)
		}
		defer child.closeOutput()
		defer child.stdin().Close()
		return child.wait()
	}
	throttled := run("throttle", api.SandboxCommandLimits{CPUMillicores: 50})
	d = throttled.report(false).Diagnostics
	if throttled.code != 0 || d == nil || d.CPUThrottledPeriods == nil || *d.CPUThrottledPeriods == 0 || d.CPUThrottledMillis == nil || *d.CPUThrottledMillis == 0 {
		t.Fatalf("expected CPU throttling: exit %d %+v", throttled.code, d)
	}
	oom := run("oom", api.SandboxCommandLimits{MemoryMB: 32})
	report = oom.report(false)
	d = report.Diagnostics
	if oom.signal != 9 || report.TerminationReason != "oom_killed" || d == nil || d.OOMKills == nil || *d.OOMKills == 0 || d.PeakMemoryMB == nil || *d.PeakMemoryMB == 0 {
		t.Fatalf("expected cgroup OOM: exit %+v %+v", oom, d)
	}
	for _, allow := range []bool{false, true} {
		testServiceOOMPolicy(t, r, binary, allow)
	}
	deadline := time.Now().Add(2 * time.Second)
	for {
		leaves, err := filepath.Glob(filepath.Join(root, "gregale-exec-*"))
		if err != nil {
			t.Fatal(err)
		}
		if len(leaves) == 0 {
			break
		}
		if time.Now().After(deadline) {
			t.Fatalf("leaked cgroups %v", leaves)
		}
		time.Sleep(10 * time.Millisecond)
	}
}

// Each service run gets a fresh cgroup. A confirmed kill is terminal
// unless the service explicitly opts into a bounded recovery attempt.
func testServiceOOMPolicy(t *testing.T, runner execRunner, binary string, allow bool) {
	t.Helper()
	s := newSandboxServer("/tmp", "/tmp", -1, runner, nil)
	defer s.commands.closeServiceRestarts()
	req := sandboxproto.Request{Op: sandboxproto.OpServiceStart, ServiceName: "worker", Background: true,
		Argv: []string{binary, "-test.run=^TestSandboxExecLimitsChild$"}, Env: map[string]string{"GREGALE_LIMIT_CHILD": "oom", "GOMAXPROCS": "1"},
		TimeoutMillis: 15000, MaxOutputBytes: 1024, Limits: &api.SandboxCommandLimits{MemoryMB: 32},
		RestartPolicy: &api.SandboxServiceRestartPolicy{Mode: "always", MaxRestarts: 1, BackoffMillis: 250, RestartOnOOM: allow}}
	if _, err := s.service(t.Context(), req, &sandboxproto.Call{}); err != nil {
		t.Fatal(err)
	}
	deadline := time.Now().Add(10 * time.Second)
	for {
		raw, err := s.service(t.Context(), sandboxproto.Request{Op: sandboxproto.OpServiceGet, ServiceName: "worker"}, &sandboxproto.Call{})
		if err != nil {
			t.Fatal(err)
		}
		view := raw.(api.SandboxService)
		if view.RestartBlockedReason != "" {
			if view.TerminationReason != "oom_killed" || view.Diagnostics == nil || view.Diagnostics.OOMKills == nil || *view.Diagnostics.OOMKills == 0 {
				t.Fatal(view)
			}
			if allow {
				if view.RestartCount != 1 || view.RestartBlockedReason != "budget_exhausted" || len(view.RestartHistory) != 1 || view.RestartHistory[0].TerminationReason != "oom_killed" {
					t.Fatal(view)
				}
			} else if view.RestartCount != 0 || view.RestartBlockedReason != "oom_killed" {
				t.Fatal(view)
			}
			return
		}
		if time.Now().After(deadline) {
			t.Fatalf("no final OOM status: %+v", view)
		}
		time.Sleep(20 * time.Millisecond)
	}
}

func TestSandboxExecLimitsChild(t *testing.T) {
	role := os.Getenv("GREGALE_LIMIT_CHILD")
	if role == "" {
		return
	}
	switch role {
	case "oom":
		// Bound the allocation even if enforcement regresses.
		data := make([]byte, 64<<20)
		for i := 0; i < len(data); i += 4096 {
			data[i] = 1
		}
		runtime.KeepAlive(data)
		os.Exit(5)
	case "throttle":
		deadline := time.Now().Add(600 * time.Millisecond)
		for time.Now().Before(deadline) {
		}
		os.Exit(0)
	}
	group, err := os.ReadFile("/proc/self/cgroup")
	if err != nil {
		os.Exit(2)
	}
	fmt.Print(string(group))
	if role == "worker" {
		time.Sleep(20 * time.Second)
		os.Exit(3)
	}
	cmd := exec.Command(os.Args[0], "-test.run=^TestSandboxExecLimitsChild$")
	cmd.Stdin, cmd.Stdout, cmd.Stderr = os.Stdin, os.Stdout, os.Stderr
	cmd.Env = []string{"GREGALE_LIMIT_CHILD=worker"}
	cmd.SysProcAttr = &syscall.SysProcAttr{Setsid: true}
	if err := cmd.Start(); err != nil {
		os.Exit(4)
	}
	_, _ = os.Stdin.Read(make([]byte, 1))
	os.Exit(0)
}
