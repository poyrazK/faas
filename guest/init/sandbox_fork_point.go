package main

// Fork points (ADR-20261218140941 amendment 17). A fork's guest records the
// workspace it started with, so that `sandbox session transfer` can tell the
// fork's edits from its source's, however the fork was made: of a running or
// a paused session, by any client.
//
// Programs of the source run on in the fork, and may write between the
// capture and the scan here. Counting such a write as the source's would
// hide it from a transfer, so only files whose change time is before the
// capture are recorded.

import (
	"context"
	"errors"
	"os"
	"path"
	"path/filepath"
	"slices"
	"strconv"
	"sync/atomic"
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
	// forkPointMargin is more than a restored guest runs before its resume
	// hook reads the clock.
	forkPointMargin = time.Second
)

// clockBeforeRestore is the wall clock, in Unix nanoseconds, that the last
// restore's resume hook found: the capture's, and what the guest ran since.
var clockBeforeRestore atomic.Int64

// noteRestoreClock keeps the clock a restore is about to step to host.
func noteRestoreClock(before time.Time, host int64) {
	// Files written from now on are dated host or later.
	clockBeforeRestore.Store(min(before.UnixNano(), host-1))
}

// captureClock answers a time the capture was not before, less a margin when
// a program that could write meanwhile runs.
func captureClock() (time.Time, bool) {
	ns := clockBeforeRestore.Load()
	if ns == 0 {
		return time.Time{}, false
	}
	at := time.Unix(0, ns)
	if otherProcesses("/proc") {
		at = at.Add(-forkPointMargin)
	}
	return at, true
}

// otherProcesses reports whether anything but this process and the kernel's
// threads, which have no command line, runs.
func otherProcesses(proc string) bool {
	entries, err := os.ReadDir(proc) //nolint:forbidigo // procfs
	if err != nil {
		return true
	}
	for _, e := range entries {
		pid, err := strconv.Atoi(e.Name())
		if err != nil || pid == os.Getpid() {
			continue
		}
		cmdline, err := os.ReadFile(filepath.Join(proc, e.Name(), "cmdline")) //nolint:forbidigo // procfs
		if errors.Is(err, os.ErrNotExist) {
			continue
		}
		if err != nil || len(cmdline) > 0 {
			return true
		}
	}
	return false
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
	res, err := wsync.Scan(ctx, root, ".", wsync.ScanOptions{Matcher: matcher, Cache: s.syncCache, ReadIgnoreFiles: true, Dirs: true,
		Limits: wsync.ScanLimits{MaxEntries: forkPointMaxEntries, MaxBytes: forkPointMaxBytes}})
	if err != nil {
		return 0, 0, err
	}
	same, changed := wsync.UntouchedSince(root, res.Entries, captured)

	points := wsync.DecodeRecords(readForkPointFile(root, wsync.RecordFile), forkPointRecordBytes)
	// A client marks the source just before it forks it (MarkFork). That is
	// also a state both had: it answers for the files not known here, and
	// this point replaces it.
	older := func(r wsync.Record) bool { return r.SandboxID == source }
	if i := slices.IndexFunc(points, older); i >= 0 {
		marked := wsync.NewIndex(points[i].Entries)
		for _, p := range changed {
			if e, ok := marked[p]; ok {
				same = append(same, e)
			}
		}
	}
	points = slices.DeleteFunc(points, older)
	points = append([]wsync.Record{{ID: uuid.NewString(), SandboxID: source, At: s.now().UnixMilli(), Entries: same,
		Dirs: wsync.DirsUntouchedSince(root, res.Dirs, captured)}}, points...)
	points = points[:min(len(points), wsync.MaxForkPoints)]
	record, err := wsync.EncodeRecords(points)
	if err != nil {
		return 0, 0, err
	}
	texts, err := wsync.EncodeTexts(forkPointTexts(root, same))
	if err != nil {
		return 0, 0, err
	}
	// The texts first: a record without them only merges less.
	for _, f := range []struct {
		name string
		data []byte
	}{{wsync.TextsFile, texts}, {wsync.RecordFile, record}} {
		if err := s.writeForkPointFile(root, f.name, f.data); err != nil {
			return 0, 0, err
		}
	}
	return len(same), len(changed), nil
}

// forkPointTexts are the contents of the small text files recorded, then of
// earlier points' as far as there is room.
func forkPointTexts(root *os.Root, entries []wsync.Entry) map[string][]byte {
	var texts wsync.Texts
	for i := range entries {
		if !wsync.Mergeable(&entries[i]) {
			continue
		}
		if data, ok := wsync.ReadEntry(root, entries[i]); ok {
			texts.Add(entries[i].Hash, data)
		}
	}
	for hash, data := range wsync.DecodeTexts(readForkPointFile(root, wsync.TextsFile)) {
		texts.Add(hash, data)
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

func (s *sandboxServer) writeForkPointFile(root *os.Root, name string, data []byte) error {
	if err := s.mkdirAll(root, wsync.ForkRecordDir); err != nil {
		return err
	}
	name = path.Join(wsync.ForkRecordDir, name)
	tmp := name + "." + uuid.NewString()
	err := root.WriteFile(tmp, data, sandboxFileMode)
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
