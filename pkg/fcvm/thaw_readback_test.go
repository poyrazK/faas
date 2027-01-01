// adr: 20261205174347 amendment 8 — the read-back leaves a busy host's CPUs
// to its guests, stays within the node's room, and runs one at a time.
package fcvm

import (
	"log/slog"
	"os"
	"path/filepath"
	"strconv"
	"testing"
)

func TestReadBackWorkers(t *testing.T) {
	for _, tc := range []struct{ cpus, running, want int }{
		{16, 1, 7}, {64, 2, 8}, {16, 8, 4}, {16, 12, 2}, {16, 13, 0}, {16, 40, 0}, {4, 1, 0}, {1, 1, 0},
	} {
		if got := readBackWorkers(tc.cpus, tc.running); got != tc.want {
			t.Errorf("%d CPUs, %d running: %d workers, want %d", tc.cpus, tc.running, got, tc.want)
		}
	}
}

func TestRunningThreads(t *testing.T) {
	prev := loadavgPath
	t.Cleanup(func() { loadavgPath = prev })
	loadavgPath = filepath.Join(t.TempDir(), "loadavg")
	for raw, want := range map[string]int{"0.20 0.18 0.12 3/1400 11206\n": 3, "0.20 0.18\n": -1, "a b c d e\n": -1} {
		if err := os.WriteFile(loadavgPath, []byte(raw), 0o600); err != nil {
			t.Fatal(err)
		}
		if got, err := runningThreads(); (err != nil) != (want < 0) || err == nil && got != want {
			t.Errorf("%q: %d, %v, want %d", raw, got, err, want)
		}
	}
}

// readBackVMM counts the thaws that got as far as asking for the VM's pid;
// it has none, so nothing is read.
type readBackVMM struct {
	VMM
	asked int
}

func (v *readBackVMM) InstancePID(string) (int, bool) { v.asked++; return 0, false }

func TestReadBackStaysWithinTheRoom(t *testing.T) {
	prevRoot := cgroupRoot
	cgroupRoot = t.TempDir()
	t.Cleanup(func() { cgroupRoot = prevRoot })
	inst := &Instance{Lease: Lease{Instance: "s"}}
	scope := vmCgroupScope(inst.Lease)
	if err := os.MkdirAll(scope, 0o755); err != nil {
		t.Fatal(err)
	}
	const mb = 1 << 20
	for _, tc := range []struct {
		name          string
		swapped, room int64
		want          int
	}{
		{"fits", 700 * mb, 1000 * mb, 1},
		{"does not fit", 700 * mb, 699 * mb, 0},
		{"no room", 700 * mb, 0, 0},
		{"too small to be worth it", 100 * mb, 1000 * mb, 0},
	} {
		t.Run(tc.name, func(t *testing.T) {
			if err := os.WriteFile(filepath.Join(scope, "memory.swap.current"), []byte(strconv.FormatInt(tc.swapped, 10)), 0o600); err != nil {
				t.Fatal(err)
			}
			prev := loadavgPath
			t.Cleanup(func() { loadavgPath = prev })
			loadavgPath = filepath.Join(t.TempDir(), "loadavg")
			if err := os.WriteFile(loadavgPath, []byte("0 0 0 1/10 1\n"), 0o600); err != nil {
				t.Fatal(err)
			}
			vmm := &readBackVMM{}
			m := &Manager{vmm: vmm, log: slog.New(slog.DiscardHandler)}
			m.startReadBack(inst, tc.room)
			if vmm.asked != tc.want || m.readingBack.Load() {
				t.Fatalf("asked for the VM %d times, want %d; reading back %v", vmm.asked, tc.want, m.readingBack.Load())
			}
		})
	}
}
