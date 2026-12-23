package sandboxes_test

import (
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/onebox-faas/faas/pkg/api"
)

func TestSandboxJobRetryBackoff(t *testing.T) {
	for _, mode := range []string{"", "fixed", "exponential"} {
		t.Run("mode="+mode, func(t *testing.T) {
			f := newStepFixture(t)
			f.request.Steps = []api.SandboxJobStep{{Name: "test", Command: []string{"test"}, Retries: 2, RetryOnExitCodes: []int{7, 75}, RetryBackoff: mode, RetryBackoffSeconds: 3}}
			f.failed = "test"
			job := f.submit(t)
			f.tick(t)
			f.tick(t)
			checkRunning := func(n int) {
				t.Helper()
				s := f.jobs.job.Progress.Steps[0]
				if s.State != api.SandboxJobRunning || s.Attempts != n || len(s.AttemptHistory) != n || s.AttemptHistory[n-1].State != api.SandboxJobRunning || s.AttemptHistory[n-1].FinishedAt != nil {
					t.Fatalf("running step %+v", s)
				}
				logs, err := f.client.ReadSandboxJobAttemptLogs(t.Context(), job.ID, "test", n, 0, 0)
				if err != nil || logs.Done || len(logs.Stdout) > 0 {
					t.Fatalf("new attempt leaked previous output %+v %v", logs, err)
				}
			}
			checkRunning(1)
			second := 3
			if mode == "exponential" {
				second = 6
			}
			for i, delay := range []int{3, second} {
				f.tick(t)
				s := f.jobs.job.Progress.Steps[0]
				a := s.AttemptHistory[i]
				wait := time.Duration(delay) * time.Second
				if s.State != api.SandboxJobStepPending || s.FinishedAt != nil || a.Attempt != i+1 || a.State != api.SandboxJobFailed || a.RetryAt == nil ||
					!a.RetryAt.Equal(f.now.Add(wait)) || a.RetryReason != "exit_code_matched" || a.ExitCode == nil || *a.ExitCode != 7 || a.DurationMS != 1000 ||
					f.jobs.lastDelay != wait || f.jobs.job.Lease != "" {
					t.Fatalf("bad retry receipt %+v delay %v", a, f.jobs.lastDelay)
				}
				logs, err := f.client.ReadSandboxJobAttemptLogs(t.Context(), job.ID, "test", i+1, 0, 0)
				if err != nil || !logs.Done || string(logs.Stderr) != "test warning" {
					t.Fatalf("finished attempt %+v %v", logs, err)
				}
				if _, err = f.client.ReadSandboxJobAttemptLogs(t.Context(), job.ID, "test", i+2, 0, 0); err == nil {
					t.Fatal("future attempt available")
				}
				// Every tick reloads the checkpoint. Even an early claim must wait.
				for left := delay - 1; left > 0; left-- {
					f.tick(t)
					if len(f.commands) != i+1 || f.jobs.lastDelay != time.Duration(left)*time.Second {
						t.Fatalf("early dispatch or lost deadline %v %v", f.commands, f.jobs.lastDelay)
					}
				}
				f.tick(t)
				checkRunning(i + 2)
			}
			f.failed = ""
			done := f.finish(t)
			s := done.Steps[0]
			if done.State != api.SandboxJobSucceeded || len(f.store.sessions) != 1 || s.Attempts != 3 || s.DurationMS != int64((6+second)*1000) ||
				!slices.Equal(f.timeouts, []int{30000, 26000, (25 - second) * 1000}) {
				t.Fatalf("step %+v timeouts %v", s, f.timeouts)
			}
			a := s.AttemptHistory[2]
			if a.ExitCode == nil || *a.ExitCode != 0 || a.Signal != 0 || a.State != api.SandboxJobSucceeded || a.DurationMS != 1000 || a.TimeoutMS != f.timeouts[2] ||
				a.RetryAt != nil || a.RetryReason != "" || a.StdoutOffset != len("installedtest done") || a.StderrOffset != len("test warningtest warning") ||
				a.StdoutBytes != len("test done") || a.StderrBytes != len("test warning") {
				t.Fatalf("final attempt %+v", a)
			}
			changed := f.request
			changed.Steps = slices.Clone(f.request.Steps)
			changed.Steps[0].RetryOnExitCodes = []int{8}
			if _, err := f.client.CreateSandboxJob(t.Context(), "key", changed); err == nil {
				t.Fatal("idempotency ignored retry policy")
			}
			again, err := f.client.RerunSandboxJob(t.Context(), job.ID, "again")
			if err != nil || again.Steps[0].Attempts != 0 || len(again.Steps[0].AttemptHistory) != 0 || f.jobs.job.Request.Steps[0].RetryBackoff != mode ||
				f.jobs.job.Request.Steps[0].RetryBackoffSeconds != 3 {
				t.Fatalf("rerun %+v %v", again, err)
			}
		})
	}
}

func TestSandboxJobRetryDecisions(t *testing.T) {
	for _, tc := range []struct {
		name, reason string
		attempts     int
	}{
		{"filtered", "exit_code_not_selected", 1}, {"no budget", "insufficient_time", 1}, {"signal", "signal", 1},
		{"exhausted", "retries_exhausted", 2}, {"legacy", "retries_exhausted", 2}, {"unknown", "unconfirmed_exit", 1},
	} {
		t.Run(tc.name, func(t *testing.T) {
			f := newStepFixture(t)
			step := api.SandboxJobStep{Name: "test", Command: []string{"test"}, Retries: 1, RetryOnExitCodes: []int{7}}
			switch tc.name {
			case "filtered":
				step.RetryOnExitCodes = []int{75}
			case "no budget":
				step.RetryBackoffSeconds = 29
			case "signal":
				f.signal = 9
			case "unknown":
				f.omitExit = true
			case "legacy":
				step.RetryOnExitCodes = nil
			}
			f.request.Steps = []api.SandboxJobStep{step, {Name: "cleanup", Command: []string{"cleanup"}, If: "always"}}
			f.failed = "test"
			f.submit(t)
			for range 3 {
				f.tick(t)
			}
			f.signal, f.omitExit = 0, false
			done := f.finish(t)
			s := done.Steps[0]
			if len(s.AttemptHistory) != tc.attempts || len(f.commands) != tc.attempts+1 || f.commands[tc.attempts] != "cleanup" ||
				(done.State == api.SandboxJobSucceeded) != (tc.name == "unknown") {
				t.Fatalf("receipt %+v commands %v", s, f.commands)
			}
			a := s.AttemptHistory[tc.attempts-1]
			if a.RetryReason != tc.reason || a.RetryAt != nil || tc.name == "signal" && a.Signal != 9 || tc.name == "unknown" && a.ExitCode != nil {
				t.Fatalf("decision %+v", a)
			}
			if tc.name == "legacy" && s.AttemptHistory[0].RetryReason != "nonzero_exit" {
				t.Fatal("legacy retry reason missing")
			}
		})
	}
}

func TestSandboxJobRetryInterruption(t *testing.T) {
	for _, mode := range []string{"starting", "running", "backoff", "expired"} {
		t.Run(mode, func(t *testing.T) {
			f := newStepFixture(t)
			f.request.Steps = []api.SandboxJobStep{{Name: "test", Command: []string{"test"}, Retries: 2, RetryBackoffSeconds: 10}}
			f.failed = "test"
			job := f.submit(t)
			f.tick(t)
			f.tick(t)
			switch mode {
			case "starting":
				f.jobs.job.State = api.SandboxJobStarting
				f.jobs.job.Progress.Handle = ""
				s := &f.jobs.job.Progress.Steps[0]
				s.State = api.SandboxJobStarting
				s.AttemptHistory[0].State = api.SandboxJobStarting
			case "backoff", "expired":
				f.tick(t)
				if mode == "expired" {
					f.now = f.now.Add(time.Minute)
				}
			}
			if mode == "backoff" || mode == "running" {
				if _, err := f.client.CancelSandboxJob(t.Context(), job.ID); err != nil {
					t.Fatal(err)
				}
			}
			done := f.finish(t)
			if len(f.commands) != 1 || len(done.Steps[0].AttemptHistory) != 1 || done.Steps[0].Attempts != 1 {
				t.Fatalf("unexpected retry %+v", done.Steps)
			}
			a := done.Steps[0].AttemptHistory[0]
			if a.FinishedAt == nil || (mode == "running" || mode == "backoff") != (done.State == api.SandboxJobCancelled) ||
				mode == "running" && (a.State != api.SandboxJobCancelled || a.RetryReason != "cancelled") ||
				mode == "starting" && (a.State != api.SandboxJobFailed || a.RetryReason != "interrupted") ||
				mode == "expired" && (done.Failure == nil || done.Failure.Code != api.SandboxJobFailureTimeBudget) ||
				(mode == "backoff" || mode == "expired") && (a.DurationMS != 1000 || a.State != api.SandboxJobFailed || a.RetryAt == nil) {
				t.Fatalf("interrupted attempt %+v failure %+v", a, done.Failure)
			}
		})
	}
}

func TestSandboxJobAttemptLogTruncation(t *testing.T) {
	f := newStepFixture(t)
	f.request.Steps = f.request.Steps[:2]
	f.request.Steps[0].Retries = 1
	f.failed = "install"
	f.firstOutput = strings.Repeat("a", api.SandboxTaskOutputMaxBytes)
	job := f.submit(t)
	for range 10 {
		f.tick(t)
		steps := f.jobs.job.Progress.Steps
		if len(steps) > 0 && steps[0].State == api.SandboxJobStepPending {
			break
		}
	}
	f.failed = ""
	done := f.finish(t)
	history := done.Steps[0].AttemptHistory
	if len(history) != 2 || !history[0].LogsTruncated || !history[1].LogsTruncated || history[0].StdoutBytes+history[0].StderrBytes != api.SandboxTaskOutputMaxBytes/2 ||
		history[1].StdoutOffset != history[0].StdoutBytes || history[1].StderrOffset != history[0].StderrBytes || history[1].StdoutBytes+history[1].StderrBytes != 0 {
		t.Fatalf("retained ranges %+v", history)
	}
	first, err := f.client.ReadSandboxJobAttemptLogs(t.Context(), job.ID, "install", 1, 0, 0)
	if err != nil || first.Done || !first.Truncated || len(first.Stdout) != api.SandboxMCPStreamMaxBytes {
		t.Fatalf("page size %d %v", len(first.Stdout), err)
	}
	second, err := f.client.ReadSandboxJobAttemptLogs(t.Context(), job.ID, "install", 2, 0, 0)
	if err != nil || !second.Done || !second.Truncated || len(second.Stdout)+len(second.Stderr) != 0 {
		t.Fatalf("clipped attempt %+v %v", second, err)
	}
	next, err := f.client.ReadSandboxJobAttemptLogs(t.Context(), job.ID, "test", 1, 0, 0)
	if err != nil || !next.Done || next.Truncated || string(next.Stdout) != "test done" {
		t.Fatalf("next step %+v %v", next, err)
	}
}

func TestSandboxJobAttemptLogBoundaries(t *testing.T) {
	f := newStepFixture(t)
	f.request.Steps[1].Retries = 1
	f.failed = "test"
	job := f.submit(t)
	for range 5 {
		f.tick(t)
	}
	f.failed = ""
	done := f.finish(t)
	step := done.Steps[1]
	if done.State != api.SandboxJobSucceeded || len(step.AttemptHistory) != 2 || step.AttemptHistory[0].StdoutOffset != 0 || step.AttemptHistory[1].StdoutOffset != len("test done") {
		t.Fatalf("step-relative offsets %+v", step)
	}
	for _, number := range []int{1, 2} {
		logs, err := f.client.ReadSandboxJobAttemptLogs(t.Context(), job.ID, "test", number, 5, 5)
		if err != nil || !logs.Done || string(logs.Stdout) != "done" || string(logs.Stderr) != "warning" || logs.StdoutOffset != 9 || logs.StderrOffset != 12 {
			t.Fatalf("attempt %d logs %+v %v", number, logs, err)
		}
	}
	for _, query := range []string{"attempt=1", "step=test&attempt=0", "step=test&attempt=-1", "step=test&attempt=x", "step=test&attempt=1&attempt=2", "step=test&step=build&attempt=1", "step=test&attempt=3"} {
		r := httptest.NewRequest(http.MethodGet, "/logs?"+query, nil)
		r.SetPathValue("id", job.ID)
		w := httptest.NewRecorder()
		f.h.JobLogs(w, r, pro())
		if w.Code != http.StatusBadRequest {
			t.Fatalf("accepted %q status %d", query, w.Code)
		}
	}
	f.jobs.job.Progress.Steps[1].AttemptHistory = nil
	if _, err := f.client.ReadSandboxJobAttemptLogs(t.Context(), job.ID, "test", 1, 0, 0); err == nil {
		t.Fatal("invented a legacy log boundary")
	}
	if logs, err := f.client.ReadSandboxJobStepLogs(t.Context(), job.ID, "test", 0, 0); err != nil || string(logs.Stdout) != "test donetest done" {
		t.Fatalf("legacy logs %+v %v", logs, err)
	}
}
