package main

// Fork points (ADR-20261218140941 amendment 17). A fork's guest records the
// workspace it started with, so that `sandbox session transfer` can tell the
// fork's edits from its source's, however the fork was made: of a running or
// a paused session, by any client.
//
// Programs of the source run on in the fork, and may write between the
// capture and the scan here. Counting such a write as the source's would
// hide it from a transfer, so only files whose change time is before the
// capture are recorded. The others, and directories that may have lost a
// file since, are recorded as unknown: a transfer asks about those.

import (
	"context"
	"errors"
	"os"
	"path"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"sync/atomic"
	"syscall"
	"time"

	"github.com/google/uuid"

	"github.com/onebox-faas/faas/pkg/wsync"
)

const (
	// forkPointWait is how long a fork's start waits for its fork point; a
	// longer scan goes on beside the session's first commands.
	forkPointWait = 300 * time.Millisecond
	// forkPointTimeout ends a scan that takes too long; the fork then has no
	// fork point.
	forkPointTimeout = 30 * time.Second
	// forkPointMaxEntries and forkPointMaxBytes bound what a fork reads.
	forkPointMaxEntries = 50_000
	forkPointMaxBytes   = 2 << 30
	// forkPointRecordBytes bounds a fork point file read back.
	forkPointRecordBytes = wsync.MaxForkPoints * forkPointMaxEntries * 512
	// forkPointMarkAge is how old a client's mark may be to answer for the
	// workspace at the capture.
	forkPointMarkAge = 30 * time.Second
	// forkPointMargin is more than a restored guest runs before its resume
	// hook reads the clock.
	forkPointMargin = time.Second
)

// clockBeforeRestore is the wall clock, in Unix nanoseconds, that the last
// restore's resume hook found: the capture's, and what the guest ran since.
var clockBeforeRestore atomic.Int64

// lastProgramExit is the wall clock, in Unix nanoseconds, at which PID 1
// last reaped a process.
var lastProgramExit atomic.Int64

// noteRestoreClock keeps the clock a restore is about to step to host. The
// host waits a few seconds for the whole resume hook, and a restored guest
// is slow until its memory is read back, so this does no more than that.
func noteRestoreClock(before time.Time, host int64) {
	// Files written from now on are dated host or later.
	clockBeforeRestore.Store(min(before.UnixNano(), host-1))
}

// captureClock answers a time the capture was not before.
func captureClock() (time.Time, bool) { return captureClockIn("/proc") }

// captureClockIn is less forkPointMargin when a program that could write ran
// before the resume hook: it, or the parent that reaped it, runs still or was
// reaped by PID 1 since.
func captureClockIn(proc string) (time.Time, bool) {
	ns := clockBeforeRestore.Load()
	if ns == 0 {
		return time.Time{}, false
	}
	clock := time.Unix(0, ns)
	// The exits are read last, for a program that ends during the scan.
	if otherProcesses(proc) || lastProgramExit.Load() > ns {
		clock = clock.Add(-forkPointMargin)
	}
	return clock, true
}

// otherProcesses reports whether anything but this process and the kernel's
// threads runs. It reads only what the kernel keeps: a program's command line
// is in its own memory, which a restored guest may have to fetch from the
// snapshot's disk.
func otherProcesses(proc string) bool {
	entries, err := os.ReadDir(proc) //nolint:forbidigo // procfs
	if err != nil {
		return true
	}
	// Backwards: programs mostly come after the kernel's threads.
	for _, e := range slices.Backward(entries) {
		pid, err := strconv.Atoi(e.Name())
		if err != nil || pid == os.Getpid() {
			continue
		}
		stat, err := os.ReadFile(filepath.Join(proc, e.Name(), "stat")) //nolint:forbidigo // procfs
		if errors.Is(err, os.ErrNotExist) || errors.Is(err, syscall.ESRCH) {
			continue
		}
		if err != nil || !kernelThread(string(stat)) {
			return true
		}
	}
	return false
}

// kernelThread reads the flags in a /proc/<pid>/stat line.
func kernelThread(stat string) bool {
	const pfKthread = 0x00200000 // PF_KTHREAD in linux/sched.h
	// The name before the last parenthesis may hold anything.
	fields := strings.Fields(stat[strings.LastIndexByte(stat, ')')+1:])
	if len(fields) < 7 {
		return false
	}
	flags, err := strconv.ParseUint(fields[6], 10, 64)
	return err == nil && flags&pfKthread != 0
}

// startForkPoint records the workspace as source's at the capture, and
// returns once it is recorded or forkPointWait passed.
func (s *sandboxServer) startForkPoint(source string) {
	captured, ok := s.captureClock()
	if !ok {
		return
	}
	done := make(chan struct{})
	go func() {
		defer close(done)
		ctx, cancel := context.WithTimeout(context.Background(), forkPointTimeout)
		defer cancel()
		start := time.Now()
		files, touched, err := s.recordForkPoint(ctx, source, captured)
		if err != nil {
			s.log.Warn("sandbox: no fork point", "err", err)
			return
		}
		s.log.Info("sandbox: fork point", "files", files, "touched", touched, "took", time.Since(start))
	}()
	select {
	case <-done:
	case <-time.After(forkPointWait):
	}
}

func (s *sandboxServer) recordForkPoint(ctx context.Context, source string, captured time.Time) (files, touched int, err error) {
	root, err := os.OpenRoot(s.workspace)
	if err != nil {
		return 0, 0, err
	}
	defer func() { _ = root.Close() }()
	lines, err := wsync.RootIgnore(root, ".")
	if err != nil {
		return 0, 0, err
	}
	matcher, err := wsync.NewMatcher(lines)
	if err != nil {
		return 0, 0, err
	}
	if reserved := s.syncReserved("."); reserved != "" {
		matcher.Reserve(reserved)
	}
	var listed, unknownDirs []string
	moved, altered := map[string]bool{}, map[string]bool{}
	res, err := wsync.Scan(ctx, root, ".", wsync.ScanOptions{Matcher: matcher, Cache: s.syncCache, ReadIgnoreFiles: true, Dirs: true,
		Limits: wsync.ScanLimits{MaxEntries: forkPointMaxEntries, MaxBytes: forkPointMaxBytes},
		// Listing is quick, so this mostly runs before the fork's commands
		// do. A file they change or delete later is then known to have been.
		Walked: func(files, dirs []string) {
			listed = files
			for _, d := range dirs {
				changed, renamed := wsync.DirChanged(root, d, captured)
				if changed {
					unknownDirs = append(unknownDirs, d)
				}
				altered[d] = changed
				moved[d] = renamed && d != "." || moved[path.Dir(d)]
			}
		}})
	if err != nil {
		return 0, 0, err
	}
	if len(unknownDirs) > forkPointMaxEntries {
		return 0, 0, wsync.ErrScanLimit
	}
	same, _ := wsync.UntouchedSince(root, res.Entries, captured)
	same = slices.DeleteFunc(same, func(e wsync.Entry) bool { return moved[path.Dir(e.Path)] })
	known := wsync.NewIndex(same)
	empty := slices.DeleteFunc(res.Dirs.List(), func(p string) bool { return res.Dirs[p] || moved[p] || altered[p] })

	limits := wsync.RecordLimits{Entries: forkPointMaxEntries, Bytes: forkPointRecordBytes}
	points := wsync.DecodeRecords(readForkPointFile(root, wsync.RecordFile), limits, nil)
	// A client marks the source just before it forks it (MarkFork). That is
	// also a state both had: it answers for the files not known here.
	if i := slices.IndexFunc(points, func(r wsync.Record) bool { return r.SandboxID == source }); i >= 0 {
		marked := wsync.NewIndex(points[i].Entries)
		for _, p := range listed {
			if _, ok := known[p]; ok {
				continue
			}
			if e, ok := marked[p]; ok {
				known[p] = e
				same = append(same, e)
			}
		}
		// A new mark also lists what was deleted since.
		if info, err := root.Lstat(path.Join(wsync.ForkRecordDir, wsync.RecordFile)); err == nil && info.ModTime().After(captured.Add(-forkPointMarkAge)) {
			for p, e := range marked {
				if _, ok := known[p]; !ok {
					known[p] = e
					same = append(same, e)
				}
			}
			unknownDirs = nil
			empty = slices.Compact(slices.Sorted(slices.Values(append(empty, points[i].Dirs...))))
		}
	}
	unknown := slices.DeleteFunc(listed, func(p string) bool { _, ok := known[p]; return ok })
	// The marks stay: another fork may hold the same one.
	points = wsync.KeepForkPoints(append([]wsync.Record{{ID: uuid.NewString(), SandboxID: source, At: s.now().UnixMilli(), Entries: same, Dirs: empty,
		Unknown: unknown, UnknownDirs: unknownDirs}}, points...))
	record, err := wsync.EncodeRecords(points)
	if err != nil {
		return 0, 0, err
	}
	texts, err := wsync.EncodeTexts(forkPointTexts(root, points))
	if err != nil {
		return 0, 0, err
	}
	// The texts first: a record without them only merges less.
	for _, f := range []struct {
		name string
		data []byte
		mode os.FileMode
	}{{wsync.RecordIgnoreFile, []byte(wsync.RecordIgnore), sandboxFileMode}, {wsync.TextsFile, texts, 0o600}, {wsync.RecordFile, record, sandboxFileMode}} {
		if err := s.writeForkPointFile(root, f.name, f.data, f.mode); err != nil {
			return 0, 0, err
		}
	}
	return len(same), len(unknown), nil
}

// forkPointTexts are the contents of the small text files the points list,
// the newest point's first, as far as there is room. Texts that no point
// lists any more are dropped, and files of secrets are left out.
func forkPointTexts(root *os.Root, points []wsync.Record) map[string][]byte {
	secret, live := map[string]bool{}, map[string]bool{}
	for _, r := range points {
		for _, e := range r.Entries {
			live[e.Hash] = true
			if wsync.SecretFile(e.Path) {
				secret[e.Hash] = true
			}
		}
	}
	var texts wsync.Texts
	for i := range points[0].Entries {
		e := &points[0].Entries[i]
		if !wsync.Mergeable(e) || secret[e.Hash] {
			continue
		}
		if data, ok := wsync.ReadEntry(root, *e); ok {
			texts.Add(e.Hash, data)
		}
	}
	for hash, data := range wsync.DecodeTexts(readForkPointFile(root, wsync.TextsFile)) {
		if live[hash] && !secret[hash] {
			texts.Add(hash, data)
		}
	}
	return texts.Map()
}

// readForkPointFile answers nothing for a file that is missing or too large:
// the session's user can write it.
func readForkPointFile(root *os.Root, name string) []byte {
	name = path.Join(wsync.ForkRecordDir, name)
	info, err := root.Stat(name)
	if err != nil || !info.Mode().IsRegular() || info.Size() > forkPointRecordBytes {
		return nil
	}
	data, err := root.ReadFile(name)
	if err != nil {
		return nil
	}
	return data
}

func (s *sandboxServer) writeForkPointFile(root *os.Root, name string, data []byte, mode os.FileMode) error {
	if err := s.mkdirAll(root, wsync.ForkRecordDir); err != nil {
		return err
	}
	name = path.Join(wsync.ForkRecordDir, name)
	tmp := name + "." + uuid.NewString()
	err := root.WriteFile(tmp, data, mode)
	if err == nil {
		err = s.chown(root, tmp)
	}
	if err == nil {
		err = root.Rename(tmp, name)
	}
	if err != nil {
		_ = root.Remove(tmp)
	}
	return err
}
