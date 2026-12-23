package api

import (
	"fmt"
	"time"
)

// issue_capture values an app declares (ADR-20261223211542). Empty means the
// app never chose: an app created before the feature stays uncaptured.
const (
	IssueCaptureAuto = "auto"
	IssueCaptureOff  = "off"
)

// ValidateIssueCapture rejects an unknown issue_capture value.
func ValidateIssueCapture(value string) error {
	switch value {
	case "", IssueCaptureAuto, IssueCaptureOff:
		return nil
	}
	return fmt.Errorf("issue_capture %q must be %s or %s", value, IssueCaptureAuto, IssueCaptureOff)
}

// Guest issue spool bounds. The capture hooks write events into a small tmpfs
// that guest-init empties, so a process that crashes in a loop can fill at
// most that much guest memory. guest-init tries each event a few times and
// then drops it: the spool holds recent failures, not a durable queue.
const (
	IssueSpoolMaxBytes   = 4 << 20
	IssueSpoolMaxInodes  = 256
	IssueSpoolAttempts   = 6
	IssueSpoolRetryFirst = time.Second
	IssueSpoolRetryMax   = 15 * time.Second
	// IssueSpoolFinalFlush bounds the last delivery before the VM powers
	// off, so the error that ended the app is kept.
	IssueSpoolFinalFlush = 2 * time.Second
)
