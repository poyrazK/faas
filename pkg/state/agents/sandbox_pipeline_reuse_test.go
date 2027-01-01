package agents_test

import (
	"errors"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/state/agents"
)

func TestSandboxJobPipelineReuse(t *testing.T) {
	ctx := t.Context()
	pool := open(t)
	s := agents.New(pool)
	check := func(err error) {
		t.Helper()
		if err != nil {
			t.Fatal(err)
		}
	}
	exec := func(q string, args ...any) { t.Helper(); _, err := pool.Exec(ctx, q, args...); check(err) }
	app, otherApp, build := uuid.NewString(), uuid.NewString(), uuid.NewString()
	// Keep all the distinct producers below open while testing reuse.
	exec(`UPDATE accounts SET plan=$1 WHERE id=$2`, api.PlanScale, account)
	exec(`INSERT INTO apps(id,account_id,slug) VALUES ($1,$2,'ci'),($3,$2,'other')`, app, account, otherApp)
	exec(`INSERT INTO deployments(id,app_id,status,rootfs_key) VALUES ($1,$2,'live','apps/ci/rootfs')`, build, app)
	template, err := s.CreateSandboxTemplate(ctx, account, "tools", app, agents.SandboxTemplateSpec{ReadyTimeoutSec: 60})
	check(err)
	boot := &agents.SandboxJobTemplateBuild{BuildID: build, SandboxTemplateSpec: agents.SandboxTemplateSpec{ReadyTimeoutSec: 60}}
	a := sandboxAdmission(agents.SandboxAdmission{NetworkMode: api.SandboxNetworkNone, TemplateID: template, TemplateBuild: boot, Preset: "template", ImageRef: "template:tools"})
	sha := strings.Repeat("a", 40)
	makeStage := func(app string, ttl int) agents.SandboxWorkflowStage {
		t.Helper()
		st := agents.SandboxWorkflowStage{AccountID: account, AppID: app, Target: api.WorkflowSandboxStep{Definition: "compile", Revision: 1}, SandboxJobStageLink: agents.SandboxJobStageLink{RunID: uuid.NewString(), StepName: "build"}}
		exec(`INSERT INTO workflow_runs(id,app_id,status,workflow_name) VALUES ($1,$2,'running','ci')`, st.RunID, app)
		check(s.EnqueueSandboxWorkflowStage(ctx, st))
		_, err := s.LockSandboxPipelinePlan(ctx, st, &agents.SandboxPipelinePlan{Check: api.SandboxPipelineCheck{
			Budget: &api.SandboxPipelineBudget{MaxDurationSeconds: 30}, Stages: []api.SandboxPipelineStage{{Name: "build", RAMMB: 1024, TimeoutSeconds: 30, ReuseTTLSeconds: ttl}},
		}})
		check(err)
		return st
	}
	zero := 0
	rule := api.SandboxJobQuarantine{Name: "slow", Reason: "timing", ExpiresAt: time.Now().UTC().Add(time.Hour)}
	input := func(st agents.SandboxWorkflowStage) agents.SandboxJobInput {
		return agents.SandboxJobInput{CreateSandboxJobRequest: api.CreateSandboxJobRequest{SandboxCheckoutRequest: api.SandboxCheckoutRequest{Repository: "acme/api", InstallationID: 3, Ref: sha},
			JUnitFile: "tests.xml", TestGate: &api.SandboxJobTestGate{Mode: "fail", MaxFailures: &zero, Quarantine: []api.SandboxJobQuarantine{rule}},
			Template: "tools", Command: []string{"compile"}, RAMMB: 1024, TimeoutSeconds: 30, Artifact: "dist", OutputFile: "out.json", Network: &api.SandboxNetwork{Mode: api.SandboxNetworkNone}},
			EffectiveNetwork: &api.SandboxNetwork{Mode: api.SandboxNetworkNone}, TemplateID: template, TemplateBuild: boot,
			WorkflowStage: &st.SandboxJobStageLink, Definition: &api.SandboxJobDefinitionRef{Name: "compile", Revision: 1}, PipelineDecision: &api.SandboxPipelineDecision{Reason: "unconditional"}}
	}
	create := func(st agents.SandboxWorkflowStage, req agents.SandboxJobInput) (agents.SandboxJob, error) {
		return s.CreateSandboxJob(ctx, a, st.Key(), req, time.Now().Add(time.Hour))
	}
	submit := func(st agents.SandboxWorkflowStage) agents.SandboxJob {
		t.Helper()
		job, err := create(st, input(st))
		check(err)
		return job
	}
	report := func(st agents.SandboxWorkflowStage) agents.SandboxPipelineReport {
		t.Helper()
		r, err := s.SandboxPipelineReports(ctx, account, st.RunID)
		check(err)
		return r[0]
	}
	first, second := makeStage(app, 3600), makeStage(app, 3600)
	type outcome struct {
		job agents.SandboxJob
		err error
	}
	done := make(chan outcome, 2)
	for _, st := range []agents.SandboxWorkflowStage{first, second} {
		go func() { j, err := create(st, input(st)); done <- outcome{j, err} }()
	}
	x, y := <-done, <-done
	check(x.err)
	check(y.err)
	if x.job.ID != y.job.ID || x.job.SandboxID != y.job.SandboxID {
		t.Fatal("concurrent admission created duplicate VMs")
	}
	if x.job.Request.WorkflowStage.RunID != first.RunID {
		first, second = second, first
	}
	shared := report(second)
	usage, err := s.SetSandboxPipelineAppPolicy(ctx, account, app, &api.SandboxPipelineUsagePolicy{DailyRuns: 1, OnExceeded: "reject"})
	check(err)
	if usage.App.Runs != 1 || usage.App.ReservedComputeMBMillis != 30*1024*1000 {
		t.Fatalf("charged a joined execution %+v", usage)
	}
	if len(shared.Attempts) != 0 || len(shared.Receipts) != 1 || shared.Receipts[0].Mode != api.SandboxPipelineJoined || *shared.Balance().DurationMS != 30000 || submit(second).ID != x.job.ID {
		t.Fatalf("join %+v", shared)
	}
	check(s.CancelUnsharedPipelineJob(ctx, account, x.job.ID))
	head, err := s.ClaimSandboxJob(ctx)
	check(err)
	if head.ID != x.job.ID || head.CancelRequested {
		t.Fatal("owner cancellation killed shared work")
	}
	snap, err := s.ReserveSandboxSnapshot(ctx, agents.SnapshotReservation{SnapshotID: uuid.NewString(), AccountID: account, SandboxID: head.SandboxID, MaxBytes: 500, QuotaBytes: 4096, ExpiresAt: time.Now().Add(time.Hour)})
	check(err)
	digest := strings.Repeat("b", 64)
	check(s.CompleteSandboxSnapshot(ctx, snap.ID, 100, digest))
	head.State = api.SandboxJobSucceeded
	head.Progress.Checkout = &api.SandboxCheckout{CommitSHA: sha}
	head.Progress.Archive = &api.PersistSandboxWorkspaceResponse{SnapshotID: snap.ID, Bytes: 100, SHA256: digest, ExpiresAt: snap.ExpiresAt}
	head.Progress.Outputs = api.SandboxJobOutputs{"ok": []byte("true")}
	head.Progress.Quality = &api.SandboxJobQuality{Passed: true, Checked: 1, TestGate: &api.SandboxJobTestGateResult{
		Mode: "fail", Outcome: "passed", ReportStatus: "parsed", EvaluatedAt: time.Now().UTC(), Executed: 1, Failures: 1,
		Quarantined: []api.SandboxJobQuarantinedTest{{SandboxJobQuarantine: rule, Outcome: "failed"}},
	}}
	check(s.SaveSandboxJob(ctx, head, 0, true))
	check(s.SettleSandboxPipelineAttempt(ctx, head))
	check(s.FinishSandboxWorkflowStage(ctx, first))
	claim, err := s.ClaimSandboxWorkflowStage(ctx)
	check(err)
	if claim.EventName() != second.EventName() || claim.Receipt == nil || claim.Receipt.Mode != api.SandboxPipelineJoined || claim.Decision.Reason != "unconditional" {
		t.Fatalf("follower claim %+v", claim)
	}
	exec(`INSERT INTO workflow_events(run_id,event_name) VALUES ($1,$2)`, second.RunID, second.EventName())
	check(s.FinishSandboxWorkflowStage(ctx, claim))
	if !report(second).Receipts[0].Delivered {
		t.Fatal("lost delivery")
	}
	next := second
	next.StepName = "verify"
	next.PreviousJobID = head.ID
	check(s.EnqueueSandboxWorkflowStage(ctx, next))
	allowed, err := s.SandboxPipelineSharedInput(ctx, next, "build")
	check(err)
	if !allowed {
		t.Fatal("shared artifact not bound to downstream stage")
	}
	check(s.FinishSandboxWorkflowStage(ctx, next))
	cached := makeStage(app, 60)
	if job := submit(cached); job.ID != head.ID || report(cached).Receipts[0].Mode != api.SandboxPipelineReused || !job.Progress.Quality.Passed || job.Progress.Archive.SnapshotID != snap.ID {
		t.Fatal("successful result not reused")
	}
	usage, err = s.SetSandboxPipelineAppPolicy(ctx, account, app, nil)
	check(err)
	if usage.App.Runs != 1 || usage.App.ReservedComputeMBMillis != 0 || usage.App.UsedComputeMBMillis != 0 {
		t.Fatalf("reused result consumed allowance %+v", usage)
	}
	if submit(makeStage(otherApp, 60)).ID == head.ID || submit(makeStage(app, 0)).ID == head.ID {
		t.Fatal("shared outside app or without opt-in")
	}
	modified := makeStage(app, 3600)
	req := input(modified)
	req.PreviousOutputs = api.SandboxJobOutputs{"n": []byte("2")}
	distinct, err := create(modified, req)
	check(err)
	if distinct.ID == head.ID {
		t.Fatal("ignored previous outputs")
	}
	// A result that depends on the event must never reach another run.
	eventful := makeStage(app, 3600)
	req = input(eventful)
	req.GitHubEvent = &agents.SandboxJobGitHubEvent{Name: "push"}
	if _, err := create(eventful, req); api.AsProblem(err) == nil {
		t.Fatalf("reused a result across events: %v", err)
	}
	// Different snapshot IDs with the same bytes are interchangeable.
	// Neither a new checksum nor a different definition revision can join.
	fromSnapshot := func(hash string, revision int) string {
		t.Helper()
		st := makeStage(app, 3600)
		src, err := s.ReserveSandboxSnapshot(ctx, agents.SnapshotReservation{SnapshotID: uuid.NewString(), AccountID: account, SandboxID: head.SandboxID, MaxBytes: 500, QuotaBytes: 4096, ExpiresAt: time.Now().Add(time.Hour)})
		check(err)
		check(s.CompleteSandboxSnapshot(ctx, src.ID, 100, hash))
		admission := a
		admission.WorkspaceSnapshotID = src.ID
		plan := input(st)
		plan.Definition.Revision = revision
		plan.SandboxCheckoutRequest = api.SandboxCheckoutRequest{}
		plan.SnapshotID = src.ID
		plan.SourceSnapshot = &api.SandboxSnapshot{ID: src.ID, SHA256: hash}
		got, err := s.CreateSandboxJob(ctx, admission, st.Key(), plan, time.Now().Add(time.Hour))
		check(err)
		return got.ID
	}
	original := fromSnapshot(digest, 1)
	if original == head.ID || fromSnapshot(digest, 1) != original || fromSnapshot(strings.Repeat("c", 64), 1) == original || fromSnapshot(digest, 2) == original {
		t.Fatal("snapshot reuse must match checksum and revision")
	}
	exec(`UPDATE sandbox_jobs SET updated_at=now()-interval '10 minutes' WHERE id=$1`, head.ID)
	if submit(makeStage(app, 3600)).ID != head.ID {
		t.Fatal("hit refreshed or replaced producer")
	}
	expired := submit(makeStage(app, 60))
	if expired.ID == head.ID {
		t.Fatal("ignored shorter caller TTL")
	}
	// A replacement cancelled before starting cannot seed further reuse.
	check(s.CancelUnsharedPipelineJob(ctx, account, expired.ID))
	exec(`UPDATE sandbox_jobs SET progress=jsonb_set(progress,'{quality,passed}','false') WHERE id=$1`, head.ID)
	failedGate := submit(makeStage(app, 3600))
	if failedGate.ID == head.ID {
		t.Fatal("reused a failed quality gate")
	}
	check(s.CancelUnsharedPipelineJob(ctx, account, failedGate.ID))
	exec(`UPDATE sandbox_jobs SET progress=jsonb_set(progress,'{quality,passed}','true') WHERE id=$1`, head.ID)
	exec(`UPDATE sandbox_jobs SET progress=jsonb_set(progress,'{quality,test_gate,quarantined,0,expires_at}','"2000-01-01T00:00:00Z"') WHERE id=$1`, head.ID)
	if submit(cached).ID != head.ID {
		t.Fatal("expiry changed an existing consumer receipt")
	}
	newConsumer := submit(makeStage(app, 3600))
	if newConsumer.ID == head.ID {
		t.Fatal("reused a result with an expired quarantine")
	}
	check(s.CancelUnsharedPipelineJob(ctx, account, newConsumer.ID))
	exec(`UPDATE sandbox_jobs SET progress=progress #- '{quality,test_gate}' WHERE id=$1`, head.ID)
	missing := submit(makeStage(app, 3600))
	if missing.ID == head.ID {
		t.Fatal("reused a result missing the required test verdict")
	}
	check(s.CancelUnsharedPipelineJob(ctx, account, missing.ID))
	exec(`UPDATE sandbox_jobs SET progress=jsonb_set(progress,'{quality}',$2::jsonb) WHERE id=$1`, head.ID, head.Progress.Quality)
	exec(`UPDATE sandbox_workspace_snapshots SET delete_requested_at=now() WHERE id=$1`, snap.ID)
	fresh := submit(makeStage(app, 3600))
	if fresh.ID == head.ID {
		t.Fatal("reused an unavailable artifact")
	}
	check(s.CancelUnsharedPipelineJob(ctx, account, fresh.ID))
	after, err := s.SandboxJob(ctx, account, fresh.ID)
	check(err)
	if !after.CancelRequested {
		t.Fatal("did not cancel unshared producer")
	}
	if _, err := s.SandboxPipelineReports(ctx, other, cached.RunID); !errors.Is(err, agents.ErrNotFound) {
		t.Fatal("receipt crossed accounts")
	}
}
