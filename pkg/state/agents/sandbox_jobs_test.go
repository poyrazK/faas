package agents_test

import (
	"bytes"
	"errors"
	"fmt"
	"log/slog"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/state/agents"
)

func TestSandboxJobPipelineBudget(t *testing.T) {
	ctx := t.Context()
	pool := open(t)
	s := agents.New(pool)
	stage := agents.SandboxWorkflowStage{AppID: uuid.NewString(), AccountID: account, Target: api.WorkflowSandboxStep{Definition: "test", Revision: 1}, SandboxJobStageLink: agents.SandboxJobStageLink{RunID: uuid.NewString(), StepName: "verify"}}
	check := func(err error) {
		t.Helper()
		if err != nil {
			t.Fatal(err)
		}
	}
	exec := func(query string, args ...any) { t.Helper(); _, err := pool.Exec(ctx, query, args...); check(err) }
	exec(`INSERT INTO apps(id,account_id,slug) VALUES ($1,$2,'pipeline')`, stage.AppID, account)
	exec(`INSERT INTO workflow_runs(id,app_id,status,workflow_name) VALUES ($1,$2,'running','ci')`, stage.RunID, stage.AppID)
	exec(`INSERT INTO workflow_steps(run_id,step_name,status) VALUES ($1,'verify','awaiting_event')`, stage.RunID)
	check(s.EnqueueSandboxWorkflowStage(ctx, stage))
	plan := &agents.SandboxPipelinePlan{Signature: "v1", Check: api.SandboxPipelineCheck{
		Budget: &api.SandboxPipelineBudget{MaxRAMMB: 1024, MaxComputeMBSeconds: 35 * 1024, MaxDurationSeconds: 60, MaxArtifactMB: 1},
		Stages: []api.SandboxPipelineStage{{Name: "verify", RAMMB: 1024, TimeoutSeconds: 30, MaxArtifactBytes: 1 << 30}},
	}}
	_, err := s.LockSandboxPipelinePlan(ctx, stage, plan)
	check(err)
	submit := func() (agents.SandboxJob, error) {
		req := agents.SandboxJobInput{CreateSandboxJobRequest: api.CreateSandboxJobRequest{Command: []string{"test"}, TimeoutSeconds: 30, Artifacts: []string{"a", "b"}}, WorkflowStage: &stage.SandboxJobStageLink}
		return s.CreateSandboxJob(ctx, sandboxAdmission(agents.SandboxAdmission{}), stage.Key(), req, time.Now().Add(time.Hour))
	}
	report := func() agents.SandboxPipelineReport {
		t.Helper()
		reports, err := s.SandboxPipelineReports(ctx, account, stage.RunID)
		check(err)
		if len(reports) != 1 || len(reports[0].Attempts) != 1 || reports[0].Statuses["verify"] != "awaiting_event" {
			t.Fatalf("unexpected report %+v", reports)
		}
		return reports[0]
	}
	first, err := submit()
	check(err)
	replay, err := submit()
	check(err)
	r := report()
	if first.ID != replay.ID || *r.Balance().ComputeMBMillis != 5000*1024 || *r.Balance().ArtifactBytes != 0 || r.Attempts[0].Usage != nil {
		t.Fatalf("reservation %+v", r)
	}
	if _, err = s.SandboxPipelineReports(ctx, uuid.NewString(), stage.RunID); !errors.Is(err, agents.ErrNotFound) {
		t.Fatalf("cross-account report %v", err)
	}
	job, err := s.ClaimSandboxJob(ctx)
	check(err)
	job.State = api.SandboxJobSavingArchive
	job.Progress.ArchiveAttemptSnapshotID = uuid.NewSHA1(uuid.NameSpaceOID, []byte(job.ID)).String()
	job.Progress.Artifacts = []api.SandboxJobArtifact{{Path: "a", Archive: api.PersistSandboxWorkspaceResponse{Bytes: 4096}}}
	check(s.SaveSandboxJob(ctx, job, 0, false))
	snap, err := s.ReserveSandboxSnapshot(ctx, agents.SnapshotReservation{SnapshotID: job.Progress.ArchiveAttemptSnapshotID, AccountID: account, SandboxID: job.SandboxID, MaxBytes: 16 << 20, QuotaBytes: 32 << 20, ExpiresAt: time.Now().Add(time.Hour)})
	check(err)
	if snap.ReservedBytes != (1<<20)-4096 {
		t.Fatalf("grant ignored preceding archive: %d", snap.ReservedBytes)
	}
	check(s.DeleteReservedSandboxSnapshot(ctx, snap.ID, snap.StorageKey))
	now := time.Now()
	mid := now.Add(-6 * time.Second)
	job.Progress.TimeoutSeconds = 30
	job.Progress.Timeline = []api.SandboxJobPhase{
		{Name: api.SandboxJobPhaseProvisioning, StartedAt: mid.Add(-time.Second), FinishedAt: &mid},
		{Name: api.SandboxJobPhaseCommand, StartedAt: mid, FinishedAt: &now},
	}
	job.State = api.SandboxJobFailed
	check(s.SaveSandboxJob(ctx, job, 0, true))
	check(s.SettleSandboxPipelineAttempt(ctx, job))
	job.Progress.Timeline = nil
	check(s.SettleSandboxPipelineAttempt(ctx, job))
	r = report()
	u := r.Attempts[0].Usage
	if u == nil || u.ProvisioningMS != 1000 || u.CommandMS != 6000 || u.ComputeMBMillis != 6*1024*1000 || u.ArtifactBytes != 4096 || *r.Balance().DurationMS != 54000 || *r.Balance().ArtifactBytes != (1<<20)-4096 {
		t.Fatalf("settlement %+v", u)
	}
	check(s.FinishSandboxWorkflowStage(ctx, stage))
	exec(`UPDATE workflow_runs SET resume_count=1 WHERE id=$1`, stage.RunID)
	stage.Generation++
	check(s.EnqueueSandboxWorkflowStage(ctx, stage))
	if _, err = submit(); !errors.Is(err, agents.ErrSandboxPipelineBudget) {
		t.Fatalf("resume exceeded compute budget: %v", err)
	}
	if _, err = s.SandboxJobByKey(ctx, account, stage.Key()); !errors.Is(err, agents.ErrNotFound) {
		t.Fatalf("created a job for rejected attempt: %v", err)
	}
	exec(`DELETE FROM sandbox_jobs WHERE id=$1`, job.ID)
	r = report()
	if *r.Balance().ComputeMBMillis != 29*1024*1000 {
		t.Fatal("pruning reset the charge")
	}
}

func TestSandboxJobWorkflowHandoff(t *testing.T) {
	ctx := t.Context()
	pool := open(t)
	s := agents.New(pool)
	stage := agents.SandboxWorkflowStage{AppID: uuid.NewString(), Target: api.WorkflowSandboxStep{Definition: "test", Revision: 3}, SandboxJobStageLink: agents.SandboxJobStageLink{RunID: uuid.NewString(), StepName: "test"}}
	exec := func(query string, args ...any) {
		t.Helper()
		if _, err := pool.Exec(ctx, query, args...); err != nil {
			t.Fatal(err)
		}
	}
	exec(`INSERT INTO apps(id,account_id,slug) VALUES ($1,$2,'pipeline')`, stage.AppID, account)
	exec(`INSERT INTO workflow_runs(id,app_id,status) VALUES ($1,$2,'running')`, stage.RunID, stage.AppID)
	enqueue := func() {
		t.Helper()
		if err := s.EnqueueSandboxWorkflowStage(ctx, stage); err != nil {
			t.Fatal(err)
		}
	}
	none := func() {
		t.Helper()
		if got, err := s.ClaimSandboxWorkflowStage(ctx); !errors.Is(err, agents.ErrNotFound) {
			t.Fatalf("unexpected claim %+v %v", got, err)
		}
	}
	enqueue()
	enqueue()
	got, err := s.ClaimSandboxWorkflowStage(ctx)
	if err != nil || got.Stopped || got.AccountID != account || got.Target != stage.Target || got.Key() != stage.Key() {
		t.Fatalf("stage %+v %v", got, err)
	}
	none()
	if _, err := s.LockSandboxPipelinePlan(ctx, got, &agents.SandboxPipelinePlan{Check: api.SandboxPipelineCheck{
		Stages: []api.SandboxPipelineStage{{Name: "test", RAMMB: 1024, TimeoutSeconds: 30}},
	}}); err != nil {
		t.Fatal(err)
	}
	create := func() (agents.SandboxJob, error) {
		req := agents.SandboxJobInput{CreateSandboxJobRequest: api.CreateSandboxJobRequest{Command: []string{"test"}, TimeoutSeconds: 30}, WorkflowStage: &stage.SandboxJobStageLink}
		return s.CreateSandboxJob(ctx, sandboxAdmission(agents.SandboxAdmission{}), stage.Key(), req, time.Now().Add(time.Hour))
	}
	job, err := create()
	if err != nil || job.View().WorkflowRunID != stage.RunID || job.View().RAMMB == 0 {
		t.Fatalf("admission %v %+v", err, job.View())
	}
	if replay, err := create(); err != nil || replay.ID != job.ID {
		t.Fatalf("replay %v %v", replay.ID, err)
	}
	none()
	head, err := s.ClaimSandboxJob(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if _, err = s.CloseSandbox(ctx, account, job.SandboxID); err != nil {
		t.Fatal(err)
	}
	none()
	head.State = api.SandboxJobSucceeded
	if err = s.SaveSandboxJob(ctx, head, 0, true); err != nil {
		t.Fatal(err)
	}
	got, err = s.ClaimSandboxWorkflowStage(ctx)
	if err != nil || got.JobID != job.ID || got.Stopped {
		t.Fatalf("result %+v %v", got, err)
	}
	exec(`INSERT INTO workflow_events(run_id,event_name) VALUES ($1,$2)`, stage.RunID, stage.EventName())
	if err = s.FinishSandboxWorkflowStage(ctx, got); err != nil {
		t.Fatal(err)
	}
	enqueue()
	none()
	stage.StepName = "build"
	stage.PreviousJobID = job.ID
	enqueue()
	got, err = s.ClaimSandboxWorkflowStage(ctx)
	if err != nil || got.PreviousJobID != job.ID {
		t.Fatalf("handoff %+v %v", got, err)
	}
	exec(`UPDATE workflow_runs SET resume_count=1 WHERE id=$1`, stage.RunID)
	if _, err = create(); !errors.Is(err, agents.ErrWorkflowStageInactive) {
		t.Fatalf("stale admission %v", err)
	}
	stage.Generation = 1
	enqueue()
	none()
	exec(`UPDATE sandbox_workflow_stages SET next_at=now()`)
	got, err = s.ClaimSandboxWorkflowStage(ctx)
	if err != nil || !got.Stopped || got.Generation != 0 {
		t.Fatalf("cancel %+v %v", got, err)
	}
	if err = s.FinishSandboxWorkflowStage(ctx, got); err != nil {
		t.Fatal(err)
	}
	got, err = s.ClaimSandboxWorkflowStage(ctx)
	if err != nil || got.Stopped || got.Generation != 1 {
		t.Fatalf("resume %+v %v", got, err)
	}
	// A rejected stage can have a journal result but no job. A crash
	// before deleting the handoff must not cause a new admission.
	exec(`INSERT INTO workflow_events(run_id,event_name) VALUES ($1,$2)`, stage.RunID, stage.EventName())
	exec(`UPDATE sandbox_workflow_stages SET next_at=now()`)
	got, err = s.ClaimSandboxWorkflowStage(ctx)
	if err != nil || !got.Stopped || got.JobID != "" {
		t.Fatalf("redelivered rejection %+v %v", got, err)
	}
}

func TestSandboxJobQueueFIFOAndLatestOnly(t *testing.T) {
	for _, policy := range []string{api.SandboxJobQueueFIFO, api.SandboxJobLatestOnly} {
		t.Run(policy, func(t *testing.T) {
			ctx := t.Context()
			s := agents.New(open(t))
			admission := sandboxAdmission(agents.SandboxAdmission{QueuedMax: 3})
			req := agents.SandboxJobInput{CreateSandboxJobRequest: api.CreateSandboxJobRequest{
				Command: []string{"test"}, Concurrency: &api.SandboxJobConcurrency{Group: "ci", Policy: policy},
			}}
			create := func(key string) agents.SandboxJob {
				t.Helper()
				job, err := s.CreateSandboxJob(ctx, admission, key, req, time.Now().Add(2*time.Hour))
				if err != nil {
					t.Fatal(err)
				}
				return job
			}
			active := create("1")
			first := create("2")
			if active.View().Queue != nil || first.View().Queue == nil || first.View().Queue.Position != 1 || first.View().Phase != api.SandboxJobPhaseWaiting {
				t.Fatal("unexpected initial positions")
			}
			second := create("3")
			if second.View().Queue == nil {
				t.Fatal("missing wait position")
			}
			replay := create("2")
			if replay.ID != first.ID {
				t.Fatal("replay created a new job")
			}
			next := first
			if policy == api.SandboxJobLatestOnly {
				if replay.State != api.SandboxJobCancelled || replay.View().Queue.Reason != "superseded" || second.View().Queue.Position != 1 {
					t.Fatalf("latest only %+v %+v", replay.View(), second.View())
				}
				next = second
				// An admission that cannot obtain capacity must leave the old waiter intact.
				invalid := admission
				invalid.QueuedMax = 1
				if _, err := s.CreateSandboxJob(ctx, invalid, "bad", req, time.Now().Add(time.Hour)); err == nil {
					t.Fatal("expected failed replacement")
				}
				if again := create("3"); again.View().Queue.Position != 1 || again.State != api.SandboxJobQueued {
					t.Fatal("failed replacement discarded waiter")
				}
			} else {
				if second.View().Queue.Position != 2 || replay.View().Queue.Position != 1 {
					t.Fatal("FIFO order changed")
				}
				if _, err := s.CreateSandboxJob(ctx, admission, "4", req, time.Now().Add(time.Hour)); err == nil {
					t.Fatal("queue limit not enforced")
				}
			}
			head, err := s.ClaimSandboxJob(ctx)
			if err != nil || head.ID != active.ID {
				t.Fatalf("active claim %s %v", head.ID, err)
			}
			if _, err := s.CloseSandbox(ctx, account, active.SandboxID); err != nil {
				t.Fatal(err)
			}
			// Even between teardown and the terminal checkpoint neither
			// the session scheduler nor a job worker may claim a waiter.
			maxLive := func(string) int { return 10 }
			if _, found, err := s.ClaimSandbox(ctx, "agent", "token", time.Minute, maxLive); err != nil || found {
				t.Fatalf("held session claim %v %v", found, err)
			}
			if _, err := s.ClaimSandboxJobWithoutArchiving(ctx); !errors.Is(err, agents.ErrNotFound) {
				t.Fatalf("early promotion %v", err)
			}
			head.State = api.SandboxJobSucceeded
			if err := s.SaveSandboxJob(ctx, head, 0, true); err != nil {
				t.Fatal(err)
			}
			// A direct submission cannot jump the line while no session
			// owns the group, even if it requests cancellation.
			jump := req
			jump.Concurrency = &api.SandboxJobConcurrency{Group: "ci", CancelInProgress: true}
			if _, err := s.CreateSandboxJob(ctx, admission, "jump", jump, admission.ExpiresAt); !errors.Is(err, agents.ErrSandboxJobGroupBusy) {
				t.Fatalf("jumped waiting queue: %v", err)
			}
			type result struct {
				job agents.SandboxJob
				err error
			}
			claims := make(chan result, 2)
			for range 2 {
				go func() {
					j, err := s.ClaimSandboxJobWithoutArchiving(ctx)
					claims <- result{j, err}
				}()
			}
			a, b := <-claims, <-claims
			if a.err != nil {
				a, b = b, a
			}
			released := a.job
			if a.err != nil || !errors.Is(b.err, agents.ErrNotFound) || released.ID != next.ID || released.View().Queue == nil || released.View().Queue.Reason != "released" || released.View().Queue.EndedAt == nil {
				t.Fatalf("competing promotions %+v %v %v", released.View(), a.err, b.err)
			}
			claim, found, err := s.ClaimSandbox(ctx, "agent", "token", time.Minute, maxLive)
			if err != nil || !found || claim.ID != next.SandboxID {
				t.Fatalf("eligible claim %s %v %v", claim.ID, found, err)
			}
			if policy == api.SandboxJobQueueFIFO {
				history, err := s.ListSandboxJobs(ctx, account, api.SandboxJobListParams{})
				if err != nil || history.Items[0].Queue == nil || history.Items[0].Queue.Position != 1 {
					t.Fatalf("position after promotion %+v %v", history, err)
				}
				cancelled, err := s.CancelSandboxJob(ctx, account, second.ID)
				if err != nil || cancelled.State != api.SandboxJobCancelled || cancelled.View().Queue.Reason != "cancelled" {
					t.Fatalf("waiting cancellation %+v %v", cancelled.View(), err)
				}
			}
		})
	}
}

func TestSandboxJobQueueTimeout(t *testing.T) {
	ctx := t.Context()
	pool := open(t)
	s := agents.New(pool)
	req := agents.SandboxJobInput{CreateSandboxJobRequest: api.CreateSandboxJobRequest{Command: []string{"test"}, Concurrency: &api.SandboxJobConcurrency{Group: "ci", Policy: api.SandboxJobQueueFIFO, QueueTimeoutSeconds: 60}}}
	a := sandboxAdmission(agents.SandboxAdmission{})
	if _, err := s.CreateSandboxJob(ctx, a, "1", req, a.ExpiresAt); err != nil {
		t.Fatal(err)
	}
	waiter, err := s.CreateSandboxJob(ctx, a, "2", req, a.ExpiresAt)
	if err != nil {
		t.Fatal(err)
	}
	// A second group's waiter is due at the same moment: one cleanup tick
	// must end both, not one per tick.
	lint := req
	lint.Concurrency = &api.SandboxJobConcurrency{Group: "lint", Policy: api.SandboxJobQueueFIFO, QueueTimeoutSeconds: 60}
	if _, err := s.CreateSandboxJob(ctx, a, "3", lint, a.ExpiresAt); err != nil {
		t.Fatal(err)
	}
	other, err := s.CreateSandboxJob(ctx, a, "4", lint, a.ExpiresAt)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := pool.Exec(ctx, "UPDATE sandbox_job_waiters SET deadline=now()-interval '1 second' WHERE job_id IN ($1, $2)", waiter.ID, other.ID); err != nil {
		t.Fatal(err)
	}
	if _, err := s.ClaimSandboxJobWithoutArchiving(ctx); err != nil {
		t.Fatal(err)
	}
	if done, err := s.SandboxJob(ctx, account, other.ID); err != nil || done.State != api.SandboxJobFailed {
		t.Fatalf("second group timeout in the same tick %s %v", done.State, err)
	}
	done, err := s.SandboxJob(ctx, account, waiter.ID)
	if err != nil || done.State != api.SandboxJobFailed || done.View().Failure == nil || done.View().Failure.Code != api.CodeSandboxJobQueueTimeout || done.View().Outcome.CommandStatus != api.SandboxJobCommandNotStarted {
		t.Fatalf("timeout %+v %v", done.View(), err)
	}
	sb, err := s.Sandbox(ctx, account, waiter.SandboxID)
	if err != nil || sb.State != agents.SandboxClosed {
		t.Fatalf("timeout session %s %v", sb.State, err)
	}
}

func TestSandboxJobDefinitionRevisionsAndHistory(t *testing.T) {
	ctx := t.Context()
	s := agents.New(open(t))
	spec := api.CreateSandboxJobRequest{Command: []string{"true"}, OutputFile: "report.json", Assertions: []api.SandboxJobAssertion{{Field: "score", Operator: "gte", Value: []byte("8e1")}}}
	type result struct {
		def api.SandboxJobDefinition
		err error
	}
	saved := make(chan result, 2)
	for range 2 {
		go func() {
			d, err := s.PutSandboxJobDefinition(ctx, account, "ci", spec)
			saved <- result{d, err}
		}()
	}
	for range 2 {
		if r := <-saved; r.err != nil || r.def.Revision != 1 || r.def.CreatedAt.IsZero() {
			t.Fatalf("concurrent save %+v %v", r.def, r.err)
		}
	}
	spec.Assertions[0].Value = []byte("80")
	if d, err := s.PutSandboxJobDefinition(ctx, account, "ci", spec); err != nil || d.Revision != 1 {
		t.Fatalf("numeric normalization %+v %v", d, err)
	}
	spec.Command = []string{"false"}
	second, err := s.PutSandboxJobDefinition(ctx, account, "ci", spec)
	if err != nil || second.Revision != 2 {
		t.Fatalf("changed spec %+v %v", second, err)
	}
	first, err := s.SandboxJobDefinition(ctx, account, "ci", 1)
	if err != nil || first.Spec.Command[0] != "true" || first.Spec.OutputFile != "report.json" {
		t.Fatalf("pinned %+v %v", first, err)
	}
	latest, err := s.SandboxJobDefinition(ctx, account, "ci", 0)
	if err != nil || latest.Revision != 2 || latest.Spec.Command[0] != "false" {
		t.Fatalf("latest %+v %v", latest, err)
	}
	list, err := s.ListSandboxJobDefinitions(ctx, account)
	if err != nil || len(list.Items) != 1 || list.Items[0] != second.SandboxJobDefinitionRef {
		t.Fatalf("definition list %+v %v", list, err)
	}
	if _, err := s.SandboxJobDefinition(ctx, other, "ci", 1); !errors.Is(err, agents.ErrNotFound) {
		t.Fatalf("other account read definition: %v", err)
	}
	req := agents.SandboxJobInput{CreateSandboxJobRequest: first.Spec, Definition: &first.SandboxJobDefinitionRef, RequestedRevision: 1}
	req.Repository = "acme/api"
	if _, err := s.CreateSandboxJob(ctx, sandboxAdmission(agents.SandboxAdmission{}), "defined", req, time.Now().Add(time.Hour)); err != nil {
		t.Fatal(err)
	}
	job, err := s.ClaimSandboxJob(ctx)
	if err != nil {
		t.Fatal(err)
	}
	job.Progress.Outputs = api.SandboxJobOutputs{"passed": []byte("9007199254740993")}
	if err := s.SaveSandboxJob(ctx, job, 0, false); err != nil {
		t.Fatal(err)
	}
	stored, err := s.SandboxJob(ctx, account, job.ID)
	if err != nil || string(stored.View().Outputs["passed"]) != "9007199254740993" {
		t.Fatalf("stored outputs %+v %v", stored.View().Outputs, err)
	}
	for _, tt := range []struct {
		owner, name     string
		revision, count int
	}{
		{account, "ci", 0, 1}, {account, "ci", 1, 1}, {account, "ci", 2, 0}, {account, "other", 1, 0}, {other, "ci", 1, 0},
	} {
		history, err := s.ListSandboxJobs(ctx, tt.owner, api.SandboxJobListParams{Definition: tt.name, Revision: tt.revision})
		if err != nil || len(history.Items) != tt.count {
			t.Fatalf("history filter %+v: %+v %v", tt, history, err)
		}
		for _, item := range history.Items {
			if item.Definition == nil || *item.Definition != first.SandboxJobDefinitionRef || item.Outputs != nil {
				t.Fatalf("history receipt %+v", item)
			}
		}
	}
}

func TestSandboxJobGroupSerializesReplacement(t *testing.T) {
	ctx := t.Context()
	s := agents.New(open(t))
	admission := sandboxAdmission(agents.SandboxAdmission{QueuedMax: 1})
	req := agents.SandboxJobInput{CreateSandboxJobRequest: api.CreateSandboxJobRequest{
		SandboxCheckoutRequest: api.SandboxCheckoutRequest{Repository: "acme/api"}, Command: []string{"true"},
		Concurrency: &api.SandboxJobConcurrency{Group: "pr-15"},
	}}
	expiry := time.Now().Add(time.Hour)
	first, err := s.CreateSandboxJob(ctx, admission, "one", req, expiry)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := s.CreateSandboxJob(ctx, admission, "two", req, expiry); !errors.Is(err, agents.ErrSandboxJobGroupBusy) {
		t.Fatalf("expected conflict: %v", err)
	}
	req.Concurrency = &api.SandboxJobConcurrency{Group: "pr-15", CancelInProgress: true}
	responses := make(chan error, 1)
	go func() { _, err := s.CreateSandboxJob(ctx, admission, "two", req, expiry); responses <- err }()
	for deadline := time.Now().Add(4 * time.Second); ; time.Sleep(20 * time.Millisecond) {
		old, err := s.SandboxJob(ctx, account, first.ID)
		if err != nil {
			t.Fatal(err)
		}
		if old.CancelRequested {
			break
		}
		if time.Now().After(deadline) {
			t.Fatal("replacement did not request cancellation")
		}
	}
	if _, err := s.SandboxJobByKey(ctx, account, "two"); !errors.Is(err, agents.ErrNotFound) {
		t.Fatalf("replacement admitted before teardown: %v", err)
	}
	old, err := s.ClaimSandboxJob(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := s.CloseSandbox(ctx, account, first.SandboxID); err != nil {
		t.Fatal(err)
	}
	old.State = api.SandboxJobCancelled
	if err := s.SaveSandboxJob(ctx, old, 0, true); err != nil {
		t.Fatal(err)
	}
	if err := <-responses; err != nil {
		t.Fatal(err)
	}
	replay, err := s.CreateSandboxJob(ctx, admission, "two", req, expiry)
	if err != nil || replay.ID == first.ID || replay.CancelRequested {
		t.Fatalf("idempotent replacement %+v %v", replay, err)
	}
}

func TestSandboxJobCacheEvictsLeastRecentlyUsed(t *testing.T) {
	ctx := t.Context()
	s := agents.New(open(t))
	req := agents.SandboxJobInput{CreateSandboxJobRequest: api.CreateSandboxJobRequest{Command: []string{"true"}}}
	keys := make([]string, api.SandboxJobCacheEntriesMax+1)
	ids := make([]string, len(keys))
	for i := range keys {
		keys[i] = fmt.Sprintf("%064x", i)
		if i == api.SandboxJobCacheEntriesMax {
			// Touch the oldest entry just before inserting one past capacity.
			if id, err := s.LookupSandboxJobCache(ctx, account, keys[0]); err != nil || id != ids[0] {
				t.Fatalf("touch %q %v", id, err)
			}
		}
		if _, err := s.CreateSandboxJob(ctx, sandboxAdmission(agents.SandboxAdmission{}), keys[i], req, time.Now().Add(time.Hour)); err != nil {
			t.Fatal(err)
		}
		job, err := s.ClaimSandboxJob(ctx)
		if err != nil {
			t.Fatal(err)
		}
		snap, err := s.ReserveSandboxSnapshot(ctx, agents.SnapshotReservation{
			AccountID: account, SandboxID: job.SandboxID, SnapshotID: uuid.NewString(),
			MaxBytes: 256, QuotaBytes: 1 << 20, ExpiresAt: time.Now().Add(time.Hour),
		})
		if err != nil {
			t.Fatal(err)
		}
		ids[i] = snap.ID
		if err := s.CompleteSandboxSnapshot(ctx, snap.ID, 128, keys[i]); err != nil {
			t.Fatal(err)
		}
		job.Progress.Cache = []agents.SandboxJobCacheProgress{{Digest: keys[i], SnapshotID: snap.ID, Attempted: true}}
		job.State = api.SandboxJobSucceeded
		if _, err := s.CloseSandbox(ctx, account, job.SandboxID); err != nil {
			t.Fatal(err)
		}
		if err := s.SaveSandboxJob(ctx, job, 0, true); err != nil {
			t.Fatal(err)
		}
	}
	for i, key := range keys {
		id, err := s.LookupSandboxJobCache(ctx, account, key)
		if i == 1 {
			if !errors.Is(err, agents.ErrNotFound) {
				t.Fatalf("evicted entry still readable: %v", err)
			}
			snap, err := s.SandboxSnapshot(ctx, account, ids[i])
			if err != nil || snap.DeleteRequestedAt == nil {
				t.Fatalf("missing eviction request %+v %v", snap, err)
			}
		} else if err != nil || id != ids[i] {
			t.Fatalf("entry %d = %q %v", i, id, err)
		}
	}
}

func TestSandboxJobCachePublishIsFenced(t *testing.T) {
	ctx := t.Context()
	s := agents.New(open(t))
	req := agents.SandboxJobInput{CreateSandboxJobRequest: api.CreateSandboxJobRequest{Command: []string{"true"}}}
	_, err := s.CreateSandboxJob(ctx, sandboxAdmission(agents.SandboxAdmission{QueuedMax: 1}), "cached", req, time.Now().Add(time.Hour))
	if err != nil {
		t.Fatal(err)
	}
	job, err := s.ClaimSandboxJob(ctx)
	if err != nil {
		t.Fatal(err)
	}
	snap, err := s.ReserveSandboxSnapshot(ctx, agents.SnapshotReservation{AccountID: account, SandboxID: job.SandboxID, SnapshotID: uuid.NewString(), MaxBytes: 256, QuotaBytes: 1024, ExpiresAt: time.Now().Add(time.Hour)})
	if err != nil {
		t.Fatal(err)
	}
	if err := s.CompleteSandboxSnapshot(ctx, snap.ID, 128, strings.Repeat("c", 64)); err != nil {
		t.Fatal(err)
	}
	digest := strings.Repeat("a", 64)
	job.Progress.Cache = []agents.SandboxJobCacheProgress{{SnapshotID: snap.ID, Digest: digest, Attempted: true, Result: api.SandboxJobCacheResult{Path: "deps", Status: "miss"}}}
	job.State = api.SandboxJobSucceeded
	stale := job
	stale.Lease = "stale"
	if err := s.SaveSandboxJob(ctx, stale, 0, true); !errors.Is(err, agents.ErrSandboxJobLeaseLost) {
		t.Fatalf("stale write %v", err)
	}
	if _, err := s.LookupSandboxJobCache(ctx, account, digest); !errors.Is(err, agents.ErrNotFound) {
		t.Fatalf("premature publish %v", err)
	}
	if err := s.SaveSandboxJob(ctx, job, 0, true); err != nil {
		t.Fatal(err)
	}
	if id, err := s.LookupSandboxJobCache(ctx, account, digest); err != nil || id != snap.ID {
		t.Fatalf("published %q %v", id, err)
	}
	if _, err := s.LookupSandboxJobCache(ctx, other, digest); !errors.Is(err, agents.ErrNotFound) {
		t.Fatalf("account isolation %v", err)
	}
	if err := s.RequestSandboxSnapshotDelete(ctx, account, snap.ID); err != nil {
		t.Fatal(err)
	}
	if _, err := s.LookupSandboxJobCache(ctx, account, digest); !errors.Is(err, agents.ErrNotFound) {
		t.Fatalf("deleted cache hit %v", err)
	}
}

// A cache that cannot be published still finishes the job, unsaved, and the
// store says why instead of dropping the cause.
func TestSandboxJobCachePublishFailureIsLogged(t *testing.T) {
	ctx := t.Context()
	pool := open(t)
	var logs bytes.Buffer
	s := agents.New(pool).WithLogger(slog.New(slog.NewJSONHandler(&logs, nil)))
	req := agents.SandboxJobInput{CreateSandboxJobRequest: api.CreateSandboxJobRequest{Command: []string{"true"}}}
	if _, err := s.CreateSandboxJob(ctx, sandboxAdmission(agents.SandboxAdmission{QueuedMax: 1}), "cached", req, time.Now().Add(time.Hour)); err != nil {
		t.Fatal(err)
	}
	job, err := s.ClaimSandboxJob(ctx)
	if err != nil {
		t.Fatal(err)
	}
	snap, err := s.ReserveSandboxSnapshot(ctx, agents.SnapshotReservation{AccountID: account, SandboxID: job.SandboxID, SnapshotID: uuid.NewString(), MaxBytes: 256, QuotaBytes: 1024, ExpiresAt: time.Now().Add(time.Hour)})
	if err != nil {
		t.Fatal(err)
	}
	if err := s.CompleteSandboxSnapshot(ctx, snap.ID, 128, strings.Repeat("c", 64)); err != nil {
		t.Fatal(err)
	}
	// Break the publish transaction without touching the job row.
	if _, err := pool.Exec(ctx, "ALTER TABLE sandbox_job_cache_entries RENAME TO sandbox_job_cache_entries_gone"); err != nil {
		t.Fatal(err)
	}
	job.Progress.Cache = []agents.SandboxJobCacheProgress{{SnapshotID: snap.ID, Digest: strings.Repeat("a", 64), Attempted: true, Result: api.SandboxJobCacheResult{Path: "deps", Status: "miss"}}}
	job.State = api.SandboxJobSucceeded
	if err := s.SaveSandboxJob(ctx, job, 0, true); err != nil {
		t.Fatalf("a cache failure failed the job: %v", err)
	}
	done, err := s.SandboxJob(ctx, account, job.ID)
	if err != nil || done.State != api.SandboxJobSucceeded || len(done.Progress.Cache) != 1 || done.Progress.Cache[0].Result.Saved {
		t.Fatalf("job after a failed publish: %+v %v", done.Progress.Cache, err)
	}
	if !strings.Contains(logs.String(), "sandbox job cache not published") || !strings.Contains(logs.String(), job.ID) {
		t.Fatalf("no warning for the unpublished cache: %s", logs.String())
	}
}

// A finishing job closes its session while its last save is still the
// archive attempt. agentd's sweep must not delete that save once the job
// recorded it: a succeeding job's cache entry, which the terminal checkpoint
// publishes a moment later, or an artifact of a job that was not cancelled,
// including a failed job's after its terminal checkpoint. An unrecorded
// attempt, a failing job's cache save and a cancelled job's artifact are
// still swept.
func TestSandboxJobClosingKeepsRecordedSaves(t *testing.T) {
	lastArtifact := func(j *agents.SandboxJob, id string) {
		j.Progress.Artifacts = []api.SandboxJobArtifact{{Path: "a", Archive: api.PersistSandboxWorkspaceResponse{SnapshotID: uuid.NewString()}},
			{Path: "b", Archive: api.PersistSandboxWorkspaceResponse{SnapshotID: id}}}
	}
	cases := []struct {
		name   string
		finish string
		state  string // the job's state; closing when empty
		record func(*agents.SandboxJob, string)
		swept  bool
	}{
		{"cache entry", api.SandboxJobSucceeded, "", func(j *agents.SandboxJob, id string) {
			j.Progress.Cache = []agents.SandboxJobCacheProgress{{SnapshotID: id, Digest: strings.Repeat("a", 64), Attempted: true,
				Result: api.SandboxJobCacheResult{Path: "deps", Status: "miss"}}}
		}, false},
		{"last artifact", api.SandboxJobSucceeded, "", lastArtifact, false},
		{"failing job's artifact", api.SandboxJobFailed, "", lastArtifact, false},
		{"failed job's artifact", api.SandboxJobFailed, api.SandboxJobFailed, lastArtifact, false},
		{"cancelled job's artifact", api.SandboxJobCancelled, "", lastArtifact, true},
		{"unrecorded", api.SandboxJobSucceeded, "", func(*agents.SandboxJob, string) {}, true},
		{"failing job's cache save", api.SandboxJobFailed, "", func(j *agents.SandboxJob, id string) {
			j.Progress.Cache = []agents.SandboxJobCacheProgress{{SnapshotID: id, Digest: strings.Repeat("a", 64), Attempted: true}}
		}, true},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			ctx := t.Context()
			s := agents.New(open(t))
			req := agents.SandboxJobInput{CreateSandboxJobRequest: api.CreateSandboxJobRequest{Command: []string{"true"}}}
			if _, err := s.CreateSandboxJob(ctx, sandboxAdmission(agents.SandboxAdmission{QueuedMax: 1}), "closing", req, time.Now().Add(time.Hour)); err != nil {
				t.Fatal(err)
			}
			job, err := s.ClaimSandboxJob(ctx)
			if err != nil {
				t.Fatal(err)
			}
			snap, err := s.ReserveSandboxSnapshot(ctx, agents.SnapshotReservation{AccountID: account, SandboxID: job.SandboxID,
				SnapshotID: uuid.NewString(), MaxBytes: 256, QuotaBytes: 1024, ExpiresAt: time.Now().Add(time.Hour)})
			if err != nil {
				t.Fatal(err)
			}
			if err := s.CompleteSandboxSnapshot(ctx, snap.ID, 128, strings.Repeat("c", 64)); err != nil {
				t.Fatal(err)
			}
			job.Progress.ArchiveAttemptSnapshotID = snap.ID
			tc.record(&job, snap.ID)
			job.State = api.SandboxJobClosing
			job.Progress.FinishState = tc.finish
			if err := s.SaveSandboxJob(ctx, job, 0, false); err != nil {
				t.Fatal(err)
			}
			if tc.state != "" {
				job.State = tc.state
				if err := s.SaveSandboxJob(ctx, job, 0, true); err != nil {
					t.Fatal(err)
				}
			}
			due, err := s.SweepableSandboxSnapshots(ctx, time.Hour, 10)
			if err != nil {
				t.Fatal(err)
			}
			swept := slices.ContainsFunc(due, func(d agents.SweepableSandboxSnapshot) bool { return d.ID == snap.ID })
			if swept != tc.swept {
				t.Fatalf("closing job's save swept = %v, want %v", swept, tc.swept)
			}
		})
	}
}

func TestSandboxJobStepsPersistAcrossClaims(t *testing.T) {
	ctx := t.Context()
	s := agents.New(open(t))
	req := agents.SandboxJobInput{CreateSandboxJobRequest: api.CreateSandboxJobRequest{
		SandboxCheckoutRequest: api.SandboxCheckoutRequest{Repository: "acme/api"},
		Steps: []api.SandboxJobStep{
			{Name: "install", Command: []string{"npm", "ci"}},
			{Name: "test", Command: []string{"npm", "test"}},
		},
		Artifacts: []string{"coverage", "build"},
	}}
	admission := sandboxAdmission(agents.SandboxAdmission{QueuedMax: 1})
	submitted, err := s.CreateSandboxJob(ctx, admission, "ordered", req, time.Now().Add(time.Hour))
	if err != nil || !submitted.SameRequest(req) {
		t.Fatalf("admission %+v: %v", submitted, err)
	}
	job, err := s.ClaimSandboxJob(ctx)
	if err != nil {
		t.Fatal(err)
	}
	start := time.Now().UTC().Truncate(time.Second)
	end := start.Add(time.Second)
	zero := 0
	job.State = api.SandboxJobReady
	job.Progress.Steps = []api.SandboxJobStepResult{{
		Name: "install", State: api.SandboxJobSucceeded, ExitCode: &zero,
		StartedAt: &start, FinishedAt: &end, StdoutBytes: 4,
	}}
	job.Progress.Logs.Stdout = []byte("done")
	if err := s.SaveSandboxJob(ctx, job, 0, true); err != nil {
		t.Fatal(err)
	}
	next, err := s.ClaimSandboxJob(ctx)
	if err != nil || next.Lease == job.Lease || next.SandboxID != submitted.SandboxID ||
		!next.SameRequest(req) || len(next.Progress.Steps) != 1 || string(next.Progress.Logs.Stdout) != "done" {
		t.Fatalf("second worker %+v: %v", next, err)
	}
	if err := s.SaveSandboxJob(ctx, job, 0, true); !errors.Is(err, agents.ErrSandboxJobLeaseLost) {
		t.Fatalf("stale worker updated step progress: %v", err)
	}
	page, err := s.ListSandboxJobs(ctx, account, api.SandboxJobListParams{})
	if err != nil || len(page.Items) != 1 || len(page.Items[0].Steps) != 2 ||
		page.Items[0].Steps[0].ExitCode == nil || *page.Items[0].Steps[0].ExitCode != 0 ||
		page.Items[0].Steps[1].State != api.SandboxJobStepPending {
		t.Fatalf("step history %+v: %v", page, err)
	}
}

func TestSandboxJobRetryDelayAcrossClaims(t *testing.T) {
	ctx := t.Context()
	s := agents.New(open(t))
	req := agents.SandboxJobInput{CreateSandboxJobRequest: api.CreateSandboxJobRequest{
		SandboxCheckoutRequest: api.SandboxCheckoutRequest{Repository: "acme/api"},
		Steps:                  []api.SandboxJobStep{{Name: "test", Command: []string{"test"}, Retries: 2, RetryOnExitCodes: []int{75}, RetryBackoffSeconds: 60, RetryBackoff: "exponential"}},
	}}
	submitted, err := s.CreateSandboxJob(ctx, sandboxAdmission(agents.SandboxAdmission{QueuedMax: 1}), "delayed", req, time.Now().Add(time.Hour))
	if err != nil {
		t.Fatal(err)
	}
	job, err := s.ClaimSandboxJob(ctx)
	if err != nil || !job.SameRequest(req) {
		t.Fatalf("claim %+v %v", job, err)
	}
	start := time.Now().UTC().Truncate(time.Second)
	end := start.Add(time.Second)
	next := end.Add(time.Minute)
	code := 75
	job.State = api.SandboxJobReady
	job.Progress.Steps = []api.SandboxJobStepResult{{Name: "test", State: api.SandboxJobStepPending, Attempts: 1, StartedAt: &start, StdoutBytes: 4,
		AttemptHistory: []api.SandboxJobStepAttempt{{Attempt: 1, State: api.SandboxJobFailed, StartedAt: start, FinishedAt: &end, ExitCode: &code, StdoutBytes: 4, RetryReason: "exit_code_matched", RetryAt: &next}}}}
	job.Progress.Logs.Stdout = []byte("oops")
	if err = s.SaveSandboxJob(ctx, job, time.Minute, true); err != nil {
		t.Fatal(err)
	}
	if _, err = s.ClaimSandboxJob(ctx); !errors.Is(err, agents.ErrNotFound) {
		t.Fatalf("early claim %v", err)
	}
	page, err := s.ListSandboxJobs(ctx, account, api.SandboxJobListParams{})
	if err != nil || len(page.Items) != 1 || len(page.Items[0].Steps[0].AttemptHistory) != 1 {
		t.Fatalf("history %+v %v", page, err)
	}
	if _, err = s.CancelSandboxJob(ctx, account, submitted.ID); err != nil {
		t.Fatal(err)
	}
	woken, err := s.ClaimSandboxJob(ctx)
	if err != nil || !woken.CancelRequested || woken.ID != job.ID || len(woken.Progress.Steps[0].AttemptHistory) != 1 {
		t.Fatalf("cancel did not wake worker %+v %v", woken, err)
	}
	a := woken.Progress.Steps[0].AttemptHistory[0]
	if a.RetryAt == nil || !a.RetryAt.Equal(next) || a.ExitCode == nil || *a.ExitCode != 75 || a.RetryReason != "exit_code_matched" || a.StdoutBytes != 4 {
		t.Fatalf("attempt lost %+v", a)
	}
}

func TestSandboxJobAdmissionAndFencedCancellation(t *testing.T) {
	pool := open(t)
	ctx := t.Context()
	s := agents.New(pool)
	admission := sandboxAdmission(agents.SandboxAdmission{QueuedMax: 1})
	req := agents.SandboxJobInput{CreateSandboxJobRequest: api.CreateSandboxJobRequest{
		SandboxCheckoutRequest: api.SandboxCheckoutRequest{Repository: "acme/api"},
		Command:                []string{"npm", "test"}, Artifact: "test-results"}}

	type response struct {
		job agents.SandboxJob
		err error
	}
	results := make(chan response, 2)
	start := make(chan struct{})
	for range 2 {
		go func() {
			<-start
			job, err := s.CreateSandboxJob(ctx, admission, "job-key", req, time.Now().Add(time.Hour))
			results <- response{job, err}
		}()
	}
	close(start)
	first, second := <-results, <-results
	if first.err != nil || second.err != nil || first.job.ID != second.job.ID || first.job.SandboxID != second.job.SandboxID {
		t.Fatalf("concurrent submissions: %+v and %+v", first, second)
	}
	if rows, err := s.Sandboxes(ctx, account, agents.SandboxFilter{Limit: 10}); err != nil || len(rows) != 1 {
		t.Fatalf("admitted %d sandbox sessions, err = %v", len(rows), err)
	}
	if _, err := s.SandboxJob(ctx, other, first.job.ID); !errors.Is(err, agents.ErrNotFound) {
		t.Fatalf("cross-account job read: %v", err)
	}
	conflicting := req
	conflicting.Command = []string{"different"}
	if _, err := s.CreateSandboxJob(ctx, admission, "job-key", conflicting, time.Now().Add(time.Hour)); !errors.Is(err, agents.ErrSandboxJobKeyReused) {
		t.Fatalf("changed submission: %v", err)
	}

	claimed, err := s.ClaimSandboxJob(ctx)
	if err != nil || claimed.ID != first.job.ID || claimed.Lease == "" {
		t.Fatalf("claim %+v, %v", claimed, err)
	}
	if _, err := s.ClaimSandboxJob(ctx); !errors.Is(err, agents.ErrNotFound) {
		t.Fatalf("competing claim: %v", err)
	}
	claimed.State = api.SandboxJobArchiving
	if err := s.SaveSandboxJob(ctx, claimed, 0, true); err != nil {
		t.Fatal(err)
	}
	if _, err := s.ClaimSandboxJobWithoutArchiving(ctx); !errors.Is(err, agents.ErrNotFound) {
		t.Fatalf("ordinary worker claimed an archive write: %v", err)
	}
	claimed, err = s.ClaimSandboxJob(ctx)
	if err != nil || claimed.State != api.SandboxJobArchiving {
		t.Fatalf("archive claim = %+v, %v", claimed, err)
	}
	claimed.State = api.SandboxJobSavingArchive
	lateArchiveID := uuid.NewString()
	claimed.Progress.ArchiveAttemptSnapshotID = lateArchiveID
	if err := s.SaveSandboxJob(ctx, claimed, 0, false); err != nil {
		t.Fatal(err)
	}
	if _, err := pool.Exec(ctx, "UPDATE sandbox_jobs SET lease_until = now() + interval '10 seconds' WHERE id = $1", claimed.ID); err != nil {
		t.Fatal(err)
	}
	if err := s.RenewSandboxJobLease(ctx, claimed.ID, "different-worker"); !errors.Is(err, agents.ErrSandboxJobLeaseLost) {
		t.Fatalf("wrong worker renewed the lease: %v", err)
	}
	if err := s.RenewSandboxJobLease(ctx, claimed.ID, claimed.Lease); err != nil {
		t.Fatalf("archive renewal: %v", err)
	}
	var extended bool
	if err := pool.QueryRow(ctx, "SELECT lease_until > now() + interval '1 minute' FROM sandbox_jobs WHERE id = $1", claimed.ID).Scan(&extended); err != nil || !extended {
		t.Fatalf("lease extended = %v, %v", extended, err)
	}
	lateReservation := agents.SnapshotReservation{
		AccountID: account, SandboxID: claimed.SandboxID, SnapshotID: lateArchiveID,
		MaxBytes: 256, QuotaBytes: 1024, ExpiresAt: time.Now().Add(time.Hour),
	}
	pending, err := s.ReserveSandboxSnapshot(ctx, lateReservation)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := s.CancelSandboxJob(ctx, account, claimed.ID); err != nil {
		t.Fatal(err)
	}
	if err := s.RenewSandboxJobLease(ctx, claimed.ID, claimed.Lease); !errors.Is(err, agents.ErrSandboxJobLeaseLost) {
		t.Fatalf("lease renewal after cancellation: %v", err)
	}
	claimed.State = api.SandboxJobStarting
	if err := s.SaveSandboxJob(ctx, claimed, 0, false); !errors.Is(err, agents.ErrSandboxJobLeaseLost) {
		t.Fatalf("dispatch checkpoint after cancellation: %v", err)
	}
	claimed.State = api.SandboxJobClosing
	claimed.Progress.FinishState = api.SandboxJobSucceeded
	if err := s.SaveSandboxJob(ctx, claimed, 0, true); !errors.Is(err, agents.ErrSandboxJobLeaseLost) {
		t.Fatalf("completion after cancellation: %v", err)
	}
	var snapshots []agents.SandboxSnapshot
	for range 2 {
		const size = 256
		archive, err := s.ReserveSandboxSnapshot(ctx, agents.SnapshotReservation{
			AccountID: account, SandboxID: claimed.SandboxID, SnapshotID: uuid.NewString(),
			MaxBytes: size, QuotaBytes: 1024, ExpiresAt: time.Now().Add(time.Hour),
		})
		if err != nil {
			t.Fatal(err)
		}
		if err := s.CompleteSandboxSnapshot(ctx, archive.ID, size, strings.Repeat("a", 64)); err != nil {
			t.Fatal(err)
		}
		snapshots = append(snapshots, archive)
	}
	if err := s.ReleaseSandboxJob(ctx, claimed.ID, "stale-worker", snapshots[1].ID); !errors.Is(err, agents.ErrSandboxJobLeaseLost) {
		t.Fatalf("discard without current lease: %v", err)
	}
	if err := s.ReleaseSandboxJob(ctx, claimed.ID, claimed.Lease, snapshots[0].ID); err != nil {
		t.Fatal(err)
	}
	for i, archive := range snapshots {
		got, err := s.SandboxSnapshot(ctx, account, archive.ID)
		if err != nil || (got.DeleteRequestedAt != nil) != (i == 0) {
			t.Fatalf("archive %s deletion = %v, %v", archive.ID, got.DeleteRequestedAt, err)
		}
	}
	again, err := s.ClaimSandboxJob(ctx)
	if err != nil || !again.CancelRequested || again.Lease == claimed.Lease ||
		again.State != api.SandboxJobSavingArchive || again.Progress.FinishState != "" {
		t.Fatalf("reclaim %+v, %v", again, err)
	}
	again.State = api.SandboxJobClosing
	again.Progress.FinishState = api.SandboxJobCancelled
	if err := s.SaveSandboxJob(ctx, again, 0, true); err != nil {
		t.Fatal(err)
	}
	// The writer may still be uploading, so the canceled pending row
	// stays until its pending TTL even though completion is fenced.
	assertSweepable := func(wantLate bool) {
		t.Helper()
		due, err := s.SweepableSandboxSnapshots(ctx, time.Hour, 10)
		if err != nil {
			t.Fatal(err)
		}
		wanted := map[string]bool{snapshots[0].ID: true}
		if wantLate {
			wanted[lateArchiveID] = true
		}
		for _, archive := range due {
			if !wanted[archive.ID] {
				t.Fatalf("unrelated or pending archive selected for deletion: %+v", archive)
			}
			delete(wanted, archive.ID)
		}
		if len(wanted) != 0 {
			t.Fatalf("archives missing from sweep: %v", wanted)
		}
	}
	assertSweepable(false)
	digest := strings.Repeat("b", 64)
	if err := s.CompleteReservedSandboxSnapshot(ctx, lateArchiveID, pending.StorageKey+".previous", 256, digest, nil); !errors.Is(err, agents.ErrSnapshotUnavailable) {
		t.Fatalf("completed an unmatched reservation: %v", err)
	}
	assertSweepable(false)
	if err := s.CompleteReservedSandboxSnapshot(ctx, lateArchiveID, pending.StorageKey, 256, digest, nil); !errors.Is(err, agents.ErrSnapshotUnavailable) {
		t.Fatalf("completed a canceled pending archive: %v", err)
	}
	assertSweepable(true)
	if err := s.DeleteReservedSandboxSnapshot(ctx, lateArchiveID, pending.StorageKey); err != nil {
		t.Fatal(err)
	}
	if _, err := s.ReserveSandboxSnapshot(ctx, lateReservation); !errors.Is(err, agents.ErrSnapshotUnavailable) {
		t.Fatalf("reopened a canceled archive after sweeping: %v", err)
	}
	replacement := lateReservation
	replacement.SnapshotID = uuid.NewString()
	replacement.QuotaBytes = 3 * lateReservation.MaxBytes
	next, err := s.ReserveSandboxSnapshot(ctx, replacement)
	if err != nil || next.ReservedBytes != replacement.MaxBytes {
		t.Fatalf("the next archive could not use the released quota: %+v, %v", next, err)
	}
}

func TestSandboxJobWorkspaceRerunBindsReplayToCapturedSource(t *testing.T) {
	pool := open(t)
	ctx := t.Context()
	store := agents.New(pool)
	const size = 256
	digest := strings.Repeat("a", 64)
	expires := time.Now().Add(time.Hour)
	source, _, err := store.ReserveSandboxSourceSnapshot(ctx, agents.SnapshotReservation{
		AccountID: account, SnapshotID: uuid.NewString(), MaxBytes: size, QuotaBytes: size, ExpiresAt: expires,
	}, digest)
	if err != nil {
		t.Fatal(err)
	}
	if err := store.CompleteSandboxSnapshot(ctx, source.ID, size, digest); err != nil {
		t.Fatal(err)
	}
	admission := sandboxAdmission(agents.SandboxAdmission{QueuedMax: 1, WorkspaceSnapshotID: source.ID})
	req := agents.SandboxJobInput{
		CreateSandboxJobRequest: api.CreateSandboxJobRequest{SnapshotID: source.ID, Command: []string{"test"}},
		RerunOf:                 uuid.NewString(),
		WorkspaceSource:         &api.SandboxJobWorkspaceSource{SandboxID: uuid.NewString(), Workdir: "/workspace/project"},
	}

	const key = "edited-workspace"
	type result struct {
		job agents.SandboxJob
		err error
	}
	submitted := make(chan result, 2)
	start := make(chan struct{})
	for range 2 {
		go func() {
			<-start
			job, err := store.CreateSandboxJob(ctx, admission, key, req, expires)
			submitted <- result{job, err}
		}()
	}
	close(start)
	first, second := <-submitted, <-submitted
	if first.err != nil || second.err != nil || first.job.ID != second.job.ID || first.job.SandboxID != second.job.SandboxID {
		t.Fatalf("concurrent workspace reruns = %+v and %+v", first, second)
	}
	rows, err := store.Sandboxes(ctx, account, agents.SandboxFilter{Limit: 10})
	if err != nil || len(rows) != 1 || rows[0].WorkspaceSnapshotID != source.ID {
		t.Fatalf("workspace rerun sessions = %+v, %v", rows, err)
	}
	conflicting := req
	conflicting.SnapshotID = uuid.NewString()
	if _, err := store.CreateSandboxJob(ctx, admission, key, conflicting, expires); !errors.Is(err, agents.ErrSandboxJobKeyReused) {
		t.Fatalf("a different snapshot reused the original key: %v", err)
	}
	conflicting = req
	conflicting.Secrets = []api.SandboxJobSecretRef{{Env: "TOKEN", Reference: "project/test/TOKEN"}}
	if _, err := store.CreateSandboxJob(ctx, admission, key, conflicting, expires); !errors.Is(err, agents.ErrSandboxJobKeyReused) {
		t.Fatalf("a different secret choice reused the original key: %v", err)
	}
}

func TestSandboxJobPruneExpiresCheckoutReceipts(t *testing.T) {
	pool, store := agentdFixture(t)
	ctx := t.Context()
	const expired = agents.SandboxCheckoutReceiptPrefix + "expired"
	const live = agents.SandboxCheckoutReceiptPrefix + "live"
	const unrelated = "unrelated expired receipt"
	if _, err := pool.Exec(ctx, `INSERT INTO idempotency_keys (account_id, key, response_status, response_body, created_at)
		VALUES ($1, $2, 200, ''::bytea, now() - interval '25 hours'),
		       ($1, $3, 200, ''::bytea, now() - interval '23 hours'),
		       ($1, $4, 200, ''::bytea, now() - interval '25 hours')`,
		account, expired, live, unrelated); err != nil {
		t.Fatal(err)
	}
	if err := store.PruneSandboxJobs(ctx); err != nil {
		t.Fatal(err)
	}
	var expiredCount, keptCount int
	if err := pool.QueryRow(ctx, `SELECT count(*) FILTER (WHERE key = $2), count(*) FILTER (WHERE key IN ($3, $4))
		FROM idempotency_keys WHERE account_id = $1`, account, expired, live, unrelated).Scan(&expiredCount, &keptCount); err != nil {
		t.Fatal(err)
	}
	if expiredCount != 0 || keptCount != 2 {
		t.Fatalf("after prune: %d expired checkout receipts, %d current or unrelated receipts", expiredCount, keptCount)
	}
}

func TestSandboxJobPruneExpiresWorkspaceCaptureReceipts(t *testing.T) {
	pool, store := agentdFixture(t)
	ctx := t.Context()
	names := []string{
		"sandbox workspace capture\n", "sandbox workspace dispatch\n",
		"sandbox workspace completed\n", "sandbox workspace cancellation\n",
	}
	for _, name := range names {
		if _, err := pool.Exec(ctx, `INSERT INTO idempotency_keys (account_id, key, response_status, response_body, created_at)
			VALUES ($1, $2 || 'old', 204, ''::bytea, now() - interval '25 hours'),
			       ($1, $2 || 'current', 204, ''::bytea, now() - interval '23 hours')`, account, name); err != nil {
			t.Fatal(err)
		}
	}
	if err := store.PruneSandboxJobs(ctx); err != nil {
		t.Fatal(err)
	}
	var expired, live int
	if err := pool.QueryRow(ctx, `SELECT count(*) FILTER (WHERE key LIKE '%old'), count(*) FILTER (WHERE key LIKE '%current')
		FROM idempotency_keys WHERE account_id = $1`, account).Scan(&expired, &live); err != nil {
		t.Fatal(err)
	}
	if expired != 0 || live != len(names) {
		t.Fatalf("after prune: %d expired receipts, %d current receipts", expired, live)
	}
}

func TestSandboxJobKeepsSourceLiveThroughStartup(t *testing.T) {
	store := agents.New(open(t))
	ctx := t.Context()
	now := time.Now().UTC().Truncate(time.Second)
	originalExpiry, sandboxExpiry := now.Add(time.Minute), now.Add(time.Hour)
	digest := strings.Repeat("a", 64)
	source, _, err := store.ReserveSandboxSourceSnapshot(ctx, agents.SnapshotReservation{
		AccountID: account, SnapshotID: uuid.NewString(), MaxBytes: 128, QuotaBytes: 128, ExpiresAt: originalExpiry,
	}, digest)
	if err != nil {
		t.Fatal(err)
	}
	if err := store.CompleteSandboxSourceSnapshot(ctx, source.ID, source.StorageKey, 128, digest, 32); err != nil {
		t.Fatal(err)
	}
	admission := sandboxAdmission(agents.SandboxAdmission{WorkspaceSnapshotID: source.ID, ExpiresAt: sandboxExpiry})
	job, err := store.CreateSandboxJob(ctx, admission, "retain-source", agents.SandboxJobInput{
		CreateSandboxJobRequest: api.CreateSandboxJobRequest{SnapshotID: source.ID, Command: []string{"test"}},
		SourceSnapshot:          &api.SandboxSnapshot{ID: source.ID, ExpiresAt: originalExpiry},
	}, sandboxExpiry.Add(time.Hour))
	if err != nil || job.Request.SourceSnapshot == nil || !job.Request.SourceSnapshot.ExpiresAt.Equal(sandboxExpiry) {
		t.Fatalf("job receipt = %+v, %v", job.Request.SourceSnapshot, err)
	}
	retained, err := store.SandboxSnapshot(ctx, account, source.ID)
	if err != nil || !retained.ExpiresAt.Equal(sandboxExpiry) {
		t.Fatalf("retained source = %+v, %v", retained, err)
	}
	claim, found, err := store.ClaimSandbox(ctx, "job-source-agentd", uuid.NewString(), ttl, maxLive(10))
	if err != nil || !found || claim.WorkspaceMissing || claim.WorkspaceKey != source.StorageKey {
		t.Fatalf("startup claim = %+v, found=%v, %v", claim, found, err)
	}
}

func TestSandboxJobKeepsSubSecondDelay(t *testing.T) {
	ctx := t.Context()
	pool := open(t)
	s := agents.New(pool)
	_, err := s.CreateSandboxJob(ctx, sandboxAdmission(agents.SandboxAdmission{QueuedMax: 1}), "quick", agents.SandboxJobInput{CreateSandboxJobRequest: api.CreateSandboxJobRequest{
		SandboxCheckoutRequest: api.SandboxCheckoutRequest{Repository: "acme/api"}, Command: []string{"true"},
	}}, time.Now().Add(time.Hour))
	if err != nil {
		t.Fatal(err)
	}
	job, err := s.ClaimSandboxJob(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if err = s.SaveSandboxJob(ctx, job, 500*time.Millisecond, true); err != nil {
		t.Fatal(err)
	}
	var wait float64
	if err = pool.QueryRow(ctx, `SELECT extract(epoch FROM next_at-updated_at)::float8 FROM sandbox_jobs WHERE id=$1 AND account_id=$2`, job.ID, account).Scan(&wait); err != nil || wait != 0.5 {
		t.Fatalf("wait %v %v", wait, err)
	}
}
