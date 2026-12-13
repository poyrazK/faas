//go:build linux

package main

import (
	"context"
	"log/slog"
	"os"
	"path/filepath"
	"runtime"
	"strconv"
	"sync"
	"testing"
	"time"

	"github.com/onebox-faas/faas/pkg/appresourceproto"
)

func TestResourceSlotFoldsSamples(t *testing.T) {
	t0 := time.Unix(1000, 0)
	var s resourceSlot
	s.observe(t0, 100<<20, 1_000_000)
	s.observe(t0.Add(time.Second), 300<<20, 1_500_000) // 500 ms of CPU in 1 s
	s.observe(t0.Add(2*time.Second), 200<<20, 1_600_000)
	w, ok := s.take(t0.Add(5 * time.Second))
	if !ok {
		t.Fatal("slot dropped")
	}
	want := resourceSlotWire{Samples: 3, MemStartMB: 100, MemPeakMB: 300, MemEndMB: 200, CPUUsec: 600_000, CPUPeakMillicores: 500, PeakAgeMS: 4000}
	if w != want {
		t.Fatalf("slot = %+v, want %+v", w, want)
	}
	// The next slot keeps the CPU counter, so its first sample has a rate.
	s.observe(t0.Add(6*time.Second), 200<<20, 1_850_000)
	w, ok = s.take(t0.Add(6 * time.Second))
	if !ok || w.CPUUsec != 250_000 || w.MemStartMB != 200 || w.CPUPeakMillicores != 62 {
		t.Fatalf("second slot = %+v ok=%v", w, ok)
	}
}

func TestResourceSlotSkipsIdleAndEmpty(t *testing.T) {
	var s resourceSlot
	if _, ok := s.take(time.Now()); ok {
		t.Fatal("empty slot sent")
	}
	t0 := time.Unix(1000, 0)
	s.observe(t0, 50<<20, 10)
	s.observe(t0.Add(time.Second), 50<<20, 10)
	if _, ok := s.take(t0.Add(2 * time.Second)); ok {
		t.Fatal("idle slot sent")
	}
}

func TestCgroupLimitReaders(t *testing.T) {
	dir := t.TempDir()
	write := func(name, body string) string {
		p := filepath.Join(dir, name)
		if err := os.WriteFile(p, []byte(body), 0o600); err != nil {
			t.Fatal(err)
		}
		return p
	}
	if got := readCgroupCPULimitMillicores(write("cpu.max", "50000 100000\n")); got != 500 {
		t.Fatalf("cpu.max = %d", got)
	}
	if got := readCgroupCPULimitMillicores(write("cpu.max", "max 100000\n")); got != 0 {
		t.Fatalf("unbounded cpu.max = %d", got)
	}
	if got := readCgroupMemoryLimitMB(write("memory.max", "268435456\n")); got != 256 {
		t.Fatalf("memory.max = %d", got)
	}
	if got := readCgroupMemoryLimitMB(write("memory.max", "max\n")); got != 0 {
		t.Fatalf("unbounded memory.max = %d", got)
	}
	got, err := readCgroupCPUUsec(write("cpu.stat", "usage_usec 4242\nuser_usec 4000\nsystem_usec 242\n"))
	if err != nil || got != 4242 {
		t.Fatalf("cpu.stat = %d %v", got, err)
	}
}

// A single-process app's leaf carries no limits of its own: the VM's memory
// and vCPUs are the limit.
func TestResourceSlotLimitsFallBackToTheVM(t *testing.T) {
	leaf := t.TempDir()
	meminfo := filepath.Join(t.TempDir(), "meminfo")
	if err := os.WriteFile(meminfo, []byte("MemTotal:        1015808 kB\nMemFree:  1 kB\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	old := resourceSlotMeminfo
	resourceSlotMeminfo = meminfo
	t.Cleanup(func() { resourceSlotMeminfo = old })
	for name, body := range map[string]string{"memory.max": "max\n", "cpu.max": "max 100000\n"} {
		if err := os.WriteFile(filepath.Join(leaf, name), []byte(body), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	mem, cpu := resourceSlotLimits(leaf)
	if mem != 992 || cpu != runtime.NumCPU()*1000 {
		t.Fatalf("limits = %d MB, %d millicores", mem, cpu)
	}
}

func TestRunResourceSlotsEmitsWithLimits(t *testing.T) {
	leaf := t.TempDir()
	for name, body := range map[string]string{
		"memory.current": "104857600\n", "memory.max": "536870912\n",
		"cpu.stat": "usage_usec 0\n", "cpu.max": "100000 100000\n",
	} {
		if err := os.WriteFile(filepath.Join(leaf, name), []byte(body), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	var mu sync.Mutex
	var cpu int64
	var got []resourceSlotWire
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan struct{})
	go func() {
		defer close(done)
		runResourceSlots(ctx, leaf, 5*time.Millisecond, 20*time.Millisecond, func() time.Time {
			mu.Lock()
			defer mu.Unlock()
			cpu += 1000
			_ = os.WriteFile(filepath.Join(leaf, "cpu.stat"), []byte("usage_usec "+strconv.FormatInt(cpu, 10)+"\n"), 0o600)
			return time.Now()
		}, func(w resourceSlotWire) error {
			mu.Lock()
			defer mu.Unlock()
			got = append(got, w)
			if len(got) == 2 {
				cancel()
			}
			return nil
		}, func(appresourceproto.Sample) error { return nil }, slog.Default())
	}()
	select {
	case <-done:
	case <-time.After(5 * time.Second):
		cancel()
		t.Fatal("no slots emitted")
	}
	mu.Lock()
	defer mu.Unlock()
	if got[0].MemLimitMB != 512 || got[0].CPULimitMillis != 1000 || got[0].MemPeakMB != 100 {
		t.Fatalf("slot = %+v", got[0])
	}
}

func TestRunResourceSlotsPublishesIdleAndResumedResources(t *testing.T) {
	for _, tc := range []struct {
		name            string
		firstSample     time.Duration
		lastSample      time.Duration
		lastMemoryBytes uint64
		lastCPUUsec     int
		cgroupLimit     string
		wantUsed        int
		wantIdleCPU     bool
		wantHistorical  bool
	}{
		{
			name:        "idle guest keeps reporting",
			firstSample: 9 * time.Millisecond, lastSample: 10 * time.Millisecond,
			lastMemoryBytes: 200 << 20, cgroupLimit: "max", lastCPUUsec: 10,
			wantUsed: 400, wantIdleCPU: true,
		},
		{
			name:        "resume reports the current sample rather than the old peak",
			firstSample: time.Millisecond, lastSample: 65 * time.Second,
			lastMemoryBytes: 100 << 20, cgroupLimit: "536870912", lastCPUUsec: 10,
			wantUsed: 100, wantHistorical: true,
		},
		{
			name:        "a pause shorter than the reporting slot still breaks CPU sampling",
			firstSample: 5 * time.Millisecond, lastSample: 10 * time.Millisecond,
			lastMemoryBytes: 100 << 20, cgroupLimit: "536870912", lastCPUUsec: 510,
			wantUsed: 100, wantHistorical: true,
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			leaf := t.TempDir()
			write := func(name, value string) {
				t.Helper()
				if err := os.WriteFile(filepath.Join(leaf, name), []byte(value), 0o600); err != nil {
					t.Fatal(err)
				}
			}
			write("memory.max", tc.cgroupLimit)
			write("cpu.stat", "usage_usec 10\n")
			write("meminfo", "MemTotal: 524288 kB\nMemAvailable: 114688 kB\n")
			old := resourceSlotMeminfo
			resourceSlotMeminfo = filepath.Join(leaf, "meminfo")
			t.Cleanup(func() { resourceSlotMeminfo = old })

			start := time.Unix(1000, 0)
			next := 0
			ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
			defer cancel()
			var live []appresourceproto.Sample
			var historical []resourceSlotWire
			runResourceSlots(ctx, leaf, time.Millisecond, 10*time.Millisecond, func() time.Time {
				switch next {
				case 0:
					next++
					return start
				case 1:
					next++
					write("memory.current", strconv.FormatUint(200<<20, 10))
					return start.Add(tc.firstSample)
				default:
					write("memory.current", strconv.FormatUint(tc.lastMemoryBytes, 10))
					write("cpu.stat", "usage_usec "+strconv.Itoa(tc.lastCPUUsec)+"\n")
					return start.Add(tc.lastSample)
				}
			}, func(w resourceSlotWire) error {
				historical = append(historical, w)
				return nil
			}, func(w appresourceproto.Sample) error {
				if tc.wantHistorical && len(historical) == 0 {
					t.Fatal("live sample sent before the historical peak")
				}
				live = append(live, w)
				cancel()
				return nil
			}, slog.Default())

			if len(live) != 1 || live[0].MemoryMB != tc.wantUsed || live[0].MemoryLimitMB != 512 {
				t.Fatalf("live samples = %+v, want %d MiB of 512 MiB", live, tc.wantUsed)
			}
			cpu := live[0].CPUPeakMillicores
			if tc.wantIdleCPU && (cpu == nil || *cpu != 0) {
				t.Fatalf("idle CPU = %v, want measured zero", cpu)
			}
			if !tc.wantIdleCPU && cpu != nil {
				t.Fatalf("CPU spanning a pause was reported: %d", *cpu)
			}
			if tc.wantHistorical {
				peakAgeMS := (tc.lastSample - tc.firstSample).Milliseconds()
				if len(historical) != 1 || historical[0].PeakAgeMS != peakAgeMS || historical[0].MemPeakMB != 200 {
					t.Fatalf("route analytics should retain the old peak: %+v", historical)
				}
			} else if len(historical) != 0 {
				t.Fatalf("idle readings should only reach the live feed: %+v", historical)
			}
		})
	}
}

func TestLiveAppResourceSampleLeavesLimitUnknownWithoutMemAvailable(t *testing.T) {
	path := filepath.Join(t.TempDir(), "meminfo")
	if err := os.WriteFile(path, []byte("MemTotal: 524288 kB\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	old := resourceSlotMeminfo
	resourceSlotMeminfo = path
	t.Cleanup(func() { resourceSlotMeminfo = old })
	if got := liveAppResourceSample(t.TempDir(), 100<<20, nil); got.MemoryMB != 100 || got.MemoryLimitMB != 0 {
		t.Fatalf("missing MemAvailable should leave the cgroup usage unbounded: %+v", got)
	}
}
