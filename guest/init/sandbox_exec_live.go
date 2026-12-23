package main

import (
	"context"
	"errors"
	"io"
	"math"
	"os"
	"path/filepath"
	"strconv"
	"strings"

	"github.com/onebox-faas/faas/pkg/api"
	"golang.org/x/sys/unix"
)

// WithHandle holds the original Linux pidfd across the scan. If the leader
// exited (even if PID 1 already reaped it and its number was reused), the
// pidfd is readable or hung up. Never fall back to trusting a numeric PID.
func (p *execProcess) liveStats(ctx context.Context) (*api.SandboxCommandLiveStats, error) {
	var sample *api.SandboxCommandLiveStats
	var sampleErr error
	proc := p.cmd.Process
	err := proc.WithHandle(func(handle uintptr) {
		sample, sampleErr = sampleProcessGroup(ctx, "/proc", proc.Pid, 1024)
		fds := []unix.PollFd{{Fd: int32(handle), Events: unix.POLLIN}}
		n, err := unix.Poll(fds, 0)
		for errors.Is(err, unix.EINTR) && ctx.Err() == nil {
			n, err = unix.Poll(fds, 0)
		}
		if err != nil {
			sample, sampleErr = nil, err
		} else if n != 0 {
			sample, sampleErr = nil, os.ErrProcessDone
		}
	})
	if err != nil {
		return nil, err
	}
	return sample, sampleErr
}

// Read the leader first so even a truncated scan includes it. Readdirnames
// bounds the work before sorting or allocating for a large process table.
func sampleProcessGroup(ctx context.Context, root string, leader, limit int) (*api.SandboxCommandLiveStats, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	var sample api.SandboxCommandLiveStats
	if !addProcessStat(root, leader, leader, &sample) || sample.ProcessCount != 1 {
		return nil, errors.New("missing process group leader")
	}
	//nolint:forbidigo // fixed guest procfs directory
	dir, err := os.Open(root)
	if err != nil {
		sample.Partial = true
		return &sample, nil
	}
	defer func() { _ = dir.Close() }()
	names, err := dir.Readdirnames(limit + 1)
	sample.Partial = len(names) > limit || (err != nil && !errors.Is(err, io.EOF))
	for _, name := range names[:min(limit, len(names))] {
		if err := ctx.Err(); err != nil {
			return nil, err
		}
		pid, err := strconv.Atoi(name)
		if err != nil || pid <= 0 || pid == leader {
			continue
		}
		// An entry can disappear before we know which group it belonged to.
		if !addProcessStat(root, pid, leader, &sample) {
			sample.Partial = true
		}
	}
	return &sample, nil
}

// addProcessStat returns false for indeterminate entries. Ignore other
// groups and dead members, and never add waited-for child CPU a second time.
func addProcessStat(root string, pid, group int, out *api.SandboxCommandLiveStats) bool {
	id := strconv.Itoa(pid)
	//nolint:forbidigo // fixed guest procfs path and a numeric PID
	f, err := os.Open(filepath.Join(root, id, "stat"))
	if err != nil {
		return false
	}
	defer func() { _ = f.Close() }()
	const maxStatBytes = 4096
	data, err := io.ReadAll(io.LimitReader(f, maxStatBytes+1))
	if err != nil || len(data) > maxStatBytes {
		return false
	}
	// Field 2 (comm) can contain spaces, newlines and closing parentheses.
	line := string(data)
	end := strings.LastIndexByte(line, ')')
	if end < 0 || !strings.HasPrefix(line, id+" (") {
		return false
	}
	fields := strings.Fields(line[end+1:]) // starts at field 3, state
	if len(fields) < 22 {
		return false
	}
	pgrp, err := strconv.Atoi(fields[2])
	if err != nil {
		return false
	}
	if pgrp != group || fields[0] == "Z" || fields[0] == "X" || fields[0] == "x" {
		return true
	}
	// Linux /proc stat fields 14 and 15 are in USER_HZ (100 on the
	// guest's amd64 and arm64 targets). Field 24 is in resident pages.
	const msPerTick = 10
	pageBytes := int64(os.Getpagesize())
	user, errU := strconv.ParseInt(fields[11], 10, 64)
	system, errS := strconv.ParseInt(fields[12], 10, 64)
	rss, errR := strconv.ParseInt(fields[21], 10, 64)
	if errU != nil || errS != nil || errR != nil || user < 0 || system < 0 || rss < 0 ||
		user > (math.MaxInt64-out.CPUUserMillis)/msPerTick || system > (math.MaxInt64-out.CPUSystemMillis)/msPerTick ||
		rss > (math.MaxInt64-out.RSSBytes)/pageBytes {
		return false
	}
	out.ProcessCount++
	out.CPUUserMillis += user * msPerTick
	out.CPUSystemMillis += system * msPerTick
	out.RSSBytes += rss * pageBytes
	return true
}
