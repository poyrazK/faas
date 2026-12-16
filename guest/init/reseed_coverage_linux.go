//go:build linux

package main

import (
	"bytes"
	"debug/buildinfo"
	"os"
	"path/filepath"
	"strconv"
)

type reseedCoverage struct {
	unregistered int
	runtimes     []string
	goIDModules  []string
}

func resumeReseedCoverage() reseedCoverage {
	return scanReseedCoverage("/proc", os.Getpid(), activeRestoreReseedBarrier.Load(), buildinfo.ReadFile)
}

// Both warnings run before the resume ACK. Share the process list, environment
// and Go build info within this wake only. Processes can exit during the scan.
func scanReseedCoverage(procRoot string, self int, barrier *restoreReseedBarrier, readInfo func(string) (*buildinfo.BuildInfo, error)) reseedCoverage {
	entries, err := os.ReadDir(procRoot)
	if err != nil {
		return reseedCoverage{}
	}
	selfExe, _ := os.Readlink(filepath.Join(procRoot, strconv.Itoa(self), "exe"))
	var candidates []reseedCandidate
	found := map[string]bool{}
	for _, e := range entries {
		pid, err := strconv.Atoi(e.Name())
		if err != nil || pid == self || pid == 1 {
			continue
		}
		dir := filepath.Join(procRoot, e.Name())
		exePath := filepath.Join(dir, "exe")
		exe, err := os.Readlink(exePath)
		if err != nil {
			continue
		}
		runtime := reseedRuntimeForExe(exe)
		if exe == selfExe && runtime == "" {
			continue
		}
		stamped, optedOut := reseedProcessEnv(dir)
		// Only stamped workloads count as Go processes. ID libraries can
		// repeat values even in registered or opted-out processes, and even
		// when the guest has no reseed barrier (ADR-20261110170000).
		if stamped && exe != selfExe {
			if info, err := readInfo(exePath); err == nil {
				if runtime == "" {
					runtime = "go"
				}
				for _, dep := range info.Deps {
					if module := goIDLibrary(dep.Path); module != "" {
						found[module] = true
					}
				}
			}
		}
		if barrier == nil || runtime == "" {
			continue
		}
		c := reseedCandidate{pid: pid, exe: exe, runtime: runtime, optedOut: optedOut}
		// Only Node uses argv[1] to exclude package-manager launchers.
		if runtime == "node" {
			c.entry = reseedNodeEntry(dir)
		}
		if root, err := os.Readlink(filepath.Join(dir, "root")); err == nil && root != "/" {
			c.ownRoot = true
		}
		candidates = append(candidates, c)
	}
	coverage := reseedCoverage{goIDModules: sortedKeys(found)}
	if barrier != nil {
		coverage.unregistered, coverage.runtimes = unregisteredRuntimes(candidates, barrier.registeredPIDs())
	}
	return coverage
}

func reseedProcessEnv(dir string) (stamped, optedOut bool) {
	environ, err := os.ReadFile(filepath.Join(dir, "environ"))
	if err != nil {
		return false, false
	}
	for kv := range bytes.SplitSeq(environ, []byte{0}) {
		key, value, ok := bytes.Cut(kv, []byte("="))
		if !ok {
			continue
		}
		switch string(key) {
		case restoreReseedSocketEnv:
			stamped = true
		case restoreReseedOptOutEnv:
			if bytes.EqualFold(value, []byte("off")) {
				optedOut = true
			}
		}
	}
	return stamped, optedOut
}

func reseedNodeEntry(dir string) string {
	cmdline, err := os.ReadFile(filepath.Join(dir, "cmdline"))
	if err != nil {
		return ""
	}
	args := bytes.SplitN(bytes.TrimRight(cmdline, "\x00"), []byte{0}, 3)
	if len(args) < 2 {
		return ""
	}
	entry := string(args[1])
	if !filepath.IsAbs(entry) {
		if cwd, err := os.Readlink(filepath.Join(dir, "cwd")); err == nil {
			entry = filepath.Join(cwd, entry)
		}
	}
	if real, err := filepath.EvalSymlinks(entry); err == nil {
		return real
	}
	return entry
}
