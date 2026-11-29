package state

import (
	"bytes"
	"encoding/json"
	"fmt"
	"maps"
	"slices"
	"sort"
	"time"

	"github.com/onebox-faas/faas/pkg/api"
)

// A full environment clone copies the source's stored workflows into the
// stage disabled, under the same names (ADR-20261104120000 amendment
// 2026-11-29). Each copy keeps the source's draft and published definition;
// a published copy gets its own revision in the stage, attributed to the
// clone's account. Test suites, reports and live verification stay with the
// source: a stage's workflow cannot be tested yet.
//
// The copy reuses the source's names, which only readers that key workflows
// by environment can tell apart, so a capture copies workflows only while
// StageWorkflowNameReuseRuntimeKey is on. The capture records the decision:
// a snapshot without StoredWorkflows copies none.

// StageWorkflowNameReuseRuntimeKey is the global runtime switch that lets a
// stage's stored workflow take a name another environment of the app holds,
// and full clones copy workflows. Operators turn it on once every apid and
// schedd keys stored workflows by app, name and environment.
const StageWorkflowNameReuseRuntimeKey = "stage_workflow_name_reuse_enabled"

type projectCloneStoredWorkflow struct {
	Name      string          `json:"name"`
	Draft     json.RawMessage `json:"draft"`
	Published json.RawMessage `json:"published,omitempty"`
}

// projectCloneStoredWorkflows is one workload's stored workflows in the
// source environment.
type projectCloneStoredWorkflows struct {
	AppID     string                       `json:"app_id"`
	Workflows []projectCloneStoredWorkflow `json:"workflows"`
}

func normalizeCloneStoredWorkflows(in projectCloneStoredWorkflows) (projectCloneStoredWorkflows, error) {
	out := projectCloneStoredWorkflows{AppID: in.AppID, Workflows: make([]projectCloneStoredWorkflow, 0, len(in.Workflows))}
	names := map[string]bool{}
	for _, w := range in.Workflows {
		if w.Name == "" || names[w.Name] {
			return out, ErrConflict
		}
		names[w.Name] = true
		draft, err := canonicalCloneWorkflowJSON(w.Draft)
		if err != nil {
			return out, err
		}
		published, err := canonicalCloneWorkflowJSON(w.Published)
		if err != nil {
			return out, err
		}
		out.Workflows = append(out.Workflows, projectCloneStoredWorkflow{Name: w.Name, Draft: draft, Published: published})
	}
	sort.Slice(out.Workflows, func(i, j int) bool { return out.Workflows[i].Name < out.Workflows[j].Name })
	return out, nil
}

// canonicalCloneWorkflowJSON re-encodes a definition with sorted keys, so a
// capture compares equal to the jsonb Postgres hands back.
func canonicalCloneWorkflowJSON(raw json.RawMessage) (json.RawMessage, error) {
	if len(bytes.TrimSpace(raw)) == 0 || string(bytes.TrimSpace(raw)) == "null" {
		return nil, nil
	}
	decoder := json.NewDecoder(bytes.NewReader(raw))
	decoder.UseNumber()
	var value any
	if err := decoder.Decode(&value); err != nil {
		return nil, fmt.Errorf("clone stored workflow definition: %w", err)
	}
	return json.Marshal(value)
}

func cloneStoredWorkflowsFrom(appID string, records []StoredWorkflow) (projectCloneStoredWorkflows, error) {
	captured := projectCloneStoredWorkflows{AppID: appID}
	for _, r := range records {
		captured.Workflows = append(captured.Workflows, projectCloneStoredWorkflow{Name: r.Name, Draft: r.Draft, Published: r.Published})
	}
	return normalizeCloneStoredWorkflows(captured)
}

// frozenCloneStoredWorkflowCopy is whether a frozen capture copies stored
// workflows: a capture taken with the runtime key on records them for every
// workload, even none.
func frozenCloneStoredWorkflowCopy(records []projectCloneWorkloadRecord) *bool {
	copyWorkflows := false
	for _, record := range records {
		if record.snapshot.StoredWorkflows != nil {
			copyWorkflows = true
		}
	}
	return &copyWorkflows
}

// capturedCloneStoredWorkflows returns each captured workload's workflows by
// app.
func capturedCloneStoredWorkflows(records []projectCloneWorkloadRecord) map[string]projectCloneStoredWorkflows {
	out := make(map[string]projectCloneStoredWorkflows, len(records))
	for _, record := range records {
		if record.snapshot.StoredWorkflows != nil {
			out[record.AppID] = *record.snapshot.StoredWorkflows
		}
	}
	return out
}

// validateCloneStoredWorkflowPublication proves the target holds exactly the
// captured workflows, each disabled, a published one with its own published
// version.
func validateCloneStoredWorkflowPublication(record projectCloneWorkloadRecord, actual []StoredWorkflow) error {
	want := projectCloneStoredWorkflows{AppID: record.AppID}
	if record.snapshot.StoredWorkflows != nil {
		want.Workflows = record.snapshot.StoredWorkflows.Workflows
	}
	want, err := normalizeCloneStoredWorkflows(want)
	if err != nil {
		return err
	}
	for _, w := range actual {
		if w.Enabled {
			return fmt.Errorf("clone workload %q has an enabled stored workflow before publication: %w", record.WorkloadSlug, ErrConflict)
		}
		if (len(w.Published) == 0) != (w.PublishedVersion == 0) {
			return fmt.Errorf("clone workload %q stored workflow %q has no published revision: %w", record.WorkloadSlug, w.Name, ErrConflict)
		}
	}
	got, err := cloneStoredWorkflowsFrom(record.AppID, actual)
	if err != nil || len(got.Workflows) != len(want.Workflows) {
		return fmt.Errorf("clone workload %q stored workflows differ from its capture: %w", record.WorkloadSlug, ErrConflict)
	}
	for i := range want.Workflows {
		w, g := want.Workflows[i], got.Workflows[i]
		if w.Name != g.Name || !bytes.Equal(w.Draft, g.Draft) || !bytes.Equal(w.Published, g.Published) {
			return fmt.Errorf("clone workload %q stored workflows differ from its capture: %w", record.WorkloadSlug, ErrConflict)
		}
	}
	return nil
}

// cloneStoredWorkflowCounts counts the workflows a copy adds per app.
func cloneStoredWorkflowCounts(workflows map[string]projectCloneStoredWorkflows) map[string]int {
	out := map[string]int{}
	for appID, captured := range workflows {
		out[appID] += len(captured.Workflows)
	}
	return out
}

// checkCloneStoredWorkflowQuota refuses a copy that takes an app past the
// plan's per-app workflow limit, which counts every environment's workflows.
// count returns an app's stored workflows now.
func checkCloneStoredWorkflowQuota(added map[string]int, count func(appID string) (int, error), limits api.Limits) error {
	for _, appID := range slices.Sorted(maps.Keys(added)) {
		if added[appID] == 0 {
			continue
		}
		n, err := count(appID)
		if err != nil {
			return err
		}
		if observed := n + added[appID]; observed > limits.WorkflowMaxPerApp {
			return &StoredWorkflowQuotaError{Plan: limits.Plan, Limit: limits.WorkflowMaxPerApp, Observed: observed}
		}
	}
	return nil
}

// ErrProjectEnvironmentCloneStoredWorkflowCaptureUnavailable refuses a source
// whose stored workflows the clone would not copy: workflows of an app that
// has no workload in the source environment.
var ErrProjectEnvironmentCloneStoredWorkflowCaptureUnavailable = fmt.Errorf("clone stored workflow capture is unavailable: %w", ErrConflict)

// runtimeSwitchOnLocked reads a global boolean runtime switch; a missing
// row is the catalogue default, off.
func (m *MemStore) runtimeSwitchOnLocked(key string) bool {
	row, ok := m.runtimeConfigs[runtimeConfigMapKey(key, RuntimeConfigScopeGlobal, "")]
	var on bool
	return ok && json.Unmarshal(row.DesiredValue, &on) == nil && on
}

func (m *MemStore) captureCloneStoredWorkflowsLocked(appID, environmentID string) (*projectCloneStoredWorkflows, error) {
	if !m.runtimeSwitchOnLocked(StageWorkflowNameReuseRuntimeKey) {
		return nil, nil
	}
	captured, err := cloneStoredWorkflowsFrom(appID, m.cloneStoredWorkflowRecordsLocked(appID, environmentID))
	if err != nil {
		return nil, err
	}
	return &captured, nil
}

func (m *MemStore) cloneStoredWorkflowRecordsLocked(appID, environmentID string) []StoredWorkflow {
	var records []StoredWorkflow
	for _, r := range m.storedWorkflows {
		if r.AppID == appID && r.EnvironmentID == environmentID {
			records = append(records, copyStoredWorkflow(r))
		}
	}
	return records
}

// requireCloneStoredWorkflowsCapturedLocked refuses a source whose
// environment holds stored workflows on project apps outside the captured
// workloads, while the clone copies workflows.
func (m *MemStore) requireCloneStoredWorkflowsCapturedLocked(projectID, environmentID string, captured map[string]bool) error {
	if !m.runtimeSwitchOnLocked(StageWorkflowNameReuseRuntimeKey) {
		return nil
	}
	for _, w := range m.storedWorkflows {
		app, ok := m.apps[w.AppID]
		if !ok || app.ProjectID != projectID || app.Status == AppDeleted || w.EnvironmentID != environmentID || captured[app.ID] {
			continue
		}
		return ErrProjectEnvironmentCloneStoredWorkflowCaptureUnavailable
	}
	return nil
}

func (m *MemStore) checkCloneStoredWorkflowQuotaLocked(workflows map[string]projectCloneStoredWorkflows, limits api.Limits) error {
	perApp := map[string]int{}
	for _, w := range m.storedWorkflows {
		perApp[w.AppID]++
	}
	return checkCloneStoredWorkflowQuota(cloneStoredWorkflowCounts(workflows), func(appID string) (int, error) { return perApp[appID], nil }, limits)
}

func (m *MemStore) copyCapturedStoredWorkflowsLocked(clone ProjectEnvironmentClone, target ProjectEnvironment, now time.Time, result *ProjectEnvironmentCloneResult) {
	if m.storedWorkflows == nil {
		m.storedWorkflows = map[string]StoredWorkflow{}
	}
	if m.storedWorkflowRevisions == nil {
		m.storedWorkflowRevisions = map[string][]StoredWorkflowRevision{}
	}
	for _, appID := range slices.Sorted(maps.Keys(clone.capturedStoredWorkflows)) {
		if _, ok := m.apps[appID]; !ok {
			continue
		}
		for _, w := range clone.capturedStoredWorkflows[appID].Workflows {
			m.storedWorkflowVersion++
			record := StoredWorkflow{AppID: appID, Name: w.Name, EnvironmentID: target.ID, Version: m.storedWorkflowVersion,
				Draft: cloneWorkflowJSON(w.Draft), Published: cloneWorkflowJSON(w.Published), UpdatedAt: now}
			if len(w.Published) > 0 {
				record.PublishedVersion = record.Version
				key := appID + "/" + w.Name
				m.storedWorkflowRevisions[key] = append(m.storedWorkflowRevisions[key], StoredWorkflowRevision{
					AppID: appID, EnvironmentID: target.ID, Name: w.Name, Version: record.PublishedVersion,
					Definition: cloneWorkflowJSON(w.Published), RecordedAt: now, PublishedByAccountID: clone.AccountID})
			}
			m.storedWorkflows[storedWorkflowMemKey(appID, target.ID, w.Name)] = record
			result.StoredWorkflowsCopied++
		}
	}
}

func (m *MemStore) verifyCloneStoredWorkflowPublicationLocked(op ProjectEnvironmentCloneOperation, records []projectCloneWorkloadRecord) error {
	environmentID, err := m.cloneTargetEnvironmentIDLocked(op.ProjectID, op.TargetEnvironment)
	if err != nil {
		return err
	}
	for _, record := range records {
		var actual []StoredWorkflow
		if environmentID != "" {
			actual = m.cloneStoredWorkflowRecordsLocked(record.AppID, environmentID)
		}
		if err := validateCloneStoredWorkflowPublication(record, actual); err != nil {
			return err
		}
	}
	return nil
}
