package imaged

import (
	"bytes"
	"os"
	"path/filepath"
	"syscall"
	"testing"

	"github.com/onebox-faas/faas/pkg/state"
)

func TestScanStagingCopyPreservesSparseExt4(t *testing.T) {
	layer := make([]byte, 8<<20)
	copy(layer[4096:], "app")
	stream := &scanTestStream{Reader: bytes.NewReader(layer)}
	h := newTestHandler(t)
	dir, cleanup, err := h.stageScanExt4(t.Context(), scanStreamBackend{stream: stream},
		state.App{Slug: "web"}, state.Deployment{ID: "dep"})
	if err != nil {
		t.Fatal(err)
	}
	defer cleanup()
	path := filepath.Join(dir, "rootfs.ext4")
	info, err := os.Stat(path)
	if err != nil {
		t.Fatal(err)
	}
	if allocated := info.Sys().(*syscall.Stat_t).Blocks * 512; allocated > 1<<20 {
		t.Fatalf("staged scan allocated %d bytes for one page", allocated)
	}
	if got, err := os.ReadFile(path); err != nil || !bytes.Equal(got, layer) {
		t.Fatalf("staged scan differs from source: %v", err)
	}
}
