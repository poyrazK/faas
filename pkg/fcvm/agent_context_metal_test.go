//go:build metal

// adr: 20261027090019 — rollout step 4: an agent run cold-boots with its
// context version's source and dependency images as read-only drives under
// an overlay at /work. Writes never reach the images, and two runs on one
// version do not see each other's writes. A package image
// (ADR-20261218233807 §2) is mounted read-only at /context.
package fcvm

import (
	"context"
	"log/slog"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/onebox-faas/faas/pkg/agentcontextimage"
	"github.com/onebox-faas/faas/pkg/agentrunproto"
	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/wire"
)

// metalContextImage assembles a context image the way builderd does,
// ownership pass included, from name → content.
func metalContextImage(t *testing.T, label string, files map[string]string) string {
	t.Helper()
	dir := t.TempDir()
	for name, body := range files {
		p := filepath.Join(dir, name)
		if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(p, []byte(body), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	image := filepath.Join(t.TempDir(), label+".ext4")
	if _, err := agentcontextimage.Assemble(context.Background(), wire.ExecRunner{}, dir, image, label); err != nil {
		t.Fatalf("assemble %s: %v", label, err)
	}
	return image
}

func TestMetalAgentRunContext(t *testing.T) {
	kernel := os.Getenv("FAAS_TEST_KERNEL")
	base := os.Getenv("FAAS_TEST_AGENT_RUN_BASE")
	if kernel == "" || base == "" {
		t.Skip("set FAAS_TEST_KERNEL and FAAS_TEST_AGENT_RUN_BASE (an agent-base ext4 with this checkout's guest-init)")
	}
	withCgroupRootAt(t, "/sys/fs/cgroup")
	m := NewManager(wire.ExecRunner{}, newMetalVMM(t, 120*time.Second), Paths{Kernel: kernel}, os.Getenv("FAAS_TEST_FC_VERSION"), slog.Default(), nil)
	layer := agentRunLayer(t)
	src := metalContextImage(t, "context-src", map[string]string{"README.md": "hello context\n", "src/app.js": "console.log(1)\n"})
	deps := metalContextImage(t, "context-deps", map[string]string{"node_modules/left/index.js": "module.exports = 1\n"})
	pkg := metalContextImage(t, "context-pkg", map[string]string{"INDEX.md": "# Context docs@1\n", "guide/a.md": "read me\n"})
	before := map[string][32]byte{src: fileSHA256(t, src), deps: fileSHA256(t, deps), pkg: fileSHA256(t, pkg)}
	ctx := context.Background()

	run := func(t *testing.T, id, depsKey, script string, pkgKey ...string) string {
		t.Helper()
		pkgImage := ""
		if len(pkgKey) == 1 {
			pkgImage = pkgKey[0]
		}
		inst, err := m.WakeAgentRun(ctx, AgentRunWakeRequest{Instance: id, AccountID: "acct-agent-context", Plan: api.PlanPro,
			BaseKey: base, LayerKey: layer, ContextSrcKey: src, ContextDepsKey: depsKey, ContextPkgKey: pkgImage, VcpuCount: 1, MemSizeMiB: 1024, CPUMillicores: 1000})
		if err != nil {
			t.Fatalf("wake %s: %v", id, err)
		}
		t.Cleanup(func() { _ = m.Destroy(context.Background(), id) })
		if inst.Method != WakeColdBoot {
			t.Fatalf("wake %s: method %s, a context run must cold boot", id, inst.Method)
		}
		req := agentrunproto.Request{Version: agentrunproto.Version, RunID: id, Command: []string{"sh", "-c", script},
			Context:    &agentrunproto.Context{Deps: depsKey != "", Packages: pkgImage != ""},
			TimeoutSec: 60, MaxLogBytes: 1 << 20, MaxResultBytes: 64 << 10, MaxOutputFiles: 8, MaxOutputBytes: 1 << 20}
		result, _, err := m.RunAgent(ctx, id, req, nil, nil)
		if err != nil {
			t.Fatalf("run %s: %v", id, err)
		}
		if result.Status != agentrunproto.StatusSucceeded {
			t.Fatalf("run %s: status %s exit %d failure %q\nstdout %s\nstderr %s", id, result.Status, result.ExitCode, result.FailureCode, result.Stdout, result.Stderr)
		}
		if live := m.LiveCount(); live != 0 {
			t.Fatalf("run %s left %d live VMs", id, live)
		}
		return string(result.Stdout)
	}

	// The first run sees source over dependencies as its own files, edits
	// them, and cannot write to the images' own mounts.
	first := run(t, "agent-context-a", deps, `set -e
echo "cwd=$(pwd) readme=$(cat README.md) dep=$(cat node_modules/left/index.js)"
echo "owner=$(stat -c %u README.md)/$(stat -c %u node_modules/left/index.js)/$(stat -c %u src)"
for d in src deps; do
  if touch /run/gregale/context/$d/x 2>/dev/null; then echo "image $d is writable"; exit 9; fi
done
echo changed > README.md
echo mine > a.txt
rm src/app.js
echo extra > node_modules/left/extra.js
echo "after=$(cat README.md) app=$(test -e src/app.js && echo kept || echo gone)"`)
	for _, want := range []string{"cwd=/work", "readme=hello context", "dep=module.exports = 1", "owner=1000/1000/1000", "after=changed", "app=gone"} {
		if !strings.Contains(first, want) {
			t.Errorf("first run lacks %q:\n%s", want, first)
		}
	}

	// A second run on the same images starts from the version, not from
	// the first run's writes.
	second := run(t, "agent-context-b", deps, `echo "readme=$(cat README.md) app=$(cat src/app.js)"
echo "a=$(test -e a.txt && echo seen || echo absent) extra=$(test -e node_modules/left/extra.js && echo seen || echo absent)"`)
	for _, want := range []string{"readme=hello context", "app=console.log(1)", "a=absent", "extra=absent"} {
		if !strings.Contains(second, want) {
			t.Errorf("second run lacks %q:\n%s", want, second)
		}
	}

	// A version without dependencies attaches the source image alone.
	alone := run(t, "agent-context-src-only", "", `echo "readme=$(cat README.md) deps=$(test -e node_modules && echo seen || echo absent)"
echo ok > b.txt && echo "write=ok"`)
	for _, want := range []string{"readme=hello context", "deps=absent", "write=ok"} {
		if !strings.Contains(alone, want) {
			t.Errorf("source-only run lacks %q:\n%s", want, alone)
		}
	}

	// The package image is the last drive, with or without a dependency
	// image before it: readable at /context, not writable, nothing runs.
	for id, depsKey := range map[string]string{"agent-context-pkg": deps, "agent-context-pkg-no-deps": ""} {
		out := run(t, id, depsKey, `echo "index=$(cat /context/INDEX.md) guide=$(cat /context/guide/a.md) readme=$(cat README.md)"
if touch /context/x 2>/dev/null; then echo "context is writable"; exit 9; fi
grep -q ' /context ext4 ro,nosuid,nodev,noexec' /proc/mounts && echo "mount=ok"`, pkg)
		for _, want := range []string{"index=# Context docs@1", "guide=read me", "readme=hello context", "mount=ok"} {
			if !strings.Contains(out, want) {
				t.Errorf("%s lacks %q:\n%s", id, want, out)
			}
		}
	}

	for image, sum := range before {
		if got := fileSHA256(t, image); got != sum {
			t.Errorf("%s changed under the runs: %x, was %x", filepath.Base(image), got, sum)
		}
	}
}
