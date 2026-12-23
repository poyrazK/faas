package sandboxes

import (
	"cmp"
	"reflect"
	"slices"
	"strings"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/ci"
)

// Compare the stored fields but return only their wire names. Source is
// supplied at run time, and named steps have their own diff below.
func revisionChangedFields[T api.CreateSandboxJobRequest | api.SandboxJobStep](current, base T) []string {
	a, b := reflect.ValueOf(current), reflect.ValueOf(base)
	fields := []string{}
	for i := 0; i < a.NumField(); i++ {
		f := a.Type().Field(i)
		key, _, _ := strings.Cut(f.Tag.Get("json"), ",")
		if !f.IsExported() || key == "" || key == "-" || key == "steps" {
			continue
		}
		if !reflect.DeepEqual(a.Field(i).Interface(), b.Field(i).Interface()) {
			fields = append(fields, key)
		}
	}
	slices.Sort(fields)
	return fields
}

func revisionStepPolicy(s api.SandboxJobStep, position int) *api.SandboxJobRevisionStepPolicy {
	return &api.SandboxJobRevisionStepPolicy{
		Position: position, If: s.If, TimeoutSeconds: s.TimeoutSeconds, Retries: s.Retries,
		RetryOnExitCodes: s.RetryOnExitCodes, RetryBackoff: s.RetryBackoff, RetryBackoffSeconds: s.RetryBackoffSeconds,
		RetryMinRuntimeSeconds: s.RetryMinRuntimeSeconds, RetryReserveSeconds: s.RetryReserveSeconds,
	}
}

func revisionStepChanges(current, base []api.SandboxJobStep) []api.SandboxJobRevisionStepChange {
	out := []api.SandboxJobRevisionStepChange{}
	positions := make(map[string]int)
	present := make(map[string]bool)
	for _, s := range current {
		present[s.Name] = true
	}
	// Compare relative positions among surviving steps so inserting a new
	// step at the front does not mark every other step as modified.
	ranks := make(map[string]int)
	for i, s := range base {
		positions[s.Name] = i
		if present[s.Name] {
			ranks[s.Name] = len(ranks)
		}
	}
	rank := 0
	for i, s := range current {
		row := api.SandboxJobRevisionStepChange{Name: s.Name, Change: "added", Current: revisionStepPolicy(s, i+1)}
		if j, ok := positions[s.Name]; ok {
			row.ChangedFields = revisionChangedFields(s, base[j])
			if ranks[s.Name] != rank {
				row.ChangedFields = append(row.ChangedFields, "position")
			}
			rank++
			if len(row.ChangedFields) == 0 {
				continue
			}
			row.Change = "modified"
			row.Baseline = revisionStepPolicy(base[j], j+1)
		}
		out = append(out, row)
	}
	for i, s := range base {
		if !present[s.Name] {
			out = append(out, api.SandboxJobRevisionStepChange{Name: s.Name, Change: "removed", Baseline: revisionStepPolicy(s, i+1)})
		}
	}
	return out
}

func (idx *failureIndex) passed(key api.SandboxJobFailureSignature) bool {
	switch {
	case key.Category == "junit":
		return idx.passedTests[ci.JUnitCaseID{Suite: key.Suite, Class: key.Class, Name: key.TestName}]
	case key.Step != "" || key.Code == api.SandboxJobFailureCommandExit || key.Code == api.SandboxJobFailureCommandSignaled:
		return idx.passedSteps[key.Step]
	default:
		return idx.completedJob
	}
}

// A removed step, a skipped test or an empty window cannot prove a fix.
// Include one-sided observations explicitly so users can inspect the gaps.
func revisionFailureChanges(current, base *failureIndex) ([]api.SandboxJobRevisionFailureChange, int) {
	rows := []api.SandboxJobRevisionFailureChange{}
	add := func(from, other *failureIndex, observed, confirmed string) {
		for key, group := range from.groups {
			if other.groups[key] != nil {
				continue
			}
			change := observed
			if other.passed(key) {
				change = confirmed
			}
			rows = append(rows, api.SandboxJobRevisionFailureChange{SandboxJobFailureSignature: key,
				Fingerprint: group.Fingerprint, Change: change, AffectedJobs: group.AffectedJobs})
		}
	}
	add(current, base, "only_current", "new")
	add(base, current, "only_baseline", "resolved")
	slices.SortFunc(rows, func(a, b api.SandboxJobRevisionFailureChange) int {
		return cmp.Or(cmp.Compare(b.AffectedJobs, a.AffectedJobs), cmp.Compare(a.Fingerprint, b.Fingerprint))
	})
	n := min(len(rows), api.SandboxJobFailureGroupsMax)
	return rows[:n], len(rows) - n
}
