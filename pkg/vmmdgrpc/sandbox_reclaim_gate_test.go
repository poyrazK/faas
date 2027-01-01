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

// frozenSession is a frozen VM that records how it was thawed.
type frozenSession struct {
	VmmdAPI
	thaw fcvm.ThawOptions
}

func (v *frozenSession) AwaitFrozen(context.Context, string) (bool, error) { return true, nil }

func (v *frozenSession) CompressFrozen(context.Context, string) (fcvm.FreezeReport, bool, error) {
	return fcvm.FreezeReport{}, true, nil
}

func (v *frozenSession) ThawWith(_ context.Context, _ string, opts fcvm.ThawOptions) error {
	v.thaw = opts
	return nil
}

// TestSandboxReadBackRoom (amendment 8): a thaw may read memory back only
// after an extra compression pass, and only up to the node's stop for new
// sessions.
func TestSandboxReadBackRoom(t *testing.T) {
	saved := tenantMemoryStatPath
	t.Cleanup(func() { tenantMemoryStatPath = saved })
	path := filepath.Join(t.TempDir(), "memory.stat")
	if err := os.WriteFile(path, []byte("anon 314572800\nshmem 0\nfile_mapped 0\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	for _, tc := range []struct {
		name       string
		reclaim    bool
		ceilingMB  int
		unreadable bool
		passes     int32
		wantMB     int64
	}{
		{"half full node", true, 500, false, 1, 150},
		{"no extra pass ran", true, 500, false, 0, 0},
		{"node at the stop for new sessions", true, 333, false, 1, 0},
		{"no ceiling", true, 0, false, 1, 0},
		{"unreadable node", true, 500, true, 1, 0},
		{"reclaim off", false, 500, false, 1, 0},
	} {
		t.Run(tc.name, func(t *testing.T) {
			tenantMemoryStatPath = path // 300 MiB charged
			if tc.unreadable {
				tenantMemoryStatPath = path + ".missing"
			}
			vmm := &frozenSession{}
			s := (&Server{vmm: vmm}).WithSandboxFreezeReclaim(tc.reclaim).WithSandboxReclaimWatermark(0, tc.ceilingMB)
			act := &sandboxActivity{thawed: make(chan struct{}, 1)}
			act.compressPassesLeft.Store(tc.passes)
			s.compressPass(t.Context(), "i", act)
			if err := s.thawSandbox(t.Context(), "i", act); err != nil {
				t.Fatal(err)
			}
			if got := vmm.thaw.ReadBackRoom >> 20; got != tc.wantMB {
				t.Fatalf("read-back room %d MB, want %d", got, tc.wantMB)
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
