package vmmdgrpc

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/onebox-faas/faas/pkg/fcvm"
)

func TestSandboxReclaimGate(t *testing.T) {
	const mib = 1 << 20
	stat := func(t *testing.T, body string) {
		t.Helper()
		path := filepath.Join(t.TempDir(), "memory.stat")
		if body != "" {
			if err := os.WriteFile(path, []byte(body), 0o600); err != nil {
				t.Fatal(err)
			}
		}
		saved := tenantMemoryStatPath
		tenantMemoryStatPath = path
		t.Cleanup(func() { tenantMemoryStatPath = saved })
	}
	// 300 MiB charged: page cache (file, inactive_file) is not counted.
	const charged300 = "anon 209715200\nfile 943718400\nshmem 10485760\nfile_mapped 41943040\nzswap 52428800\ninactive_file 838860800\n"
	cases := []struct {
		name      string
		reclaim   bool
		watermark int
		ceilingMB int
		stat      string
		want      bool
	}{
		{"reclaim off never reclaims", false, 0, 1000, charged300, false},
		{"no watermark reclaims on every freeze", true, 0, 1000, charged300, true},
		{"below the watermark only pauses", true, 60, 1000, charged300, false},
		{"at the watermark reclaims", true, 30, 1000, charged300, true},
		{"above the watermark reclaims", true, 60, 400, charged300, true},
		{"an unreadable node reclaims", true, 60, 1000, "", true},
		{"a malformed stat reclaims", true, 60, 1000, "anon lots\nshmem 1\nfile_mapped 1\n", true},
		{"no ceiling reclaims", true, 60, 0, charged300, true},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			stat(t, tc.stat)
			s := (&Server{}).WithSandboxFreezeReclaim(tc.reclaim).WithSandboxReclaimWatermark(tc.watermark, tc.ceilingMB)
			if got := s.sandboxReclaimNow(); got != tc.want {
				t.Fatalf("sandboxReclaimNow = %v, want %v", got, tc.want)
			}
		})
	}
	stat(t, charged300)
	if got, ok := tenantChargedBytes(); !ok || got != 300*mib {
		t.Fatalf("tenantChargedBytes = %d, %v; want %d", got, ok, 300*mib)
	}
	// A kernel without zswap reports no zswap line.
	stat(t, "anon 1048576\nshmem 0\nfile_mapped 0\n")
	if got, ok := tenantChargedBytes(); !ok || got != mib {
		t.Fatalf("tenantChargedBytes without zswap = %d, %v", got, ok)
	}
}

// TestSandboxFinishGate: a freeze's leftover memory is compressed at the
// reclaim watermark, or at the fixed share of the ceiling without one.
func TestSandboxFinishGate(t *testing.T) {
	path := filepath.Join(t.TempDir(), "memory.stat")
	if err := os.WriteFile(path, []byte("anon 314572800\nshmem 0\nfile_mapped 0\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	saved := tenantMemoryStatPath
	tenantMemoryStatPath = path // 300 MiB charged
	t.Cleanup(func() { tenantMemoryStatPath = saved })
	for _, tc := range []struct {
		name                 string
		reclaim              bool
		watermark, ceilingMB int
		want                 bool
	}{
		{"reclaim off", false, 0, 300, false},
		{"empty node", true, 0, 1000, false},
		{"half full node", true, 0, 600, true},
		{"above the watermark", true, 20, 1000, true},
		{"below the watermark", true, 60, 600, false},
		{"no ceiling", true, 0, 0, true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			s := (&Server{}).WithSandboxFreezeReclaim(tc.reclaim).WithSandboxReclaimWatermark(tc.watermark, tc.ceilingMB)
			if got := s.sandboxFinishNow(); got != tc.want {
				t.Fatalf("sandboxFinishNow = %v, want %v", got, tc.want)
			}
		})
	}
}

// scriptedCompressor answers CompressFrozen with a scripted report.
type scriptedCompressor struct {
	rep    fcvm.FreezeReport
	frozen bool
	err    error
}

func (c scriptedCompressor) CompressFrozen(context.Context, string) (fcvm.FreezeReport, bool, error) {
	return c.rep, c.frozen, c.err
}

// A session frozen below the watermark is compressed again while a pass runs
// out of budget, is retried when busy, and is left alone once a pass finishes
// inside the budget, the session thawed or the compression failed.
func TestCompressFrozenOnce(t *testing.T) {
	failed := errors.New("reclaim: EIO")
	for _, tc := range []struct {
		name    string
		c       scriptedCompressor
		want    compressOutcome
		wantErr error
	}{
		{"finished inside the budget", scriptedCompressor{fcvm.FreezeReport{Reclaim: 300 * time.Millisecond}, true, nil}, compressDone, nil},
		{"ran out of budget", scriptedCompressor{fcvm.FreezeReport{Unfinished: true}, true, nil}, compressMore, nil},
		{"thawed meanwhile", scriptedCompressor{fcvm.FreezeReport{}, false, nil}, compressDone, nil},
		{"busy", scriptedCompressor{fcvm.FreezeReport{}, false, fmt.Errorf("compress: %w", fcvm.ErrInstanceBusy)}, compressRetry, nil},
		{"failed", scriptedCompressor{fcvm.FreezeReport{Unfinished: true}, true, failed}, compressDone, failed},
	} {
		t.Run(tc.name, func(t *testing.T) {
			got, err := compressFrozenOnce(context.Background(), tc.c, "sandbox-1")
			if got != tc.want || !errors.Is(err, tc.wantErr) {
				t.Fatalf("outcome %d, err %v; want %d, %v", got, err, tc.want, tc.wantErr)
			}
		})
	}
}

// TestSandboxFreezeOptionsDropCaches pins amendment 5's gate: the guest's
// cache is dropped only on a freeze that reclaims.
func TestSandboxFreezeOptionsDropCaches(t *testing.T) {
	for _, tc := range []struct {
		name          string
		reclaim, drop bool
		want          fcvm.FreezeOptions
	}{
		{name: "reclaim and drop", reclaim: true, drop: true, want: fcvm.FreezeOptions{Squeeze: true, Reclaim: true, DropCaches: true}},
		{name: "reclaim only", reclaim: true, want: fcvm.FreezeOptions{Squeeze: true, Reclaim: true}},
		{name: "drop without reclaim", drop: true},
		{name: "neither"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			s := (&Server{}).WithSandboxFreezeReclaim(tc.reclaim).WithSandboxFreezeDropCaches(tc.drop)
			if got := s.sandboxFreezeOptions(); got != tc.want {
				t.Fatalf("options = %+v, want %+v", got, tc.want)
			}
		})
	}
}

// compressingVMM counts its compression passes.
type compressingVMM struct {
	VmmdAPI
	passes int
}

func (v *compressingVMM) CompressFrozen(context.Context, string) (fcvm.FreezeReport, bool, error) {
	v.passes++
	return fcvm.FreezeReport{Unfinished: true}, true, nil
}

// TestCompressPassRunsOneAtATime (amendment 7): a session that finds
// another's pass running keeps its own pass and is told to look again.
func TestCompressPassRunsOneAtATime(t *testing.T) {
	vmm := &compressingVMM{}
	s := (&Server{vmm: vmm}).WithSandboxFreezeReclaim(true)
	act := &sandboxActivity{}
	act.compressPassesLeft.Store(2)
	s.compressing.Store(true)
	if !s.compressPass(t.Context(), "i", act) || vmm.passes != 0 || act.compressPassesLeft.Load() != 2 {
		t.Fatalf("while another pass runs: %d passes, %d left; want none run and 2 left", vmm.passes, act.compressPassesLeft.Load())
	}
	s.compressing.Store(false)
	if !s.compressPass(t.Context(), "i", act) || vmm.passes != 1 || act.compressPassesLeft.Load() != 1 || s.compressing.Load() {
		t.Fatalf("afterwards: %d passes, %d left, running %v; want 1, 1, false", vmm.passes, act.compressPassesLeft.Load(), s.compressing.Load())
	}
}
