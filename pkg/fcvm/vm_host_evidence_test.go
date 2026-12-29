package fcvm

import (
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
)

func TestReadVMHostEvidence(t *testing.T) {
	proc, scope := t.TempDir(), t.TempDir()
	write := func(path, text string) {
		t.Helper()
		if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(path, []byte(text), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	// Fields 4 to 52 of proc(5)'s stat, numbered, so a wrong index shows.
	rest := "4 5 6 7 8 9 10 11 12 13 14 15 16 17 18 19 20 21 22 23 24 25 26 27 28 29 30 31 32 33 34 35 36 37 38 39 40 41 42"
	task := filepath.Join(proc, "70", "task")
	write(filepath.Join(task, "70", "stat"), "70 (firecracker) D "+rest)
	write(filepath.Join(task, "70", "status"), "Name:\tfirecracker\nvoluntary_ctxt_switches:\t120\nnonvoluntary_ctxt_switches:\t3\n")
	write(filepath.Join(task, "70", "stack"), "[<0>] balance_dirty_pages+0x1a/0x9f0\n[<0>] xfs_file_write_iter+0x2/0x40 [xfs]\n")
	write(filepath.Join(task, "71", "stat"), "71 (fc_vcpu 0) (x) R "+rest)
	write(filepath.Join(task, "72", "stat"), "") // gone
	write(filepath.Join(scope, "cgroup.procs"), "70\n")
	write(filepath.Join(scope, "cpu.stat"), "usage_usec 5\nnr_throttled 2\n")
	write(filepath.Join(scope, "memory.stat"), "anon 1992\nfile 40\nfile_dirty 7\nfile_writeback 1\nkernel 9\nslab 3\n")

	got := readVMHostEvidence(proc, scope)
	want := VMHostEvidence{
		Threads: []string{
			"firecracker state=D utime=14 stime=15 cpu=39 voluntary=120 nonvoluntary=3 stack=balance_dirty_pages < xfs_file_write_iter",
			"fc_vcpu 0) (x state=R utime=14 stime=15 cpu=39 stack=unreadable",
		},
		Cgroup: []string{"cpu.stat: usage_usec 5 nr_throttled 2", "memory.stat: anon 1992 file 40 file_dirty 7 file_writeback 1 kernel 9"},
	}
	if !reflect.DeepEqual(got, want) {
		t.Errorf("evidence\n got %q\nwant %q", got, want)
	}

	write(filepath.Join(task, "70", "stack"), strings.Repeat("[<0>] f+0x1/0x2\n", 40))
	if n := strings.Count(readVMHostEvidence(proc, scope).Threads[0], "f <") + 1; n != vmEvidenceMaxFrames {
		t.Errorf("%d stack frames, want %d", n, vmEvidenceMaxFrames)
	}
	if got := readVMHostEvidence(proc, filepath.Join(scope, "gone")); got.Threads != nil || got.Cgroup != nil {
		t.Errorf("evidence of a VM that is gone = %q", got)
	}
}

func TestSandboxHostEvidenceOnlyForLiveSessions(t *testing.T) {
	m := &Manager{live: map[string]*Instance{"app": {}}}
	for _, id := range []string{"app", "gone"} {
		if _, ok := m.SandboxHostEvidence(id); ok {
			t.Errorf("read evidence of %q, which is no session's VM", id)
		}
	}
}
