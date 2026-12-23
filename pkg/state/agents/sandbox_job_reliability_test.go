package agents_test

import (
	"strings"
	"testing"
	"time"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/state/agents"
)

func TestSandboxJobReliabilityHistory(t *testing.T) {
	ctx := t.Context()
	pool := open(t)
	store := agents.New(pool)
	check := func(err error) {
		t.Helper()
		if err != nil {
			t.Fatal(err)
		}
	}
	spec := api.CreateSandboxJobRequest{Command: []string{"test"}, JUnitFile: "reports/junit.xml"}
	d, err := store.PutSandboxJobDefinition(ctx, account, "ci", spec)
	check(err)
	ref := d.SandboxJobDefinitionRef
	got, err := store.SandboxJobDefinition(ctx, account, "ci", 0)
	check(err)
	if got.Spec.JUnitFile != spec.JUnitFile {
		t.Fatal("JUnit setting lost")
	}
	req := agents.SandboxJobInput{CreateSandboxJobRequest: spec, Definition: &ref, EffectiveNetwork: &api.SandboxNetwork{Mode: api.SandboxNetworkNone}}
	req.Repository = "acme/api"
	_, err = store.CreateSandboxJob(ctx, sandboxAdmission(agents.SandboxAdmission{}), "test", req, time.Now().Add(time.Hour))
	check(err)
	history := func(acct string, r api.SandboxJobDefinitionRef) []agents.SandboxJobReliabilityRun {
		t.Helper()
		rows, err := store.SandboxJobReliabilityHistory(ctx, acct, r)
		check(err)
		return rows
	}
	if len(history(account, ref)) != 0 {
		t.Fatal("in-flight job included")
	}
	j, err := store.ClaimSandboxJob(ctx)
	check(err)
	j.State = api.SandboxJobFailed
	j.Progress.Checkout = &api.SandboxCheckout{Repository: req.Repository, CommitSHA: strings.Repeat("a", 40)}
	j.Progress.FailedAttemptMS = []int64{1234, 456}
	j.Progress.TimeoutSeconds = 120
	j.Progress.Steps = []api.SandboxJobStepResult{{Name: "test", Attempts: 1, AttemptHistory: []api.SandboxJobStepAttempt{{Attempt: 1, DurationMS: 456}}}}
	j.Progress.Outcome = &api.SandboxJobOutcome{Category: api.SandboxJobOutcomeCommand}
	j.Progress.Failure = &api.SandboxJobFailure{Phase: api.SandboxJobPhaseCommand, Code: api.SandboxJobFailureCommandExit,
		Message: "private failure details", NextAction: "private action"}
	j.Progress.JUnit = &agents.SandboxJobJUnit{Status: "parsed", Totals: &agents.SandboxJobJUnitTotals{Executed: 1, Errors: 1}, Cases: []agents.SandboxJobTestCase{{Name: "case", Failed: true, Errored: true}}}
	j.Progress.Outputs = api.SandboxJobOutputs{"private": []byte("42")}
	j.Progress.Logs.Stdout = []byte("private")
	check(store.SaveSandboxJob(ctx, j, 0, true))
	rows := history(account, ref)
	if len(rows) != 1 || rows[0].ID != j.ID || rows[0].RAMMB != 1024 || rows[0].Repository != req.Repository || rows[0].Network == "" {
		t.Fatalf("projection %+v", rows)
	}
	p := rows[0].Progress
	if p.Failure == nil || p.Failure.Phase != api.SandboxJobPhaseCommand || p.Failure.Code != api.SandboxJobFailureCommandExit ||
		p.Failure.Message != "" || p.Failure.NextAction != "" {
		t.Fatalf("failure projection %+v", p.Failure)
	}
	if p.Checkout == nil || p.Checkout.CommitSHA != j.Progress.Checkout.CommitSHA || p.JUnit == nil || len(p.JUnit.Cases) != 1 || !p.JUnit.Cases[0].Failed ||
		len(p.FailedAttemptMS) != 2 || p.Outcome == nil || p.Outcome.Category != "command" || len(p.Logs.Stdout) != 0 || p.Outputs != nil {
		t.Fatalf("progress %+v", p)
	}
	if len(history(other, ref)) != 0 || len(history(account, api.SandboxJobDefinitionRef{Name: "ci", Revision: 2})) != 0 || len(history(account, api.SandboxJobDefinitionRef{Name: "other", Revision: 1})) != 0 {
		t.Fatal("history crossed owner or revision")
	}
	// A cancellation newer than the completed job must not consume a slot
	// in the simulation window. Reliability still accounts for both.
	cancelled, err := store.CreateSandboxJob(ctx, sandboxAdmission(agents.SandboxAdmission{}), "cancelled", req, time.Now().Add(time.Hour))
	check(err)
	_, err = pool.Exec(ctx, `UPDATE sandbox_jobs SET state='cancelled' WHERE id=$1`, cancelled.ID)
	check(err)
	completed, err := store.SandboxJobSimulationHistory(ctx, account, ref, 1)
	check(err)
	if len(history(account, ref)) != 2 || len(completed) != 1 || completed[0].ID != j.ID {
		t.Fatalf("completed history %+v", completed)
	}
	report := completed[0].Progress.JUnit
	if p := completed[0].Progress; p.TimeoutSeconds != 120 || len(p.Steps) != 1 || len(p.Steps[0].AttemptHistory) != 1 || p.Steps[0].AttemptHistory[0].DurationMS != 456 || len(p.Logs.Stdout) != 0 || p.Outputs != nil {
		t.Fatalf("unexpected simulation evidence %+v", p)
	}
	if report == nil || report.Totals == nil || report.Totals.Errors != 1 || !report.Cases[0].Errored {
		t.Fatalf("missing error evidence %+v", report)
	}
	_, err = pool.Exec(ctx, `UPDATE sandbox_jobs SET expires_at=now()-interval '1 second' WHERE id=$1`, cancelled.ID)
	check(err)
	_, err = pool.Exec(ctx, `UPDATE sandbox_jobs SET expires_at=now()-interval '1 second' WHERE id=$1`, j.ID)
	check(err)
	if len(history(account, ref)) != 0 {
		t.Fatal("expired receipt included")
	}
}
