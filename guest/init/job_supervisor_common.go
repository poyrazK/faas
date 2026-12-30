// Package main — job-task supervisor wire types (issue #1184
// Workstream A / ADR-099).
//
// This file is build-tag-free: only the structs / constants / pure
// helpers that the linux file (job_supervisor_linux.go) and portable
// unit tests need. The child supervision / vsock / signal handling lives in the linux
// sibling; the type shapes mirror pkg/fcvm/job_vmm.go::JobManifest
// + JobExitPayload exactly so a wire-format drift would surface
// as a parse error on first cold boot.
//
// Mode priority at boot (decided in decideMode at
// main_linux.go:422): job > build > app. Job VMs carry
// /etc/faas/job.json AND /etc/faas/build.json is optional
// (never present on a job VM); build VMs never carry job.json;
// app VMs never carry job.json. So the precedence is "what file
// exists wins" — same pattern as the existing
// build.json-vs-app.json check.

package main

import (
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"os/exec"
	"strings"
	"syscall"
	"time"
)

// VsockJobExitPort is the AF_VSOCK port the job supervisor dials
// on the host to ship the terminal exit envelope. Matches
// pkg/fcvm/job_vmm.go::VsockJobExitPort (1026). The port number
// is the same as VsockCharacterizationPort. Job and characterization VMs are
// mutually exclusive, and the framed message type rejects cross-protocol data.
const VsockJobExitPort uint32 = 1026

// VsockJobExitMsgType is the wire-format discriminator for the
// job-exit envelope. Matches pkg/fcvm/job_vmm.go::VsockJobExitMsgType
// (=4). Distinct from VsockCharacterizationMsgType (=3) so a
// frame misrouted between the two channels is rejected at the
// host-side parse layer.
const VsockJobExitMsgType uint32 = 4

// Job mode reuses the app liveness port for host-initiated cancellation. The
// boot dispatcher returns into RunJob before it starts the app liveness
// listener, so the two protocols cannot coexist in one VM.
const (
	VsockJobControlPort     uint32 = 1028
	VsockJobCancelMsgType   uint32 = 5
	VsockJobStartMsgType    uint32 = 6
	VsockJobControlAckOK    byte   = 0
	VsockJobControlAckError byte   = 1
)

// JobStartGateTimeout bounds how long a cold-booted job may wait for the
// scheduler to publish its runtime identity and explicitly release execution.
const JobStartGateTimeout = 90 * time.Second

// VsockJobExitMaxBody caps the JSON body at 8 KiB. The exit
// envelope is tiny (exit_code + error_class + signal + lease_token
// + finished_at ≈ 200 bytes); 8 KiB is generous headroom. Oversize
// payloads are rejected rather than truncated into malformed JSON. Matches
// pkg/fcvm/job_vmm.go::VsockJobExitMaxBody.
const VsockJobExitMaxBody = 8 * 1024

// JobManifest is the JSON shape vmmd writes to drive1 at
// /etc/faas/job.json. The supervisor reads it during boot phase
// 2 (after overlay + pivot, same as the app supervisor reads
// app.json). Field names match the host-side
// pkg/fcvm.JobManifest 1:1 so a wire-format drift surfaces as a
// decode error on the first cold boot of any job.
//
// `kind` is always "job" — the discriminator decideMode uses to
// route to runJob instead of runApp. Present even though the file
// is named job.json so a unit test driving decideMode via
// testing/fstest.MapFS can rely on the same field as the build
// path (which checks build.json's "kind":"build").
type JobManifest struct {
	Kind                string            `json:"kind"`
	AccountID           string            `json:"account_id,omitempty"`
	RunID               string            `json:"run_id,omitempty"`
	TaskIndex           int               `json:"task_index,omitempty"`
	LeaseToken          string            `json:"lease_token,omitempty"`
	ImageRef            string            `json:"image_ref,omitempty"`
	Command             []string          `json:"command,omitempty"`
	Env                 map[string]string `json:"env,omitempty"`
	TaskTimeoutSec      int               `json:"task_timeout_s,omitempty"`
	StartHeld           bool              `json:"start_held,omitempty"`
	VsockJobExitPort    int               `json:"vsock_job_exit_port,omitempty"`
	VsockJobExitMsgType int               `json:"vsock_job_exit_msg_type,omitempty"`
	// Interactive mirrors pkg/fcvm/job_vmm.go::JobInteractive (ADR-1330).
	Interactive *JobInteractive `json:"interactive,omitempty"`
	// ImageProcess runs the command with the image's ENV, USER and WORKDIR;
	// User and Workdir override them. Mirrors pkg/fcvm/job_vmm.go (ADR-1790).
	ImageProcess bool   `json:"image_process,omitempty"`
	User         string `json:"user,omitempty"`
	Workdir      string `json:"workdir,omitempty"`
	// Volumes is how many named volumes the kernel command line lists for
	// the job (ADR-20261228093500 §4). Mirrors pkg/fcvm/job_vmm.go.
	Volumes int `json:"volumes,omitempty"`
}

// JobInteractive holds the command until one attached session arrives on the
// app-task session port within AttachTimeoutSec, then runs it with the
// session's terminal (TTY) or pipes as stdio.
type JobInteractive struct {
	TTY              bool `json:"tty,omitempty"`
	AttachTimeoutSec int  `json:"attach_timeout_s"`
}

// JobExitPayload is the JSON the supervisor writes via vsock STREAM
// at port 1026, msg_type 4 when the customer's command exits.
// Mirrors pkg/fcvm/job_vmm.go::JobExitPayload exactly — the wire
// format is the wire format (no separate DTO per transport).
//
// ErrorClass is the canonical mapped string the host's
// mapExitToTerminalStatus in pkg/sched/jobs.go reads; the
// canonical values are:
//
//	"succeeded"  // exit_code == 0
//	"failed"     // exit_code != 0 && < 128 → user_error in some flows
//	"timeout"    // exit_code == 124 (coreutils `timeout` sentinel)
//	"oom"        // exit_code == 137 (SIGKILL from kernel OOM-killer)
//	"cancelled"  // exit_code == 143 (SIGTERM, after 30s grace)
//	"infra"      // signal > 0 OR unknown error class
//
// Signal is the raw signal number from syscall.WaitStatus.Signal()
// if the process was killed by a signal, else 0.
// FinishedAtUnixNano is the wall-clock UnixNano at the moment
// the supervisor captured the exit (after the cmd.Wait() return).
type JobExitPayload struct {
	ExitCode           int32           `json:"exit_code"`
	ErrorClass         string          `json:"error_class"`
	Signal             int32           `json:"signal"`
	FinishedAtUnixNano int64           `json:"finished_at_unix_nano"`
	LeaseToken         string          `json:"lease_token,omitempty"`
	OutputManifest     json.RawMessage `json:"output_manifest,omitempty"`
}

const (
	JobManifestMaxBytes       = 16 * 1024 * 1024
	jobManifestMaxCommandArgs = 64
	jobManifestMaxEnvEntries  = 256
	jobManifestMaxEnvValue    = 32 * 1024
	jobManifestMaxTokenBytes  = 1024
	jobManifestMaxTimeoutSec  = 5400
)

func validateJobManifest(m JobManifest) error { //nolint:unused // called by the Linux guest supervisor.
	if m.Kind != "job" {
		return fmt.Errorf("kind=%q, want job", m.Kind)
	}
	if m.AccountID == "" || len(m.AccountID) > 128 || m.RunID == "" || len(m.RunID) > 128 || m.TaskIndex < 0 {
		return fmt.Errorf("invalid job identity")
	}
	if len(m.ImageRef) > 2048 {
		return fmt.Errorf("image_ref exceeds 2048 bytes")
	}
	if len(m.Command) == 0 || len(m.Command) > jobManifestMaxCommandArgs {
		return fmt.Errorf("command args=%d out of range", len(m.Command))
	}
	for i, arg := range m.Command {
		if (i == 0 && arg == "") || strings.IndexByte(arg, 0) >= 0 {
			return fmt.Errorf("invalid command arg %d", i)
		}
	}
	if m.TaskTimeoutSec <= 0 || m.TaskTimeoutSec > jobManifestMaxTimeoutSec {
		return fmt.Errorf("task_timeout_s=%d out of range", m.TaskTimeoutSec)
	}
	if len(m.LeaseToken) == 0 || len(m.LeaseToken) > jobManifestMaxTokenBytes {
		return fmt.Errorf("lease_token length=%d out of range", len(m.LeaseToken))
	}
	if m.VsockJobExitPort != int(VsockJobExitPort) || m.VsockJobExitMsgType != int(VsockJobExitMsgType) {
		return fmt.Errorf("invalid job-exit wire constants")
	}
	if len(m.Env) > jobManifestMaxEnvEntries {
		return fmt.Errorf("env entries=%d exceeds %d", len(m.Env), jobManifestMaxEnvEntries)
	}
	for key, value := range m.Env {
		if key == "" || len(key) > 128 || strings.ContainsAny(key, "=\x00") {
			return fmt.Errorf("invalid env key %q", key)
		}
		if len(value) > jobManifestMaxEnvValue || strings.IndexByte(value, 0) >= 0 {
			return fmt.Errorf("env value for %q is invalid or too large", key)
		}
	}
	return nil
}

// jobEnvBaseline are the env vars the supervisor ALWAYS sets
// (overriding any in m.Env) so the customer's command can identify
// itself for logging + observability. Matches the precedence
// rules in runAppWithEnv (systemEnv ⊕ job.Env ⊕ run.env_overrides,
// with systemEnv winning on conflict).
var jobEnvBaseline = map[string]string{ //nolint:unused // consumed by the Linux guest supervisor.
	"FAAS_JOB":          "1",
	"FAAS_RUNTIME_KIND": "job",
}

// buildEnvForJob merges os.Environ() with m.Env and selected secrets.
// Secrets take precedence over customer env, while the platform identity
// baseline always takes precedence over both.
//
// Returns the merged map converted to the []string form
// syscall.Exec wants (KEY=VAL pairs, no shell quoting needed
// because exec.Command takes the argv directly).
func buildEnvForJob(m JobManifest) []string { //nolint:unused // called by the Linux guest supervisor.
	return buildEnvForJobWithSecrets(m, nil)
}

func buildEnvForJobWithSecrets(m JobManifest, secrets map[string]string) []string {
	merged := make(map[string]string, len(os.Environ())+len(m.Env)+len(secrets)+len(jobEnvBaseline))
	for _, kv := range os.Environ() {
		if eq := strings.IndexByte(kv, '='); eq > 0 {
			merged[kv[:eq]] = kv[eq+1:]
		}
	}
	for k, v := range m.Env {
		merged[k] = v
	}
	for k, v := range secrets {
		merged[k] = v
	}
	// Build a merged slice preserving the contract: FAAS_JOB ⊕
	// FAAS_RUNTIME_KIND win over both layers. The customer-supplied
	// m.Env is intentionally NOT allowed to unset these.
	for k, v := range jobEnvBaseline {
		merged[k] = v
	}
	out := make([]string, 0, len(merged))
	for k, v := range merged {
		out = append(out, k+"="+v)
	}
	return out
}

// mapExitToErrorClass translates a (exit_code, signal) pair into
// the canonical wire-level error_class string. Mirrors
// pkg/sched/jobs.go::mapExitToTerminalStatus on the host side;
// drift between the two tables is a bug — a value the supervisor
// classifies as "timeout" but the host classifies as "failed" lands
// the task in the wrong terminal state and either spuriously
// retries or skips a legitimate retry.
//
// Mapping rules (in order):
//   - exit_code == 0 → "succeeded"
//   - signal > 0 → "infra" (process killed by signal; the signal
//     is in the payload's signal field for debugging)
//   - exit_code == 124 → "timeout" (coreutils `timeout` sentinel
//     — the supervisor fires SIGTERM at the task_timeout_s
//     deadline; if the process installs its own SIGTERM handler
//     and exits cleanly with that status, we still want the
//     scheduler to see "timeout" not "failed")
//   - exit_code == 137 → "oom" (kernel OOM-killer SIGKILL)
//   - exit_code == 143 → "cancelled" (SIGTERM, after 30s grace
//     from the supervisor's cancellation handler)
//   - exit_code in 129..159 → "infra" (signal-derived; the high
//     bit indicates signal death on POSIX)
//   - else → "failed" (any other non-zero exit)
//
// signal > 0 takes priority over the exit_code range because the
// POSIX exit code 128+N convention is what shells return for
// signal death; if the supervisor captured a signal, that's the
// authoritative story.
func mapExitToErrorClass(exitCode int32, signal int32) string { //nolint:unused // called by the Linux guest supervisor.
	if exitCode == 0 {
		return "succeeded"
	}
	if signal > 0 {
		return "infra"
	}
	switch exitCode {
	case 124:
		return "timeout"
	case 137:
		return "oom"
	case 143:
		return "cancelled"
	}
	if exitCode >= 129 && exitCode <= 159 {
		return "infra"
	}
	return "failed"
}

// jobStartFailure classifies an entrypoint that never started. A command
// that is missing or not executable is the customer's error, reported like a
// shell does (127 not found, 126 not executable) and classed "failed" so the
// task follows its own retry rules instead of dead-lettering as an
// infrastructure fault (prod hunt r62). dirErr is the result of checking the
// working directory: with SysProcAttr set, a failed chdir comes back as the
// same fork/exec ENOENT as a missing program, so a bad directory, like
// anything else, stays "infra".
func jobStartFailure(err, dirErr error) (int32, string) { //nolint:unused // called by the Linux guest supervisor.
	if dirErr != nil {
		return 126, "infra"
	}
	var lookup *exec.Error
	if errors.As(err, &lookup) {
		switch {
		case errors.Is(lookup.Err, exec.ErrNotFound), errors.Is(lookup.Err, fs.ErrNotExist):
			return 127, "failed"
		case errors.Is(lookup.Err, fs.ErrPermission):
			return 126, "failed"
		}
		return 126, "infra"
	}
	var pathErr *fs.PathError
	if errors.As(err, &pathErr) && pathErr.Op == "fork/exec" {
		switch {
		case errors.Is(pathErr.Err, syscall.ENOENT):
			return 127, "failed"
		case errors.Is(pathErr.Err, syscall.EACCES), errors.Is(pathErr.Err, syscall.ENOEXEC), errors.Is(pathErr.Err, syscall.EISDIR):
			return 126, "failed"
		}
	}
	return 126, "infra"
}

// jobStartHint explains the usual cause of a one-argument entrypoint that
// holds a shell line: the whole string was taken as a program name.
func jobStartHint(argv []string) string { //nolint:unused // called by the Linux guest supervisor.
	if len(argv) == 1 && strings.ContainsAny(argv[0], " \t;|&$") {
		return "the entrypoint is one argument holding a shell line; run it through a shell, e.g. --command '/bin/sh,-c,<line>'"
	}
	return ""
}

// jobManifestPath is the canonical location vmmd writes the
// per-task manifest to on drive1. Mirror of the literal in
// pkg/fcvm/job_vmm.go::stageJobManifest. Drift here is a parse
// error on first cold boot.
const jobManifestPath = "etc/faas/job.json" //nolint:unused // opened by the Linux guest supervisor.

// jobExitShipBudget is how long the supervisor retries its exit frame before
// powering off unacknowledged. It spans a vmmd restart whose successor
// re-binds the exit listener (vmmd restart adoption ADR, workload kinds); a
// healthy host acknowledges the first attempt.
const jobExitShipBudget = 60 * time.Second

// jobExitMinAttempts keeps the three attempts guest-init always made, even on
// a clock that jumps.
const jobExitMinAttempts = 3

// jobExitBackoff is the wait after failed attempt i: 100 ms doubling to 2 s.
func jobExitBackoff(i int) time.Duration {
	d := 100 * time.Millisecond
	for ; i > 0 && d < 2*time.Second; i-- {
		d *= 2
	}
	return min(d, 2*time.Second)
}

// retryJobExit runs attempt until it succeeds or the next try would start
// after budget. It returns the number of attempts made and the last error.
func retryJobExit(budget time.Duration, now func() time.Time, sleep func(time.Duration), attempt func(i int) error) (int, error) {
	start := now()
	var err error
	for i := 0; ; i++ {
		if err = attempt(i); err == nil {
			return i + 1, nil
		}
		wait := jobExitBackoff(i)
		if i+1 >= jobExitMinAttempts && now().Add(wait).Sub(start) > budget {
			return i + 1, err
		}
		sleep(wait)
	}
}
