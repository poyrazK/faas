package sandboxes

import (
	"context"
	"encoding/json"
	"path"
	"time"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/ci"
	agentstore "github.com/onebox-faas/faas/pkg/state/agents"
)

// One read feeds both the optional gate and the bounded reliability history.
// Neither can change the actual command outcome or archive policy.
func (h *Handler) collectJobJUnit(ctx context.Context, job *agentstore.SandboxJob, token string) {
	req := job.Request
	if req.JUnitFile == "" || req.Definition == nil || len(req.Secrets) != 0 || len(req.SecretBindings) != 0 {
		return
	}
	status, cases := h.readJobJUnit(ctx, job, token)
	summary := &agentstore.SandboxJobJUnit{Status: status}
	job.Progress.JUnit = summary
	var totals agentstore.SandboxJobJUnitTotals
	counts := make(map[ci.JUnitCaseID]int, len(cases))
	for _, test := range cases {
		if test.Identified {
			counts[test.ID]++
		}
		switch test.Outcome {
		case ci.JUnitSkipped:
			totals.Skipped++
		case ci.JUnitFailed:
			totals.Failures++
		case ci.JUnitErrored:
			totals.Errors++
		}
	}
	totals.Executed = len(cases) - totals.Skipped
	if req.TestGate != nil {
		matches := jobQuarantineMatches(req.TestGate.Quarantine, cases, counts)
		result := evaluateJobTestGate(*req.TestGate, status, totals, matches, h.now().UTC())
		q := job.Progress.Quality
		if q == nil {
			q = &api.SandboxJobQuality{Passed: true}
			job.Progress.Quality = q
		}
		q.TestGate = &result
		if result.Outcome != "not_evaluated" {
			q.Checked++
		}
		q.Passed = q.Passed && result.Outcome != "failed"
	}
	if status == "parsed" {
		summary.Totals = &totals
		retainJobJUnit(summary, cases, counts)
	}
}

func (h *Handler) readJobJUnit(ctx context.Context, job *agentstore.SandboxJob, token string) (string, []ci.JUnitCase) {
	req := job.Request
	ctx, cancel := context.WithTimeout(ctx, api.SandboxJobOutputReadSec*time.Second)
	defer cancel()
	raw, truncated, err := h.JobClient.ReadSandboxFile(ctx, job.SandboxID, token, path.Join(sandboxJobWorkdir(job), req.JUnitFile), api.CIJUnitMaxBytes)
	if err != nil {
		return "unavailable", nil
	}
	if truncated {
		return "too_large", nil
	}
	report, cases, err := ci.ParseJUnitCases(ctx, raw, ci.ArtifactRef{Path: req.JUnitFile, Bytes: int64(len(raw))})
	if err != nil {
		return "unavailable", nil
	}
	switch report.Status {
	case ci.ReportParsed:
		return "parsed", cases
	case ci.ReportLimit:
		return "too_large", nil
	default:
		return "invalid", nil
	}
}

func retainJobJUnit(summary *agentstore.SandboxJobJUnit, cases []ci.JUnitCase, counts map[ci.JUnitCaseID]int) {
	// Include the object, array delimiters and largest possible omitted
	// count in the bound, even when names expand during JSON encoding.
	envelope, _ := json.Marshal(agentstore.SandboxJobJUnit{Status: summary.Status, Totals: summary.Totals, Cases: []agentstore.SandboxJobTestCase{{}}, Omitted: len(cases)})
	remaining := api.SandboxJobJUnitSummaryMaxBytes - len(envelope)
	for _, test := range cases {
		if !test.Identified || counts[test.ID] != 1 || test.Outcome == ci.JUnitSkipped || len(summary.Cases) >= api.SandboxJobJUnitCasesMax {
			summary.Omitted++
			continue
		}
		item := agentstore.SandboxJobTestCase{Suite: test.ID.Suite, Class: test.ID.Class, Name: test.ID.Name, Failed: test.Outcome == ci.JUnitFailed || test.Outcome == ci.JUnitErrored, Errored: test.Outcome == ci.JUnitErrored}
		encoded, err := json.Marshal(item)
		if err != nil || len(encoded)+1 > remaining {
			summary.Omitted++
			continue
		}
		remaining -= len(encoded) + 1
		summary.Cases = append(summary.Cases, item)
	}
}
