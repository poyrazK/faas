package sandboxreport

import (
	"context"
	"errors"
	"fmt"
	"net/http"

	"golang.org/x/sync/errgroup"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/ci"
)

type JUnitComparison struct {
	Path                 string            `json:"path"`
	Before               ComparedReport    `json:"before"`
	After                ComparedReport    `json:"after"`
	Delta                *ci.TestCounts    `json:"delta,omitempty"`
	CaseSet              string            `json:"case_set,omitempty"`
	CaseChanges          []JUnitCaseChange `json:"case_changes,omitempty"`
	CaseChangesTruncated bool              `json:"case_changes_truncated,omitempty"`
}

type ComparedReport struct {
	Status string         `json:"status"`
	Code   string         `json:"code,omitempty"`
	Hint   string         `json:"hint,omitempty"`
	Counts *ci.TestCounts `json:"counts,omitempty"`
}

type JUnitCaseChange struct {
	ci.JUnitCaseID
	Before string `json:"before"`
	After  string `json:"after"`
}

func compareJUnit(ctx context.Context, before, after api.SandboxJob, path string, readVerified VerifiedArchiveReader) (*JUnitComparison, error) {
	var left, right ComparedReport
	var leftCases, rightCases []ci.JUnitCase
	group, readCtx := errgroup.WithContext(ctx)
	group.Go(func() error {
		var err error
		left, leftCases, err = comparisonReport(readCtx, before, path, readVerified)
		if err != nil {
			return fmt.Errorf("read before JUnit report: %w", err)
		}
		return nil
	})
	sameJob := before.ID != "" && before.ID == after.ID
	if !sameJob {
		group.Go(func() error {
			var err error
			right, rightCases, err = comparisonReport(readCtx, after, path, readVerified)
			if err != nil {
				return fmt.Errorf("read after JUnit report: %w", err)
			}
			return nil
		})
	}
	if err := group.Wait(); err != nil {
		return nil, err
	}
	if sameJob {
		right, rightCases = left, leftCases
	}
	result := &JUnitComparison{Path: path, Before: left, After: right}
	if left.Counts == nil || right.Counts == nil {
		return result, nil
	}
	result.Delta = &ci.TestCounts{
		Tests: right.Counts.Tests - left.Counts.Tests, Passed: right.Counts.Passed - left.Counts.Passed,
		Failed: right.Counts.Failed - left.Counts.Failed, Errors: right.Counts.Errors - left.Counts.Errors,
		Skipped: right.Counts.Skipped - left.Counts.Skipped,
	}
	result.compareCases(leftCases, rightCases)
	return result, nil
}

func comparisonReport(ctx context.Context, job api.SandboxJob, path string, readVerified VerifiedArchiveReader) (ComparedReport, []ci.JUnitCase, error) {
	raw, ref, err := readJUnit(ctx, job, path, readVerified)
	if err != nil {
		return unavailableReport(err)
	}
	report, cases, err := ci.ParseJUnitCases(ctx, raw, ref)
	if err != nil {
		return ComparedReport{}, nil, err
	}
	if err := junitStatusError(report.Status); err != nil {
		return unavailableReport(err)
	}
	return ComparedReport{Status: "available", Counts: &report.TestCounts}, cases, nil
}

func unavailableReport(err error) (ComparedReport, []ci.JUnitCase, error) {
	var apiErr *api.APIError
	if !errors.As(err, &apiErr) {
		return ComparedReport{}, nil, err
	}
	problem := apiErr.Problem
	if problem.Status == http.StatusUnauthorized || problem.Status == http.StatusForbidden {
		return ComparedReport{}, nil, err
	}
	view := ComparedReport{Code: problem.Code}
	switch {
	case problem.Code == archiveUnavailable || problem.Code == reportNotFound ||
		problem.Code == api.CodeSandboxSnapshotNotFound ||
		problem.Code == "http_error" && (problem.Status == http.StatusNotFound || problem.Status == http.StatusGone):
		view.Status = "unavailable"
	case problem.Code == reportInvalid:
		view.Status = "invalid"
	case problem.Code == reportLimitExceeded:
		view.Status = "limit_exceeded"
	case problem.Code == api.CodeSandboxArtifactInspectionTooLarge:
		view.Status = "limit_exceeded"
		view.Hint = problem.Hint
	default:
		return ComparedReport{}, nil, err
	}
	return view, nil, nil
}

func (result *JUnitComparison) compareCases(before, after []ci.JUnitCase) {
	left, leftComplete := uniqueCases(before)
	right, rightComplete := uniqueCases(after)
	matched := 0
	for _, test := range before {
		if !test.Identified || left[test.ID] == "" || right[test.ID] == "" {
			continue
		}
		matched++
		previous, current := test.Outcome, right[test.ID]
		regressed := previous == ci.JUnitPassed && failing(current)
		recovered := current == ci.JUnitPassed && failing(previous)
		if !regressed && !recovered {
			continue
		}
		if len(result.CaseChanges) == api.CIJUnitMaxFailures {
			result.CaseChangesTruncated = true
			continue
		}
		result.CaseChanges = append(result.CaseChanges, JUnitCaseChange{JUnitCaseID: test.ID, Before: previous, After: current})
	}
	switch {
	case !leftComplete || !rightComplete:
		result.CaseSet = "unknown"
	case matched == len(before) && matched == len(after):
		result.CaseSet = "same"
	default:
		result.CaseSet = "different"
	}
}

// Duplicate suite/class/name tuples are ambiguous in that report.
func uniqueCases(cases []ci.JUnitCase) (map[ci.JUnitCaseID]string, bool) {
	outcomes := make(map[ci.JUnitCaseID]string, len(cases))
	complete := true
	for _, test := range cases {
		if !test.Identified {
			complete = false
			continue
		}
		if _, exists := outcomes[test.ID]; exists {
			complete = false
			outcomes[test.ID] = ""
			continue
		}
		outcomes[test.ID] = test.Outcome
	}
	return outcomes, complete
}

func failing(outcome string) bool {
	return outcome == ci.JUnitFailed || outcome == ci.JUnitErrored
}
