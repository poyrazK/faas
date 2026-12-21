// adr: 20261124075005 amendment 24 — a sandbox task keeps the last
// SandboxTaskStderrMaxBytes of standard error, from a rune's first byte, and
// says when earlier standard error was dropped.

package fcvm

import (
	"strings"
	"testing"
	"time"
	"unicode/utf8"

	"github.com/onebox-faas/faas/pkg/api"
)

func TestKeepStderrTail(t *testing.T) {
	var kept []byte
	var cut bool
	// Several frames, together past the cap, with two-byte runes where the
	// cut lands.
	frames := []string{strings.Repeat("a", 1500), strings.Repeat("é", 400), "gregale-desktop: why\n"}
	for _, f := range frames {
		kept, cut = keepStderrTail(kept, []byte(f), cut)
	}
	if !cut || len(kept) > api.SandboxTaskStderrMaxBytes || !utf8.Valid(kept) || !strings.HasSuffix(string(kept), "gregale-desktop: why\n") {
		t.Fatalf("kept %d bytes, cut %v, valid %v", len(kept), cut, utf8.Valid(kept))
	}
	if kept, cut = keepStderrTail(nil, []byte("short"), false); string(kept) != "short" || cut {
		t.Fatalf("a short stderr: %q %v", kept, cut)
	}
}

// A task keeps the end of a long stderr apart from its output.
func TestRunSandboxTaskKeepsTheEndOfStderr(t *testing.T) {
	vmm := &browserGuestVMM{fakeVMM: &fakeVMM{}, stderr: strings.Repeat("noise\n", 1000) + "gregale-browser: failed\n", exitCode: 1}
	m := newTestManager(&fakeInputRunner{}, vmm)
	if _, err := m.WakeSandbox(t.Context(), browserWake("sbx-err")); err != nil {
		t.Fatalf("WakeSandbox: %v", err)
	}
	t.Cleanup(func() { _ = m.Destroy(t.Context(), "sbx-err") })
	res, err := m.RunSandboxTask(t.Context(), "sbx-err", "sbx-sbx-err", []string{"gregale-browser", "fetch"}, time.Minute, 64<<10)
	if err != nil || res.ExitCode != 1 || !res.StderrCut || len(res.Stderr) != api.SandboxTaskStderrMaxBytes ||
		!strings.HasSuffix(string(res.Stderr), "gregale-browser: failed\n") || res.Truncated || len(res.Output) != 0 {
		t.Fatalf("task = exit %d cut %v stderr %d bytes truncated %v, %v", res.ExitCode, res.StderrCut, len(res.Stderr), res.Truncated, err)
	}
}
