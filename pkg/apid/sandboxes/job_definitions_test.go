package sandboxes_test

import (
	"context"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"testing"

	"github.com/onebox-faas/faas/pkg/api"
	agentstore "github.com/onebox-faas/faas/pkg/state/agents"
)

type definitionFixture struct {
	*sandboxJobFixtureStore
	defs           []api.SandboxJobDefinition
	protection     agentstore.SandboxJobProtection
	historyOptions api.SandboxJobDefinitionHistoryOptions
	historyPage    api.SandboxJobDefinitionHistory
	promotionGate  *api.SandboxJobDefinitionGateResult
	inUse          bool
}

func (s *definitionFixture) DeleteSandboxJobDefinition(ctx context.Context, owner, name string) error {
	if _, err := s.SandboxJobDefinitionProtection(ctx, owner, name); err != nil {
		return err
	}
	if s.protection.Version != "" {
		return agentstore.ErrSandboxJobDefinitionProtected
	}
	if s.inUse {
		return agentstore.ErrSandboxJobDefinitionInUse
	}
	s.defs = slices.DeleteFunc(s.defs, func(d api.SandboxJobDefinition) bool { return d.Name == name })
	return nil
}

func (s *definitionFixture) PutSandboxJobDefinition(ctx context.Context, owner, name string, spec api.CreateSandboxJobRequest) (api.SandboxJobDefinition, error) {
	if s.protection.Policy.RequireDraft {
		active, err := s.SandboxJobDefinition(ctx, owner, name, 0)
		if err != nil || active.Spec.SamePlan(spec) {
			return active, err
		}
		return api.SandboxJobDefinition{}, agentstore.ErrSandboxJobDefinitionProtected
	}
	return s.appendDefinition(name, spec), nil
}

func (s *definitionFixture) appendDefinition(name string, spec api.CreateSandboxJobRequest) api.SandboxJobDefinition {
	def := api.SandboxJobDefinition{SandboxJobDefinitionRef: api.SandboxJobDefinitionRef{Name: name, Revision: len(s.defs) + 1}, Spec: spec}
	s.defs = append(s.defs, def)
	return def
}

func (s *definitionFixture) SandboxJobDefinition(_ context.Context, _, name string, revision int) (api.SandboxJobDefinition, error) {
	if revision == 0 {
		revision = len(s.defs)
		for revision > 0 && s.defs[revision-1].Draft {
			revision--
		}
	}
	if revision < 1 || revision > len(s.defs) || name != s.defs[revision-1].Name {
		return api.SandboxJobDefinition{}, agentstore.ErrNotFound
	}
	def := s.defs[revision-1]
	def.LatestRevision = len(s.defs)
	def.PreviousActiveRevision = revision - 1
	for def.PreviousActiveRevision > 0 && s.defs[def.PreviousActiveRevision-1].Draft {
		def.PreviousActiveRevision--
	}
	return def, nil
}

func (s *definitionFixture) ListSandboxJobDefinitions(context.Context, string) (api.SandboxJobDefinitionList, error) {
	list := api.SandboxJobDefinitionList{}
	if len(s.defs) > 0 {
		list.Items = []api.SandboxJobDefinitionRef{s.defs[len(s.defs)-1].SandboxJobDefinitionRef}
	}
	return list, nil
}

type jobMeterFixture struct{ *fakeStore }

func (s *jobMeterFixture) SandboxSessionUsage(_ context.Context, owner, id string) (agentstore.SandboxUsage, bool, error) {
	if owner != account || id != s.sessions[0].ID {
		return agentstore.SandboxUsage{}, false, nil
	}
	return agentstore.SandboxUsage{Usage: agentstore.Usage{PeakPrivateMB: 124, PrivateMBMillis: 123456, MeasuredMillis: 4000, Samples: 4, ExpectedSamples: 5, ColdBoot: true}, Final: true}, true, nil
}

func TestSandboxJobDefinitionCheckReplayAndOutputs(t *testing.T) {
	ctx := t.Context()
	f := newStepFixture(t)
	f.h.Jobs = &definitionFixture{sandboxJobFixtureStore: f.jobs}
	f.h.Store = &jobMeterFixture{f.store}
	spec := f.request
	spec.SnapshotID = ""
	spec.OutputFile = "result.json"
	spec.Assertions = []api.SandboxJobAssertion{{Field: "tests", Operator: "gt", Value: []byte("9007199254740992")}, {Field: "passed", Operator: "eq", Value: []byte("false")}}
	first, err := f.client.PutSandboxJobDefinition(ctx, "ci", spec)
	if err != nil || first.Revision != 1 || len(first.Spec.Steps) != 3 {
		t.Fatalf("save %+v %v", first, err)
	}
	run := api.SandboxJobDefinitionRun{SnapshotID: f.request.SnapshotID}
	check, err := f.client.CheckSandboxJobDefinition(ctx, "ci", run)
	if err != nil || check.Definition == nil || *check.Definition != first.SandboxJobDefinitionRef || check.OutputFile != spec.OutputFile || len(check.Steps) != 3 || len(f.store.sessions) != 0 {
		t.Fatalf("check %+v %v", check, err)
	}
	for _, override := range []string{`"command":["changed"]`, `"network":{"mode":"web"}`, `"timeout_seconds":2`} {
		r := httptest.NewRequest(http.MethodPost, "/v1/sandbox-job-definitions/ci/run", strings.NewReader(`{"snapshot_id":"`+run.SnapshotID+`",`+override+`}`))
		r.SetPathValue("name", "ci")
		r.Header.Set("Content-Type", "application/json")
		r.Header.Set("Idempotency-Key", "override")
		w := httptest.NewRecorder()
		f.h.RunJobDefinition(w, r, pro())
		if w.Code != http.StatusBadRequest || len(f.store.sessions) != 0 {
			t.Fatalf("override %q: %d %s", override, w.Code, w.Body.String())
		}
	}
	job, err := f.client.RunSandboxJobDefinition(ctx, "ci", "saved-run", run)
	if err != nil || job.Definition == nil || job.Definition.Revision != 1 || len(f.store.sessions) != 1 {
		t.Fatalf("run %+v %v", job, err)
	}
	spec.Steps = spec.Steps[:1]
	second, err := f.client.PutSandboxJobDefinition(ctx, "ci", spec)
	if err != nil || second.Revision != 2 {
		t.Fatalf("update %+v %v", second, err)
	}
	list, err := f.client.ListSandboxJobDefinitions(ctx)
	if err != nil || len(list.Items) != 1 || list.Items[0] != second.SandboxJobDefinitionRef {
		t.Fatalf("list %+v %v", list, err)
	}
	pinned, err := f.client.GetSandboxJobDefinition(ctx, "ci", 1)
	if err != nil || pinned.Revision != 1 || len(pinned.Spec.Steps) != 3 {
		t.Fatalf("get %+v %v", pinned, err)
	}
	replay, err := f.client.RunSandboxJobDefinition(ctx, "ci", "saved-run", run)
	if err != nil || replay.ID != job.ID || replay.Definition == nil || replay.Definition.Revision != 1 || len(f.store.sessions) != 1 {
		t.Fatalf("replay %+v %v", replay, err)
	}
	run.Revision = 2
	if _, err := f.client.RunSandboxJobDefinition(ctx, "ci", "saved-run", run); err == nil {
		t.Fatal("replay accepted different requested revision")
	}
	if _, err := f.client.CreateSandboxJob(ctx, "saved-run", f.request); err == nil {
		t.Fatal("direct submission reused definition key")
	}
	f.store.sessions[0].State = agentstore.SandboxReady
	f.output = `{"tests":9007199254740993,"passed":true,"report":"ok"}`
	done := f.finish(t)
	if done.State != api.SandboxJobSucceeded || len(f.commands) != 3 || string(done.Outputs["tests"]) != "9007199254740993" || string(done.Outputs["passed"]) != "true" || string(done.Outputs["report"]) != `"ok"` || done.OutputError != "" {
		t.Fatalf("completed job %+v", done)
	}
	if done.Usage == nil || done.Usage.CommandMS <= 0 || done.Usage.ProvisioningMS <= 0 || done.Usage.Memory == nil || done.Usage.Memory.PeakPrivateMB != 124 || !done.Usage.Memory.Final || done.Usage.Memory.Samples != 4 {
		t.Fatalf("usage %+v", done.Usage)
	}
	if done.Quality == nil || done.Quality.Passed || done.Quality.Checked != 2 || len(done.Quality.Failures) != 1 || done.Quality.Failures[0].Field != "passed" || done.ExitCode == nil || *done.ExitCode != 0 {
		t.Fatalf("independent quality verdict %+v", done.Quality)
	}
	rerun, err := f.client.RerunSandboxJob(ctx, done.ID, "retry-ci")
	if rerun.Quality != nil || len(f.jobs.job.Request.Assertions) != 2 {
		t.Fatal("rerun did not reset quality verdict or retain checks")
	}
	if err != nil || rerun.Definition == nil || *rerun.Definition != first.SandboxJobDefinitionRef || len(rerun.Steps) != 3 || f.jobs.job.Request.OutputFile != "result.json" || len(rerun.Outputs) != 0 || rerun.Usage != nil {
		t.Fatalf("rerun did not reuse the original plan with fresh results %+v %v", rerun, err)
	}
}

func TestSandboxJobDefinitionRolloutGate(t *testing.T) {
	f := newStepFixture(t)
	store := &definitionFixture{sandboxJobFixtureStore: f.jobs}
	f.h.Jobs = store
	f.h.JobSteps = false
	spec := api.CreateSandboxJobRequest{Command: []string{"test"}, OutputFile: "result.json"}
	if _, err := f.client.PutSandboxJobDefinition(t.Context(), "ci", spec); err == nil || len(store.defs) != 0 {
		t.Fatal("saved a definition before rollout")
	}
	spec.SnapshotID = f.request.SnapshotID
	if _, err := f.client.CreateSandboxJob(t.Context(), "inline", spec); err == nil || len(f.store.sessions) != 0 {
		t.Fatal("admitted output collection before rollout")
	}
}

func TestSandboxJobOutputDiagnosticsPreserveExit(t *testing.T) {
	for _, tc := range []struct{ name, file, diagnostic string }{
		{"failed test", `{"passed":false}`, ""},
		{"missing", "", "unavailable"},
		{"too large", strings.Repeat("x", api.SandboxJobOutputFileMaxBytes+1), "too_large"},
		{"duplicate", `{"a":1,"a":2}`, "invalid"},
		{"nested", `{"a":{"b":1}}`, "invalid"},
		{"null", `{"a":null}`, "invalid"},
		{"trailing", `{"a":1}[]`, "invalid"},
		{"invalid key", `{"bad key":1}`, "invalid"},
		{"nul", `{"a":"\u0000"}`, "invalid"},
		{"huge exponent", `{"a":1e-9999999}`, "invalid"},
		{"long decimal", `{"a":0.` + strings.Repeat("0", api.SandboxJobOutputNumberMaxBytes) + `1e-999}`, "invalid"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			f := newStepFixture(t)
			f.failed = "test"
			f.request.OutputFile = "result.json"
			f.output = tc.file
			f.submit(t)
			done := f.finish(t)
			if done.State != "failed" || done.ExitCode == nil || *done.ExitCode != 7 || done.OutputError != tc.diagnostic || done.Usage == nil || done.Usage.Memory != nil {
				t.Fatalf("outcome state=%s code=%v error=%q usage=%+v", done.State, done.ExitCode, done.OutputError, done.Usage)
			}
			if tc.diagnostic == "" && string(done.Outputs["passed"]) != "false" || tc.diagnostic != "" && done.Outputs != nil {
				t.Fatalf("outputs %+v", done.Outputs)
			}
		})
	}
}
