package fcvm

import (
	"os"
	"path/filepath"
	"strconv"
	"strings"
)

// What the host can see of a VM whose guest went silent. A session's guest
// stopped answering for three minutes on prod (2026-12-29) and its console
// showed nothing. The vCPU threads tell a guest that sleeps (kvm_vcpu_block,
// CPU ticks still) from one that spins (ticks grow) and one whose vCPU
// stopped (futex_do_wait), and Firecracker's own thread shows whether the
// host holds it up. A paused VM's threads all wait on a futex: read a VM
// only while a hold fences its pause.

const (
	// vmEvidenceMaxThreads and vmEvidenceMaxFrames bound one log line. A
	// session VM has one Firecracker process of a few threads.
	vmEvidenceMaxThreads = 32
	vmEvidenceMaxFrames  = 16
)

// vmEvidenceCgroupFiles are the scope's files logged whole, by log key.
var vmEvidenceCgroupFiles = []string{"cpu.stat", "cpu.max", "cpu.pressure", "memory.current", "memory.high", "memory.events",
	"memory.pressure", "io.pressure", "io.stat", "cgroup.events"}

// vmEvidenceMemoryStats are the memory.stat fields logged, in bytes.
var vmEvidenceMemoryStats = []string{"anon", "file", "file_dirty", "file_writeback", "kernel"}

// VMHostEvidence is one reading of a VM's host threads and cgroup. It holds
// no guest data: thread names, kernel function names and counters.
type VMHostEvidence struct {
	// Threads has one line per host thread: its name, state, CPU ticks, last
	// CPU, context switches and kernel stack, innermost function first.
	Threads []string
	// Cgroup has the scope's files as "file: contents" on one line each.
	Cgroup []string
}

// SandboxHostEvidence reads what the host sees of a live session's VM. It
// asks neither the guest nor Firecracker, so a hung VM cannot block it. It
// reports false for an instance that is not a live session's.
func (m *Manager) SandboxHostEvidence(instance string) (VMHostEvidence, bool) {
	m.mu.Lock()
	inst := m.live[instance]
	m.mu.Unlock()
	if inst == nil || inst.SandboxID == "" {
		return VMHostEvidence{}, false
	}
	return readVMHostEvidence("/proc", vmCgroupScope(inst.Lease)), true
}

// readVMHostEvidence reads the scope's files and the threads of its
// processes. What it cannot read is left out: part of a reading still helps.
func readVMHostEvidence(proc, scope string) VMHostEvidence {
	var ev VMHostEvidence
	for _, name := range vmEvidenceCgroupFiles {
		if text := oneLine(filepath.Join(scope, name)); text != "" {
			ev.Cgroup = append(ev.Cgroup, name+": "+text)
		}
	}
	if stat, err := readCgroupStat(scope); err == nil {
		fields := make([]string, 0, len(vmEvidenceMemoryStats))
		for _, k := range vmEvidenceMemoryStats {
			fields = append(fields, k+" "+strconv.FormatInt(stat[k], 10))
		}
		ev.Cgroup = append(ev.Cgroup, "memory.stat: "+strings.Join(fields, " "))
	}
	for _, pid := range strings.Fields(oneLine(filepath.Join(scope, "cgroup.procs"))) {
		tasks, _ := filepath.Glob(filepath.Join(proc, pid, "task", "[0-9]*"))
		for _, task := range tasks {
			if len(ev.Threads) == vmEvidenceMaxThreads {
				return ev
			}
			if line := threadEvidence(task); line != "" {
				ev.Threads = append(ev.Threads, line)
			}
		}
	}
	return ev
}

// threadEvidence renders one /proc/<pid>/task/<tid>, or "" once it is gone.
func threadEvidence(task string) string {
	// "tid (name) state ppid ...": the name may hold spaces and parentheses.
	stat := oneLine(filepath.Join(task, "stat"))
	open, end := strings.Index(stat, "("), strings.LastIndex(stat, ")")
	if open < 0 || end < open {
		return ""
	}
	f := strings.Fields(stat[end+1:]) // f[0] is proc(5)'s field 3
	if len(f) < 37 {
		return ""
	}
	line := stat[open+1:end] + " state=" + f[0] + " utime=" + f[11] + " stime=" + f[12] + " cpu=" + f[36]
	//nolint:forbidigo // procfs of vmmd's own VM process
	status, _ := os.ReadFile(filepath.Join(task, "status"))
	for _, l := range strings.Split(string(status), "\n") {
		if k, v, ok := strings.Cut(l, ":"); ok && strings.HasSuffix(k, "voluntary_ctxt_switches") {
			line += " " + strings.TrimSuffix(k, "_ctxt_switches") + "=" + strings.TrimSpace(v)
		}
	}
	return line + " stack=" + kernelStack(filepath.Join(task, "stack"))
}

// kernelStack renders a /proc stack ("[<0>] name+0x1/0x2 [module]" a line)
// as "name < name", innermost first. A thread running in user space or in
// the guest has an empty one.
func kernelStack(path string) string {
	//nolint:forbidigo // procfs of vmmd's own VM process
	raw, err := os.ReadFile(path)
	if err != nil {
		return "unreadable"
	}
	var frames []string
	for _, l := range strings.Split(string(raw), "\n") {
		_, l, _ = strings.Cut(l, "] ")
		name, _, _ := strings.Cut(l, "+")
		if name = strings.TrimSpace(name); name == "" {
			continue
		}
		if len(frames) == vmEvidenceMaxFrames {
			break
		}
		frames = append(frames, name)
	}
	return strings.Join(frames, " < ")
}

// oneLine reads a small procfs or cgroup file with its whitespace, newlines
// included, folded to single spaces; "" when it cannot be read.
func oneLine(path string) string {
	//nolint:forbidigo // procfs and vmmd's own cgroup scope
	raw, err := os.ReadFile(path)
	if err != nil {
		return ""
	}
	return strings.Join(strings.Fields(string(raw)), " ")
}
