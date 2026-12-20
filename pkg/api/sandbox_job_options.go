package api

import (
	"fmt"
	"regexp"
	"strings"
	"unicode"
)

type SandboxJobConcurrency struct {
	Group               string `json:"group" jsonschema:"One active job per account and group"`
	Policy              string `json:"policy,omitempty" jsonschema:"Busy group policy: reject (default), cancel_in_progress, queue (FIFO) or latest_only"`
	QueueTimeoutSeconds int    `json:"queue_timeout_seconds,omitempty" jsonschema:"How long to wait for a busy group, in seconds. Default 300, maximum 3600."`
	CancelInProgress    bool   `json:"cancel_in_progress,omitempty" jsonschema:"Request cancellation of the current job and wait for teardown before admission"`
}

const (
	SandboxJobReject           = "reject"
	SandboxJobCancelInProgress = "cancel_in_progress"
	SandboxJobQueueFIFO        = "queue"
	SandboxJobLatestOnly       = "latest_only"
	SandboxJobPhaseWaiting     = "waiting"
	CodeSandboxJobQueueTimeout = "sandbox_job_queue_timeout"
)

func (c SandboxJobConcurrency) BusyPolicy() string {
	if c.Policy != "" {
		return c.Policy
	}
	if c.CancelInProgress {
		return SandboxJobCancelInProgress
	}
	return SandboxJobReject
}

func (c SandboxJobConcurrency) Waits() bool {
	return c.Policy == SandboxJobQueueFIFO || c.Policy == SandboxJobLatestOnly
}

type SandboxJobCache struct {
	Key   string   `json:"key" jsonschema:"Static key or a key containing one lockfile expression such as npm-${hashFiles(package-lock.json)}"`
	Paths []string `json:"paths" jsonschema:"Non-overlapping dependency directories relative to the source directory"`
}

const (
	SandboxJobCacheHit         = "hit"
	SandboxJobCacheMiss        = "miss"
	SandboxJobCacheUnavailable = "unavailable"
	CodeSandboxJobGroupBusy    = "sandbox_job_group_busy"
)

type SandboxJobCacheResult struct {
	Path      string `json:"path"`
	Status    string `json:"status"`
	Bytes     int64  `json:"bytes,omitempty"`
	RestoreMS int64  `json:"restore_ms"`
	Saved     bool   `json:"saved,omitempty"`
	SaveMS    int64  `json:"save_ms,omitempty"`
}

var jobLockFile = regexp.MustCompile(`\$\{hashFiles\(([^(){}*?\[\]]+)\)\}`)

// LockFile returns an exact file name, never a glob or shell expression.
func (c SandboxJobCache) LockFile() string {
	if m := jobLockFile.FindStringSubmatch(c.Key); m != nil {
		return m[1]
	}
	return ""
}

func (r CreateSandboxJobRequest) validateJobOptions() *Problem {
	if p := r.validateAssertions(); p != nil {
		return p
	}
	if r.OutputFile != "" && (!validCachePath(r.OutputFile) || len(r.Secrets) > 0) {
		return ErrValidation("output_file must be a source-relative path on a job without secret references")
	}
	if r.JUnitFile != "" && (!validCachePath(r.JUnitFile) || len(r.Secrets) > 0 || r.JUnitFile == r.OutputFile) {
		return ErrValidation("junit_file must be a separate source-relative XML path on a job without secret references")
	}
	if r.TestGate != nil {
		if r.JUnitFile == "" {
			return ErrValidation("test_gate requires junit_file")
		}
		if prob := r.TestGate.validate(); prob != nil {
			return prob
		}
	}
	if c := r.Concurrency; c != nil {
		switch c.BusyPolicy() {
		case SandboxJobReject, SandboxJobCancelInProgress, SandboxJobQueueFIFO, SandboxJobLatestOnly:
		default:
			return ErrValidation("unknown concurrency.policy")
		}
		if c.CancelInProgress && c.BusyPolicy() != SandboxJobCancelInProgress {
			return ErrValidation("cancel_in_progress conflicts with concurrency.policy")
		}
		if c.QueueTimeoutSeconds < 0 || c.QueueTimeoutSeconds > SandboxJobQueueTimeoutMaxSec || c.QueueTimeoutSeconds != 0 && !c.Waits() {
			return ErrValidation("queue_timeout_seconds requires queue or latest_only and must be between 1 and 3600 when set")
		}
		if c.Group == "" || len(c.Group) > SandboxJobGroupMaxBytes || strings.ContainsFunc(c.Group, func(ch rune) bool { return unicode.IsSpace(ch) || unicode.IsControl(ch) }) {
			return ErrValidation(fmt.Sprintf("concurrency.group must contain 1 to %d bytes without whitespace or control characters", SandboxJobGroupMaxBytes))
		}
	}
	if r.Cache == nil {
		return nil
	}
	if len(r.Cache) == 0 || len(r.Secrets) > 0 {
		return ErrValidation("cache requires at least one entry and cannot be combined with job secrets")
	}
	var dirs []string
	for _, c := range r.Cache {
		if len(c.Paths) == 0 || strings.TrimSpace(c.Key) == "" || len(c.Key) > SandboxJobCacheKeyMaxBytes || strings.ContainsFunc(c.Key, unicode.IsControl) {
			return ErrValidation(fmt.Sprintf("each cache requires paths and a key of 1 to %d bytes", SandboxJobCacheKeyMaxBytes))
		}
		if strings.Contains(c.Key, "${") && (strings.Count(c.Key, "${") != 1 || !validCachePath(c.LockFile())) {
			return ErrValidation("a cache key may contain one ${hashFiles(relative/path)} expression")
		}
		for _, dir := range c.Paths {
			if !validCachePath(dir) {
				return ErrValidation("cache paths must be directories relative to the source without home expansion")
			}
			for _, prior := range dirs {
				if dir == prior || strings.HasPrefix(dir, prior+"/") || strings.HasPrefix(prior, dir+"/") {
					return ErrValidation("cache directories must not overlap")
				}
			}
			dirs = append(dirs, dir)
			if len(dirs) > SandboxJobCachePathsMax {
				return ErrValidation(fmt.Sprintf("cache accepts at most %d directories in total", SandboxJobCachePathsMax))
			}
		}
	}
	return nil
}

func validCachePath(dir string) bool {
	return validJobArtifact(dir) && !strings.HasPrefix(dir, "~") && !strings.Contains(dir, "\\")
}
