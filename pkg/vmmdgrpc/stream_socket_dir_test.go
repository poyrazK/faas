package vmmdgrpc

import (
	"fmt"
	"os"
	"testing"
)

// TestMain gives root bridges a socket directory of the test binary's own.
// Tests never bind or unlink in /var/run/faas/stream: where vmmd runs (the
// control plane's build runner) it exists and the test user cannot write it,
// so the stale-socket remove failed with EACCES instead of ENOENT.
func TestMain(m *testing.M) {
	dir, err := os.MkdirTemp("", "vmmdgrpc-stream-")
	if err != nil {
		fmt.Fprintln(os.Stderr, "stream bridge socket directory:", err)
		os.Exit(1)
	}
	streamBridgeSocketDirectory = dir
	code := m.Run()
	_ = os.RemoveAll(dir)
	os.Exit(code)
}
