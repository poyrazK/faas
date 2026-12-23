//go:build linux

package main

import (
	"context"
	"fmt"
	"log/slog"
	"os"
	"sync/atomic"

	"golang.org/x/sys/unix"

	"github.com/onebox-faas/faas/pkg/api"
)

// activeIssueSpool is the running spool, for the last flush before poweroff.
var activeIssueSpool atomic.Pointer[issueSpool]

// startIssueCapture prepares the hooks and the spool for an app with
// issue_capture: auto (ADR-20261223211542) and starts delivering events.
func startIssueCapture(m api.AppManifest, log *slog.Logger) error {
	if m.IssueCapture != api.IssueCaptureAuto {
		return nil
	}
	if err := writeIssueCaptureAssets(issueCaptureAssetDir); err != nil {
		return err
	}
	if err := mountIssueSpool(issueCaptureSpoolDir); err != nil {
		return err
	}
	wake, err := watchIssueSpool(issueCaptureSpoolDir)
	if err != nil {
		return err
	}
	spool := newIssueSpool(issueCaptureSpoolDir, sendTraceFrame, log)
	activeIssueSpool.Store(spool)
	go spool.run(context.Background(), wake)
	issueCaptureEnabled.Store(true)
	log.Info("automatic issue capture enabled")
	return nil
}

// mountIssueSpool gives the spool its own small tmpfs, so the kernel bounds
// how much memory and how many files a crashing app can put there. The app's
// processes may run as any user: they can create files but not list them or
// touch another user's.
func mountIssueSpool(dir string) error {
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return fmt.Errorf("mkdir issue spool: %w", err)
	}
	options := fmt.Sprintf("size=%d,nr_inodes=%d,mode=1733", api.IssueSpoolMaxBytes, api.IssueSpoolMaxInodes)
	if err := unix.Mount("tmpfs", dir, "tmpfs", unix.MS_NOSUID|unix.MS_NODEV|unix.MS_NOEXEC, options); err != nil {
		return fmt.Errorf("mount issue spool: %w", err)
	}
	return nil
}

// watchIssueSpool signals when a hook renames a finished event into place.
func watchIssueSpool(dir string) (<-chan struct{}, error) {
	fd, err := unix.InotifyInit1(unix.IN_CLOEXEC | unix.IN_NONBLOCK)
	if err != nil {
		return nil, fmt.Errorf("watch issue spool: %w", err)
	}
	file := os.NewFile(uintptr(fd), "issue-spool")
	if _, err := unix.InotifyAddWatch(fd, dir, unix.IN_MOVED_TO|unix.IN_ONLYDIR); err != nil {
		_ = file.Close()
		return nil, fmt.Errorf("watch issue spool: %w", err)
	}
	wake := make(chan struct{}, 1)
	go func() {
		defer func() { _ = file.Close() }()
		buf := make([]byte, 4096)
		for {
			if _, err := file.Read(buf); err != nil {
				return
			}
			select {
			case wake <- struct{}{}:
			default: // a pass is already due and will see this file
			}
		}
	}()
	return wake, nil
}

// flushIssueCapture delivers what is left before the VM powers off.
func flushIssueCapture() {
	spool := activeIssueSpool.Load()
	if spool == nil {
		return
	}
	ctx, cancel := context.WithTimeout(context.Background(), api.IssueSpoolFinalFlush)
	defer cancel()
	spool.drain(ctx)
}
