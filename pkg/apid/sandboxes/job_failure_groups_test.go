package sandboxes

import (
	"encoding/json"
	"fmt"
	"reflect"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/ci"
	agentstore "github.com/onebox-faas/faas/pkg/state/agents"
)

func failureReceipt(id, step string, codes ...int) agentstore.SandboxJobReliabilityRun {
	start := time.Unix(1800000000, 0).UTC()
	result := api.SandboxJobStepResult{Name: step, Attempts: len(codes)}
	for i, code := range codes {
		end := start.Add(250 * time.Millisecond)
		a := api.SandboxJobStepAttempt{Attempt: i + 1, StartedAt: start, FinishedAt: &end, DurationMS: 250, ExitCode: &code, State: api.SandboxJobFailed}
		if code == 0 {
			a.State = api.SandboxJobSucceeded
		}
		if i+1 < len(codes) {
			retry := end.Add(5 * time.Second)
			a.RetryAt = &retry
			start = retry
		}
		result.State, result.FinishedAt, result.ExitCode = a.State, a.FinishedAt, a.ExitCode
		result.AttemptHistory = append(result.AttemptHistory, a)
	}
	result.StartedAt = &result.AttemptHistory[0].StartedAt
	return agentstore.SandboxJobReliabilityRun{ID: id, State: result.State, RAMMB: 1024, Progress: agentstore.SandboxJobProgress{
		Steps: []api.SandboxJobStepResult{result}, Outcome: &api.SandboxJobOutcome{Category: api.SandboxJobOutcomeCommand}}}
}

func TestSandboxJobFailureGrouping(t *testing.T) {
	spec := api.CreateSandboxJobRequest{Steps: []api.SandboxJobStep{{Name: "test"}, {Name: "build"}}}
	runs := []agentstore.SandboxJobReliabilityRun{
		failureReceipt("latest", "test", 7, 7, 75), failureReceipt("older", "test", 7, 75),
		failureReceipt("recovered", "test", 7, 7, 0), failureReceipt("different", "build", 7),
		failureReceipt("signal", "test", 7),
	}
	runs[4].Progress.Steps[0].AttemptHistory[0].Signal = 9
	groups, omitted := jobFailureGroups(spec, runs)
	if omitted != 0 || len(groups) != 4 {
		t.Fatalf("groups %+v", groups)
	}
	seven, last := groups[0], groups[1]
	if seven.Step != "test" || seven.ExitCode != 7 || seven.Status != "intermittent" || seven.AffectedJobs != 3 || seven.ConsecutiveFailures != 0 ||
		seven.RetryRecoveries != 1 || seven.FailedAttempts != 5 || seven.FailedComputeMBSeconds == nil || *seven.FailedComputeMBSeconds != 1280 ||
		len(seven.Jobs) != 3 || !seven.Jobs[2].RetryRecovered || seven.Jobs[0].JobPath != "/v1/sandbox-jobs/latest" {
		t.Fatalf("retry group %+v", seven)
	}
	if last.ExitCode != 75 || last.Status != "recurring" || last.ConsecutiveFailures != 2 || last.AffectedJobs != 2 ||
		last.FailedComputeMBSeconds == nil || *last.FailedComputeMBSeconds != 512 {
		t.Fatalf("terminal group %+v", last)
	}
	if groups[2].Step != "build" || groups[2].Status != "isolated" || groups[3].Signal != 9 || groups[3].Code != api.SandboxJobFailureCommandSignaled {
		t.Fatalf("merged distinct failures %+v", groups)
	}
	single, _ := jobFailureGroups(spec, []agentstore.SandboxJobReliabilityRun{failureReceipt("unrelated", "test", 7)})
	if len(single) != 1 || single[0].Fingerprint != seven.Fingerprint || seven.Fingerprint == last.Fingerprint || len(seven.Fingerprint) != 67 {
		t.Fatal("fingerprint depended on receipt, order or other groups")
	}
}

func TestSandboxJobFailureGroupEvidence(t *testing.T) {
	spec := api.CreateSandboxJobRequest{Steps: []api.SandboxJobStep{{Name: "test"}}}
	first := failureReceipt("latest", "test", 7)
	first.Progress.Steps[0].AttemptHistory = nil
	legacy := failureReceipt("legacy", "test", 75, 7)
	legacy.Progress.Steps[0].AttemptHistory = nil
	noRAM := failureReceipt("unknown", "test", 7)
	noRAM.RAMMB = 0
	broken := failureReceipt("broken", "test", 7, 0)
	broken.Progress.Steps[0].AttemptHistory[0].ExitCode = nil
	skipped := failureReceipt("skipped", "test", 0)
	skipped.Progress.Steps[0].State = api.SandboxJobStepSkipped
	groups, _ := jobFailureGroups(spec, []agentstore.SandboxJobReliabilityRun{first, skipped, legacy, broken, noRAM})
	if len(groups) != 1 || groups[0].Status != "recurring" || groups[0].ConsecutiveFailures != 1 || groups[0].AffectedJobs != 3 ||
		groups[0].UnmeasuredAttempts != 2 || groups[0].FailedComputeMBSeconds == nil || *groups[0].FailedComputeMBSeconds != 256 {
		t.Fatalf("ambiguous receipts %+v", groups)
	}
	groups, _ = jobFailureGroups(spec, []agentstore.SandboxJobReliabilityRun{legacy, noRAM})
	if len(groups) != 1 || groups[0].FailedComputeMBSeconds != nil {
		t.Fatal("invented cost for aggregate or missing RAM")
	}
	groups, _ = jobFailureGroups(spec, []agentstore.SandboxJobReliabilityRun{first, failureReceipt("passed", "test", 0), legacy})
	if groups[0].Status != "intermittent" || groups[0].ConsecutiveFailures != 1 {
		t.Fatalf("intervening success %+v", groups)
	}
}

func TestSandboxJobFailureGroupPhases(t *testing.T) {
	spec := api.CreateSandboxJobRequest{Command: []string{"PRIVATE-ARGV"}}
	run := func(id, phase, code string) agentstore.SandboxJobReliabilityRun {
		return agentstore.SandboxJobReliabilityRun{ID: id, State: api.SandboxJobFailed, RAMMB: 512, Progress: agentstore.SandboxJobProgress{
			Outcome: &api.SandboxJobOutcome{Category: api.SandboxJobOutcomeInfrastructure},
			Failure: &api.SandboxJobFailure{Phase: phase, Code: code, Message: "PRIVATE-FAILURE", NextAction: "PRIVATE-ACTION"},
			Logs:    api.SandboxJobLogs{Stderr: []byte("PRIVATE-STDERR")}}}
	}
	command := run("cmd", "command", api.SandboxJobFailureCommandExit)
	exit := 1
	command.Progress.Outcome.Category = api.SandboxJobOutcomeCommand
	command.Progress.ExitCode = &exit
	command.Progress.FailedAttemptMS = []int64{125}
	runs := []agentstore.SandboxJobReliabilityRun{run("a", "command", api.SandboxJobFailureVMLost), run("b", "command", api.SandboxJobFailureVMLost),
		run("c", "provisioning", api.SandboxJobFailureVMLost), run("d", "command", api.SandboxJobFailureNodeEvacuated), command}
	groups, _ := jobFailureGroups(spec, runs)
	if len(groups) != 4 || groups[0].Category != "infrastructure" || groups[0].ConsecutiveFailures != 2 || groups[0].FailedComputeMBSeconds != nil ||
		groups[1].Phase != "provisioning" || groups[2].Code != api.SandboxJobFailureNodeEvacuated ||
		groups[3].Step != "" || groups[3].FailedComputeMBSeconds == nil || *groups[3].FailedComputeMBSeconds != 64 {
		t.Fatalf("job-level groups %+v", groups)
	}
	b, _ := json.Marshal(groups)
	if strings.Contains(string(b), "PRIVATE") {
		t.Fatal("included raw job evidence")
	}
}

func TestSandboxJobFailureGroupInterruptedStep(t *testing.T) {
	spec := api.CreateSandboxJobRequest{Steps: []api.SandboxJobStep{{Name: "test"}, {Name: "build"}}}
	interrupted := func(id, name string) agentstore.SandboxJobReliabilityRun {
		run := failureReceipt(id, name, 1)
		run.Progress.Outcome.Category = api.SandboxJobOutcomeInfrastructure
		run.Progress.Failure = &api.SandboxJobFailure{Phase: api.SandboxJobPhaseCommand, Code: api.SandboxJobFailureVMLost}
		run.Progress.Steps[0].ExitCode = nil
		run.Progress.Steps[0].AttemptHistory[0].ExitCode = nil
		return run
	}
	between := interrupted("between", "build")
	between.Progress.Steps = nil
	runs := []agentstore.SandboxJobReliabilityRun{interrupted("new", "test"), interrupted("old", "build"), between}
	groups, _ := jobFailureGroups(spec, runs)
	if len(groups) != 3 || groups[0].Step != "test" || groups[1].Step != "build" || groups[2].Step != "" ||
		groups[0].Category != "infrastructure" || groups[0].FailedAttempts != 0 || groups[0].FailedComputeMBSeconds != nil {
		t.Fatalf("incorrect step attribution %+v", groups)
	}
}

func TestSandboxJobFailureGroupJUnit(t *testing.T) {
	spec := api.CreateSandboxJobRequest{JUnitFile: "report.xml"}
	run := func(id string, failed bool) agentstore.SandboxJobReliabilityRun {
		return agentstore.SandboxJobReliabilityRun{ID: id, State: api.SandboxJobSucceeded, Progress: agentstore.SandboxJobProgress{
			JUnit: &agentstore.SandboxJobJUnit{Status: "parsed", Cases: []agentstore.SandboxJobTestCase{{Suite: "a/b", Class: "c", Name: "test", Failed: failed}}}}}
	}
	first := run("latest", true)
	first.Progress.JUnit.Cases = append(first.Progress.JUnit.Cases, agentstore.SandboxJobTestCase{Suite: "a", Class: "b/c", Name: "test", Failed: true})
	first.Progress.Quality = &api.SandboxJobQuality{Passed: true, TestGate: &api.SandboxJobTestGateResult{Quarantined: []api.SandboxJobQuarantinedTest{{
		SandboxJobQuarantine: api.SandboxJobQuarantine{Suite: "a/b", Class: "c", Name: "test", Reason: "PRIVATE"}, Outcome: ci.JUnitFailed}}}}
	passed := run("passed", false)
	old := run("old", true)
	old.Progress.JUnit.Cases[0].Errored = true
	groups, _ := jobFailureGroups(spec, []agentstore.SandboxJobReliabilityRun{first, passed, old})
	if len(groups) != 2 || groups[0].Category != "junit" || groups[0].TestName != "test" || groups[0].Suite != "a/b" || groups[0].Class != "c" ||
		groups[0].Status != "intermittent" || groups[0].AffectedJobs != 2 || groups[0].ConsecutiveFailures != 1 || groups[0].FailedComputeMBSeconds != nil ||
		groups[0].Fingerprint == groups[1].Fingerprint {
		t.Fatalf("test identities %+v", groups)
	}
	passed.Progress.JUnit = nil
	groups, _ = jobFailureGroups(spec, []agentstore.SandboxJobReliabilityRun{first, passed, old})
	if groups[0].Status != "recurring" || groups[0].ConsecutiveFailures != 1 {
		t.Fatalf("missing report treated as a pass or a failure %+v", groups)
	}
	first.Progress.JUnit.Cases = nil
	groups, _ = jobFailureGroups(spec, []agentstore.SandboxJobReliabilityRun{first, old})
	if len(groups) != 1 || groups[0].ConsecutiveFailures != 2 {
		t.Fatalf("lost recorded quarantined case %+v", groups)
	}
}

func TestSandboxJobFailureGroupBound(t *testing.T) {
	spec := api.CreateSandboxJobRequest{JUnitFile: "report.xml"}
	report := &agentstore.SandboxJobJUnit{Status: "parsed"}
	for i := range api.SandboxJobFailureGroupsMax + 7 {
		report.Cases = append(report.Cases, agentstore.SandboxJobTestCase{Name: fmt.Sprint(i), Failed: true})
	}
	runs := []agentstore.SandboxJobReliabilityRun{{ID: "a", State: api.SandboxJobSucceeded, Progress: agentstore.SandboxJobProgress{JUnit: report}}}
	first, n := jobFailureGroups(spec, runs)
	slices.Reverse(report.Cases)
	second, m := jobFailureGroups(spec, runs)
	if len(first) != api.SandboxJobFailureGroupsMax || n != 7 || m != n || !reflect.DeepEqual(first, second) {
		t.Fatal("unstable or unbounded failure groups")
	}
}
