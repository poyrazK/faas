//go:build metal

// adr: 20261128180407 amendment 1 — measures vmmd's share of a fresh sandbox
// session's start (the `vmm` stage of sandbox_session_start_seconds) and the
// first command after it, cold and restored, for a preset session, a Debian
// image session and the Ubuntu computer image. It asserts nothing about the
// numbers: it runs only when FAAS_TEST_SANDBOX_BENCH is set, and nested
// virtualization makes them relative, not absolute.
package fcvm

import (
	"context"
	_ "embed"
	"encoding/json"
	"fmt"
	"log/slog"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/storage"
	"github.com/onebox-faas/faas/pkg/wire"
)

//go:embed testdata/sandbox-development-bench.sh
var sandboxDevelopmentBench string

// startBenchCase records timings and optional peak host cgroup memory.
type startBenchCase struct {
	Name      string  `json:"name"`
	Ready     []int64 `json:"ready_ms"`
	First     []int64 `json:"first_command_ms"`
	PeakBytes []int64 `json:"peak_bytes,omitempty"`
}

func TestMetalSandboxStartBench(t *testing.T) {
	if os.Getenv("FAAS_TEST_SANDBOX_BENCH") == "" {
		t.Skip("set FAAS_TEST_SANDBOX_BENCH=1 to measure sandbox starts")
	}
	kernel := os.Getenv("FAAS_TEST_KERNEL")
	base := os.Getenv("FAAS_TEST_AGENT_RUN_BASE")
	if kernel == "" || base == "" {
		t.Skip("set FAAS_TEST_KERNEL and FAAS_TEST_AGENT_RUN_BASE")
	}
	n := 5
	if v, err := strconv.Atoi(os.Getenv("FAAS_TEST_SANDBOX_BENCH_N")); err == nil && v > 0 {
		n = v
	}
	ramMB := 1024
	if v, err := strconv.Atoi(os.Getenv("FAAS_TEST_SANDBOX_BENCH_RAM_MB")); err == nil && v > 0 {
		ramMB = v
	}
	development := os.Getenv("FAAS_TEST_SANDBOX_BENCH_DEV") == "1"
	withCgroupRootAt(t, "/sys/fs/cgroup")
	snapRoot := t.TempDir()
	if err := os.Mkdir(filepath.Join(snapRoot, "snap"), 0o2770); err != nil {
		t.Fatal(err)
	}
	store, err := storage.NewLocalStorageBackend(snapRoot)
	if err != nil {
		t.Fatal(err)
	}
	m := NewManager(wire.ExecRunner{}, newMetalVMM(t, 180*time.Second).WithStorage(store), Paths{Kernel: kernel}, os.Getenv("FAAS_TEST_FC_VERSION"), slog.Default(), nil)
	ctx := context.Background()
	layer := sandboxRootLayer(t)

	// A source is a preset (the agent base or another drive0 under the
	// platform sandbox layer) or an image session (a full-rootfs drive1).
	type source struct{ name, base, image string }
	sources := []source{{name: "preset", base: base}}
	for _, img := range []struct{ name, env string }{{"debian-image", "FAAS_TEST_SANDBOX_IMAGE_ROOT"}, {"ubuntu-image", "FAAS_TEST_SANDBOX_UBUNTU_ROOT"}} {
		if root := os.Getenv(img.env); root != "" {
			sources = append(sources, source{name: img.name, base: base, image: sellerImageDrive(t, root)})
		} else {
			t.Logf("%s: skipped, %s unset", img.name, img.env)
		}
	}
	// FAAS_TEST_SANDBOX_UBUNTU_BASE is the Ubuntu image staged as a drive0
	// (guest-init as /sbin/init), booted as a preset session.
	if ub := os.Getenv("FAAS_TEST_SANDBOX_UBUNTU_BASE"); ub != "" {
		sources = append(sources, source{name: "ubuntu-base", base: ub})
	}
	if only := os.Getenv("FAAS_TEST_SANDBOX_BENCH_ONLY"); only != "" {
		sources = slices.DeleteFunc(sources, func(s source) bool { return !strings.Contains(","+only+",", ","+s.name+",") })
	}
	seq := 0
	wake := func(src source) SandboxWakeRequest {
		seq++
		id := fmt.Sprintf("sbx-bench-%d", seq)
		return SandboxWakeRequest{Instance: id, SandboxID: id + "-session", AccountID: "acct-sandbox-bench", Plan: api.PlanPro,
			BaseKey: src.base, LayerKey: layer, ImageKey: src.image, VcpuCount: 1, MemSizeMiB: ramMB, CPUMillicores: 1000,
			Network: api.SandboxNetworkNone}
	}
	// measure starts req, times it to ready and to its first command's
	// answer, and destroys it.
	measure := func(c *startBenchCase, req SandboxWakeRequest, wantMethod WakeMethod) {
		t.Helper()
		begun := time.Now()
		inst, err := m.WakeSandbox(ctx, req)
		if err != nil {
			t.Fatalf("%s: wake: %v", c.Name, err)
		}
		defer func() {
			if err := m.Destroy(ctx, req.Instance); err != nil {
				t.Errorf("%s: destroy: %v", c.Name, err)
			}
		}()
		ready := time.Since(begun)
		if inst.Method != wantMethod {
			t.Fatalf("%s: woke by %s, want %s: %q (%s)", c.Name, inst.Method, wantMethod, inst.RestoreError, inst.RestoreFallbackReason)
		}
		// id -u, not -un: a seller image need not name the session's uid.
		if out, code := userExec(t, m, req.Instance, req.SandboxID, "id -u"); code != 0 || strings.TrimSpace(out) == "" {
			t.Fatalf("%s: first command: %q exit %d", c.Name, out, code)
		}
		first := time.Since(begun)
		if development && req.BaseKey == base && req.ImageKey == "" {
			out, code := userExec(t, m, req.Instance, req.SandboxID, sandboxDevelopmentBench)
			peak, err := readCgroupInt(vmCgroupScope(inst.Lease), "memory.peak")
			if err != nil {
				t.Errorf("%s: peak memory: %v", c.Name, err)
			} else {
				c.PeakBytes = append(c.PeakBytes, peak)
				t.Logf("%s at %d MiB: Firecracker cgroup peak %d MiB", c.Name, ramMB, peak>>20)
			}
			if code != 0 {
				t.Fatalf("%s: development workload exit %d:\n%s", c.Name, code, out)
			}
		}
		c.Ready, c.First = append(c.Ready, ready.Milliseconds()), append(c.First, first.Milliseconds())
	}

	var cases []*startBenchCase
	for _, src := range sources {
		if src.name == "ubuntu-base" {
			// The staged drive0 must be the computer the preset promises.
			req := wake(src)
			if _, err := m.WakeSandbox(ctx, req); err != nil {
				t.Fatalf("ubuntu-base: wake: %v", err)
			}
			out, code := userExec(t, m, req.Instance, req.SandboxID,
				`. /etc/os-release; echo id=$ID; echo user=$(id -un); echo sudo=$(sudo -n id -u); echo home=$HOME; python3 -c 'import platform; print("libc=" + platform.libc_ver()[0])'; echo node=$(node --version); touch /workspace/x && echo workspace=ok; echo pwd=$(pwd)`)
			_ = m.Destroy(ctx, req.Instance)
			t.Logf("ubuntu-base check (exit %d):\n%s", code, out)
			for _, want := range []string{"id=ubuntu", "user=app", "sudo=0", "libc=glibc", "node=v22", "workspace=ok"} {
				if code != 0 || !strings.Contains(out, want) {
					t.Fatalf("ubuntu-base: missing %q", want)
				}
			}
		}
		cold := &startBenchCase{Name: src.name + "/cold"}
		for range n {
			measure(cold, wake(src), WakeColdBoot)
		}
		snap, info, err := m.CaptureSandboxSnapshot(ctx, SandboxCapture{Namespace: "sandbox-bench-" + src.name, CaptureID: "bench", Wake: wake(src)})
		if err != nil {
			t.Fatalf("%s: capture: %v", src.name, err)
		}
		t.Logf("%s: capture mem %d MB", src.name, info.MemBytes>>20)
		restored := &startBenchCase{Name: src.name + "/restore"}
		for range n {
			req := wake(src)
			req.Snapshot = snap
			measure(restored, req, WakeRestore)
		}
		cases = append(cases, cold, restored)
	}

	t.Logf("sandbox starts, %d each, %d MB, 1 vCPU (ms):", n, ramMB)
	t.Logf("%-22s %8s %8s %8s %8s   %8s %8s", "case", "ready50", "ready95", "min", "max", "first50", "first95")
	for _, c := range cases {
		t.Logf("%-22s %8d %8d %8d %8d   %8d %8d", c.Name, benchPct(c.Ready, 50), benchPct(c.Ready, 95), slices.Min(c.Ready), slices.Max(c.Ready), benchPct(c.First, 50), benchPct(c.First, 95))
	}
	if out := os.Getenv("FAAS_TEST_SANDBOX_BENCH_OUT"); out != "" {
		raw, err := json.MarshalIndent(cases, "", "  ")
		if err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(out, raw, 0o644); err != nil {
			t.Fatal(err)
		}
	}
}

// benchPct is the nearest-rank percentile p of samples.
func benchPct(samples []int64, p int) int64 {
	s := slices.Clone(samples)
	slices.Sort(s)
	i := (p*len(s)+99)/100 - 1
	return s[max(i, 0)]
}
