package journeys

import (
	"context"
	"os"
	"os/exec"
	"syscall"
	"testing"
	"time"
)

// Sandbox framework adapters (ADR-20261027090013 §12, rollout step 10 part
// five): a seller's agent framework drives a live session through one of
// Gregale's adapter packages. For each adapter the journey runs its live
// smoke program (`make sandbox-adapters-smoke ADAPTERS=<adapter>`), which
// opens a session, drives the framework's own calls through the adapter
// (commands, files, workspace archives, resume, a private preview port) and
// closes the session:
//
//   - langchain-gregale, openai-agents-gregale, acp-gregale and
//     harbor-gregale and verifiers-gregale (Python);
//   - @gregale/deepagents-sandbox, @gregale/mastra-sandbox and
//     @gregale/acp-sandbox (TypeScript; skipped where node or npm is missing).
//
// It skips where sandbox sessions are not offered, as TestSandboxes does.
// The adapters install their pinned frameworks, so a run needs network
// access to PyPI and npm.

// sandboxAdapterWait bounds one adapter: dependency install, a session's
// create and ready, and the smoke's own calls.
const sandboxAdapterWait = 15 * time.Minute

func TestSandboxAdapters(t *testing.T) {
	tg := needs(t, tierFull, true)
	t.Parallel()
	j := &sandboxJourney{tg: tg, label: tg.slug("sbxa"), top: t}
	// One probe session answers whether sessions are offered here; it is
	// closed when the journey ends.
	j.create(t)
	if j.id == "" {
		t.Skip("sandbox sessions are not offered here")
	}
	for _, a := range []struct {
		name  string
		tools []string
	}{
		{"langchain-gregale", []string{"python3"}},
		{"openai-agents-gregale", []string{"python3"}},
		{"acp-gregale", []string{"python3"}},
		{"harbor-gregale", []string{"python3"}},
		{"verifiers-gregale", []string{"python3"}},
		{"deepagents-sandbox", []string{"node", "npm"}},
		{"mastra-sandbox", []string{"node", "npm"}},
		{"acp-sandbox", []string{"node", "npm"}},
	} {
		t.Run(a.name, func(t *testing.T) {
			for _, tool := range a.tools {
				if _, err := exec.LookPath(tool); err != nil {
					t.Skipf("%s is not installed here", tool)
				}
			}
			j.runAdapterSmoke(t, a.name)
		})
	}
}

// runAdapterSmoke runs one adapter's live smoke from the repository root
// with the journey's key, and fails with its output when a check fails.
func (j *sandboxJourney) runAdapterSmoke(t *testing.T, adapter string) {
	t.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), sandboxAdapterWait)
	defer cancel()
	// go test runs in the package directory, tests/journeys.
	cmd := exec.CommandContext(ctx, "make", "--no-print-directory", "sandbox-adapters-smoke", "ADAPTERS="+adapter)
	cmd.Dir = "../.."
	// make's children (pip, npm, the smoke itself) share its process group,
	// so a timeout kills them all, and the smoke's own finally cannot keep
	// the pipe, and the test, waiting.
	cmd.SysProcAttr = &syscall.SysProcAttr{Setpgid: true}
	cmd.Cancel = func() error { return syscall.Kill(-cmd.Process.Pid, syscall.SIGKILL) }
	cmd.WaitDelay = 30 * time.Second
	cmd.Env = append(os.Environ(),
		"GREGALE_API_KEY="+j.key,
		"GREGALE_API_BASE="+j.tg.api,
		"GREGALE_SMOKE_LABEL="+j.label,
	)
	out, err := cmd.CombinedOutput()
	if err != nil {
		t.Fatalf("%s live smoke: %v\n%s", adapter, err, j.tg.redact(tail(string(out), 4000)))
	}
	t.Logf("%s live smoke:\n%s", adapter, j.tg.redact(tail(string(out), 2000)))
}
