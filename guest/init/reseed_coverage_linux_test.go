//go:build linux

package main

import (
	"debug/buildinfo"
	"maps"
	"os"
	"path/filepath"
	"runtime/debug"
	"slices"
	"strconv"
	"testing"
)

const reseedTestStamp = restoreReseedSocketEnv + "=/run/reseed.sock\x00"

func addReseedProcess(t testing.TB, proc string, pid int, exe, env string) string {
	t.Helper()
	dir := filepath.Join(proc, strconv.Itoa(pid))
	if err := os.Mkdir(dir, 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(exe, filepath.Join(dir, "exe")); err != nil {
		t.Fatal(err)
	}
	if env != "" {
		if err := os.WriteFile(filepath.Join(dir, "environ"), []byte(env), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	return dir
}

// adr: 20261109140000, 20261110170000 — sharing a scan must keep the two
// warnings independent, including on guests without a reseed barrier.
func TestScanReseedCoverage(t *testing.T) {
	proc := t.TempDir()
	addReseedProcess(t, proc, 1, "/init", reseedTestStamp)
	addReseedProcess(t, proc, 2, "/guest-init", reseedTestStamp)
	addReseedProcess(t, proc, 3, "/guest-init", reseedTestStamp)
	addReseedProcess(t, proc, 4, "/app/registered", "A=1\x00"+reseedTestStamp)
	addReseedProcess(t, proc, 5, "/app/opted-out", restoreReseedOptOutEnv+"=Off\x00"+reseedTestStamp)
	addReseedProcess(t, proc, 6, "/app/server", reseedTestStamp)
	addReseedProcess(t, proc, 7, "/app/unstamped", "OTHER="+reseedTestStamp)
	addReseedProcess(t, proc, 8, "/bin/sh", reseedTestStamp)
	addReseedProcess(t, proc, 9, "/usr/bin/python3", "") // unreadable environment
	addReseedProcess(t, proc, 10, "/usr/bin/node", reseedTestStamp)
	sidecar := addReseedProcess(t, proc, 11, "/usr/bin/bun", "")
	if err := os.Symlink("/sidecar", filepath.Join(sidecar, "root")); err != nil {
		t.Fatal(err)
	}
	barrier := newRestoreReseedBarrier(nil)
	barrier.clients[&restoreReseedClient{pid: 4}] = struct{}{}

	for _, b := range []*restoreReseedBarrier{barrier, nil} {
		reads := map[string]int{}
		readInfo := func(path string) (*buildinfo.BuildInfo, error) {
			pid := filepath.Base(filepath.Dir(path))
			reads[pid]++
			var module string
			switch pid {
			case "4":
				module = "go.mongodb.org/mongo-driver/v2"
			case "5":
				module = "github.com/rs/xid"
			case "6":
				module = "go.opentelemetry.io/otel/sdk"
			case "10": // a Go binary named node still has the Node label
				module = "go.opentelemetry.io/otel/sdk/trace"
			default:
				return nil, os.ErrNotExist
			}
			return &buildinfo.BuildInfo{Deps: []*debug.Module{{Path: module}}}, nil
		}
		got := scanReseedCoverage(proc, 2, b, readInfo)
		if !maps.Equal(reads, map[string]int{"4": 1, "5": 1, "6": 1, "8": 1, "10": 1}) {
			t.Errorf("build info reads = %v, want one per stamped workload", reads)
		}
		if !slices.Equal(got.goIDModules, []string{"github.com/rs/xid", "go.mongodb.org/mongo-driver", "go.opentelemetry.io/otel/sdk"}) {
			t.Errorf("Go ID modules = %v", got.goIDModules)
		}
		if b == nil {
			if got.unregistered != 0 || len(got.runtimes) != 0 {
				t.Errorf("coverage without a barrier = %+v", got)
			}
		} else if got.unregistered != 4 || !slices.Equal(got.runtimes, []string{"bun-sidecar", "go", "node", "python"}) {
			t.Errorf("coverage = %+v", got)
		}
	}
}

func TestScanReseedCoverageSkipsNodeLauncher(t *testing.T) {
	proc := t.TempDir()
	dir := addReseedProcess(t, proc, 10, "/usr/bin/node", "")
	if err := os.Symlink(proc, filepath.Join(dir, "cwd")); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "cmdline"), []byte("node\x00node_modules/npm/bin/npm-cli.js\x00start\x00"), 0o600); err != nil {
		t.Fatal(err)
	}
	got := scanReseedCoverage(proc, 2, newRestoreReseedBarrier(nil), buildinfo.ReadFile)
	if got.unregistered != 0 {
		t.Errorf("Node launcher reported as unregistered: %+v", got)
	}
}

// BenchmarkReseedCoverage measures only the two pre-ACK diagnostics.
// A synthetic proc tree points to this Go test executable for real build info.
func BenchmarkReseedCoverage(b *testing.B) {
	exe, err := os.Executable()
	if err != nil {
		b.Fatal(err)
	}
	for _, workers := range []int{1, 8} {
		b.Run("go-"+strconv.Itoa(workers), func(b *testing.B) {
			proc := b.TempDir()
			addReseedProcess(b, proc, 2, "/guest-init", "")
			for i := range workers {
				addReseedProcess(b, proc, 10+i, exe, reseedTestStamp)
			}
			barrier := newRestoreReseedBarrier(nil)
			b.ReportAllocs()
			for b.Loop() {
				got := scanReseedCoverage(proc, 2, barrier, buildinfo.ReadFile)
				if got.unregistered != workers {
					b.Fatalf("saw %d of %d Go workers", got.unregistered, workers)
				}
			}
		})
	}
}
