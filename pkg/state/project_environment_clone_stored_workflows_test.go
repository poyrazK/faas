package state

import (
	"encoding/json"
	"errors"
	"testing"
	"time"

	"github.com/onebox-faas/faas/pkg/api"
)

// adr: 20261104120000 — while stage_workflow_name_reuse_enabled is on a full
// clone copies the source's stored workflows into the stage disabled under
// the same names, a published one with its own stage revision; production's
// workflows are untouched and publication proves the copy (amendment
// 2026-11-29).

func storedWorkflowCloneFixture(t *testing.T) (*MemStore, ProjectEnvironment) {
	t.Helper()
	m := NewMemStore()
	m.apps["app"] = App{ID: "app", AccountID: "acct", ProjectID: "proj", Status: AppActive}
	stage := ProjectEnvironment{ID: "env", AccountID: "acct", ProjectID: "proj", Slug: "stage"}
	m.projectEnvironments["env"] = stage
	published := json.RawMessage(`{"name":"nightly","trigger":{"type":"schedule","schedule":"0 3 * * *"},"steps":[{"name":"a","path":"/a"}]}`)
	m.storedWorkflowVersion = 7
	m.storedWorkflows = map[string]StoredWorkflow{}
	m.storedWorkflows["app/nightly"] = StoredWorkflow{AppID: "app", Name: "nightly", Version: 7, Draft: published, Published: published,
		PublishedVersion: 7, Enabled: true, TestSuite: json.RawMessage(`{"cases":[]}`)}
	m.storedWorkflows["app/draft"] = StoredWorkflow{AppID: "app", Name: "draft", Version: 5,
		Draft: json.RawMessage(`{"steps":[{"path":"/d","name":"d"}],"name":"draft"}`)}
	return m, stage
}

func setMemRuntimeSwitch(m *MemStore, key string, on bool) {
	value := json.RawMessage("false")
	if on {
		value = json.RawMessage("true")
	}
	if m.runtimeConfigs == nil {
		m.runtimeConfigs = map[string]RuntimeConfig{}
	}
	m.runtimeConfigs[runtimeConfigMapKey(key, RuntimeConfigScopeGlobal, "")] = RuntimeConfig{Key: key, Scope: RuntimeConfigScopeGlobal, DesiredValue: value}
}

func TestMemCloneCopiesStoredWorkflowsDisabled(t *testing.T) {
	m, stage := storedWorkflowCloneFixture(t)
	if captured, err := m.captureCloneStoredWorkflowsLocked("app", ""); err != nil || captured != nil {
		t.Fatalf("capture with name reuse off = %+v, %v; want none", captured, err)
	}
	setMemRuntimeSwitch(m, StageWorkflowNameReuseRuntimeKey, true)
	captured, err := m.captureCloneStoredWorkflowsLocked("app", "")
	if err != nil || captured == nil || len(captured.Workflows) != 2 || captured.Workflows[0].Name != "draft" || captured.Workflows[1].Name != "nightly" {
		t.Fatalf("capture = %+v, %v; want draft and nightly", captured, err)
	}
	record := projectCloneWorkloadRecord{snapshot: projectCloneWorkloadSnapshot{StoredWorkflows: captured}}
	record.AppID, record.WorkloadSlug = "app", "web"
	records := []projectCloneWorkloadRecord{record}
	clone := ProjectEnvironmentClone{AccountID: "acct", ProjectID: "proj", capturedStoredWorkflows: capturedCloneStoredWorkflows(records)}

	op := ProjectEnvironmentCloneOperation{ProjectID: "proj", TargetEnvironment: "stage"}
	if err := m.verifyCloneStoredWorkflowPublicationLocked(op, records); !errors.Is(err, ErrConflict) {
		t.Fatalf("publication before the copy: %v, want ErrConflict", err)
	}
	var result ProjectEnvironmentCloneResult
	m.copyCapturedStoredWorkflowsLocked(clone, stage, time.Now().UTC(), &result)
	if result.StoredWorkflowsCopied != 2 {
		t.Fatalf("result = %+v; want 2 workflows copied", result)
	}
	copied, ok := m.storedWorkflows[storedWorkflowMemKey("app", stage.ID, "nightly")]
	if !ok || copied.Enabled || copied.PublishedVersion == 0 || copied.PublishedVersion == 7 || copied.EnvironmentID != stage.ID || len(copied.TestSuite) != 0 {
		t.Fatalf("copied nightly = %+v; want a disabled stage copy with its own published version and no tests", copied)
	}
	if draft := m.storedWorkflows[storedWorkflowMemKey("app", stage.ID, "draft")]; draft.PublishedVersion != 0 || len(draft.Published) != 0 {
		t.Fatalf("copied draft = %+v; want unpublished", draft)
	}
	if prod := m.storedWorkflows["app/nightly"]; !prod.Enabled || prod.Version != 7 {
		t.Fatalf("production nightly = %+v; want untouched", prod)
	}
	revision, err := m.GetStoredWorkflowRevision(t.Context(), "app", "nightly", copied.PublishedVersion)
	if err != nil || revision.EnvironmentID != stage.ID || revision.PublishedByAccountID != "acct" {
		t.Fatalf("stage revision = %+v, %v", revision, err)
	}
	if err := m.verifyCloneStoredWorkflowPublicationLocked(op, records); err != nil {
		t.Fatalf("publication of the copy: %v", err)
	}

	enabled := copied
	enabled.Enabled = true
	m.storedWorkflows[storedWorkflowMemKey("app", stage.ID, "nightly")] = enabled
	if err := m.verifyCloneStoredWorkflowPublicationLocked(op, records); !errors.Is(err, ErrConflict) {
		t.Fatalf("publication with an enabled copy: %v, want ErrConflict", err)
	}
}

func TestMemCloneStoredWorkflowCaptureRefusesUncapturedApps(t *testing.T) {
	m, _ := storedWorkflowCloneFixture(t)
	m.apps["other"] = App{ID: "other", AccountID: "acct", ProjectID: "proj", Status: AppActive}
	m.storedWorkflows["other/job"] = StoredWorkflow{AppID: "other", Name: "job", Version: 1, Draft: json.RawMessage(`{}`)}
	captured := map[string]bool{"app": true}
	if err := m.requireCloneStoredWorkflowsCapturedLocked("proj", "", captured); err != nil {
		t.Fatalf("with name reuse off: %v, want nil (nothing is copied)", err)
	}
	setMemRuntimeSwitch(m, StageWorkflowNameReuseRuntimeKey, true)
	if err := m.requireCloneStoredWorkflowsCapturedLocked("proj", "", captured); !errors.Is(err, ErrProjectEnvironmentCloneStoredWorkflowCaptureUnavailable) {
		t.Fatalf("with name reuse on: %v, want ErrProjectEnvironmentCloneStoredWorkflowCaptureUnavailable", err)
	}
	captured["other"] = true
	if err := m.requireCloneStoredWorkflowsCapturedLocked("proj", "", captured); err != nil {
		t.Fatalf("every app captured: %v", err)
	}
}

func TestCheckCloneStoredWorkflowQuota(t *testing.T) {
	limits := api.MustLimitsFor(api.PlanPro)
	max := limits.WorkflowMaxPerApp
	for _, tc := range []struct {
		name     string
		existing int
		added    int
		observed int // 0 is allowed
	}{
		{"nothing copied", max, 0, 0},
		{"fits", max - 2, 2, 0},
		{"over the per-app limit", max - 1, 2, max + 1},
	} {
		t.Run(tc.name, func(t *testing.T) {
			err := checkCloneStoredWorkflowQuota(map[string]int{"app": tc.added}, func(string) (int, error) { return tc.existing, nil }, limits)
			var quota *StoredWorkflowQuotaError
			switch {
			case tc.observed == 0 && err != nil:
				t.Fatalf("err = %v, want nil", err)
			case tc.observed != 0 && (!errors.As(err, &quota) || quota.Observed != tc.observed || quota.Limit != max || quota.Plan != api.PlanPro):
				t.Fatalf("err = %v, want StoredWorkflowQuotaError observed %d", err, tc.observed)
			}
		})
	}
}

func TestNormalizeCloneStoredWorkflowsCanonicalizesDefinitions(t *testing.T) {
	a, err := normalizeCloneStoredWorkflows(projectCloneStoredWorkflows{AppID: "app", Workflows: []projectCloneStoredWorkflow{
		{Name: "b", Draft: json.RawMessage(`{"y":1, "x":2}`)}, {Name: "a", Draft: json.RawMessage(`{}`), Published: json.RawMessage(`null`)}}})
	if err != nil || a.Workflows[0].Name != "a" || a.Workflows[0].Published != nil || string(a.Workflows[1].Draft) != `{"x":2,"y":1}` {
		t.Fatalf("normalized = %+v, %v", a, err)
	}
	if _, err := normalizeCloneStoredWorkflows(projectCloneStoredWorkflows{Workflows: []projectCloneStoredWorkflow{{Name: "a"}, {Name: "a"}}}); !errors.Is(err, ErrConflict) {
		t.Fatalf("duplicate names: %v, want ErrConflict", err)
	}
}

func TestFrozenCloneStoredWorkflowCopy(t *testing.T) {
	off := projectCloneWorkloadRecord{}
	on := projectCloneWorkloadRecord{snapshot: projectCloneWorkloadSnapshot{StoredWorkflows: &projectCloneStoredWorkflows{AppID: "app"}}}
	for _, tc := range []struct {
		name    string
		records []projectCloneWorkloadRecord
		want    bool
	}{
		{"no workloads", nil, false},
		{"captured with the key off", []projectCloneWorkloadRecord{off}, false},
		// A capture with the key on records workflows for every workload,
		// even one with none.
		{"captured with the key on", []projectCloneWorkloadRecord{on, on}, true},
	} {
		if got := frozenCloneStoredWorkflowCopy(tc.records); *got != tc.want {
			t.Errorf("%s: frozenCloneStoredWorkflowCopy = %v, want %v", tc.name, *got, tc.want)
		}
	}
}
