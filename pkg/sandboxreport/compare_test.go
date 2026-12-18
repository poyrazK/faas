package sandboxreport_test

import (
	"bytes"
	"context"
	"crypto/sha256"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"slices"
	"testing"
	"time"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/ci"
	"github.com/onebox-faas/faas/pkg/sandboxreport"
	"github.com/onebox-faas/faas/pkg/workspacearchive"
)

func TestSandboxJobComparisonMatchesObservedCases(t *testing.T) {
	const beforeXML = `<testsuite name="unit">
	  <testcase name="fixed"><failure/></testcase>
	  <testcase name="regression"/>
	  <testcase name="removed"><error/></testcase>
	  <testcase name="was_skipped"><skipped/></testcase>
	</testsuite>`
	const afterXML = `<testsuite name="unit">
	  <testcase name="regression"><error/></testcase>
	  <testcase name="fixed"/>
	  <testcase name="added"><failure/></testcase>
	  <testcase name="was_skipped"><failure/></testcase>
	</testsuite>`
	left, baseline := comparisonArchive(t, "left-archive", beforeXML)
	right, candidate := comparisonArchive(t, "right-archive", afterXML)
	start := time.Unix(100, 0)
	finish := start.Add(1250 * time.Millisecond)
	beforeExit, afterExit := 7, 2
	before := api.SandboxJob{
		ID: "before", State: api.SandboxJobFailed, ExitCode: &beforeExit, Archive: &baseline,
		Checkout: &api.SandboxCheckout{CommitSHA: "baseline-sha"},
		Template: "go", TemplateBuildID: "build-1",
		Network:  &api.SandboxNetwork{Mode: "web", Allow: []string{"b.example.org", "a.example.org"}},
		Failure:  &api.SandboxJobFailure{Phase: "command", Code: api.SandboxJobFailureCommandExit},
		Timeline: []api.SandboxJobPhase{{Name: "command", StartedAt: start, FinishedAt: &finish, Outcome: "failed"}},
	}
	after := api.SandboxJob{
		ID: "after", State: api.SandboxJobFailed, ExitCode: &afterExit, Archive: &candidate,
		SourceSnapshot: &api.SandboxSnapshot{ID: "source-snapshot"},
		Template:       "go", TemplateBuildID: "build-2",
		Network:  &api.SandboxNetwork{Mode: "web", Allow: []string{"a.example.org", "b.example.org"}},
		Timeline: []api.SandboxJobPhase{{Name: "command", StartedAt: start}},
	}
	result, err := sandboxreport.CompareJobs(t.Context(), before.ID, after.ID, "junit.xml", testJobLookup(before, after), comparisonReader(left, right))
	if err != nil {
		t.Fatal(err)
	}
	if !slices.Equal(result.SetupChanges, []string{"source", "template"}) || *result.Before.ExitCode != 7 ||
		result.Before.Failure.Code != api.SandboxJobFailureCommandExit || result.Before.Source.CommitSHA != "baseline-sha" ||
		*result.Before.Phases[0].DurationMS != 1250 || result.After.Phases[0].DurationMS != nil ||
		result.After.Source.SnapshotID != "source-snapshot" || *result.After.ExitCode != 2 {
		t.Fatalf("job comparison = %+v", result)
	}
	junit := result.JUnit
	if junit.CaseSet != "different" || *junit.Delta != (ci.TestCounts{Failed: 1, Skipped: -1}) ||
		*junit.Before.Counts != (ci.TestCounts{Tests: 4, Passed: 1, Failed: 1, Errors: 1, Skipped: 1}) ||
		*junit.After.Counts != (ci.TestCounts{Tests: 4, Passed: 1, Failed: 2, Errors: 1}) {
		t.Fatalf("JUnit comparison = %+v", junit)
	}
	expected := []sandboxreport.JUnitCaseChange{
		{JUnitCaseID: ci.JUnitCaseID{Suite: "unit", Name: "fixed"}, Before: ci.JUnitFailed, After: ci.JUnitPassed},
		{JUnitCaseID: ci.JUnitCaseID{Suite: "unit", Name: "regression"}, Before: ci.JUnitPassed, After: ci.JUnitErrored},
	}
	if !slices.Equal(junit.CaseChanges, expected) {
		t.Fatalf("JUnit case changes = %+v, want %+v", junit.CaseChanges, expected)
	}
}

func TestSandboxJobComparisonOmitsAmbiguousTestMatches(t *testing.T) {
	left, baseline := comparisonArchive(t, "left-archive", `<testsuite name="unit">
	  <testcase name="duplicate"><failure/></testcase><testcase name="duplicate"/><testcase name=""/></testsuite>`)
	right, candidate := comparisonArchive(t, "right-archive", `<testsuite name="unit"><testcase name="duplicate"/></testsuite>`)
	before := api.SandboxJob{ID: "before", Archive: &baseline}
	after := api.SandboxJob{ID: "after", Archive: &candidate}
	result, err := sandboxreport.CompareJobs(t.Context(), before.ID, after.ID, "junit.xml", testJobLookup(before, after), comparisonReader(left, right))
	if err != nil {
		t.Fatal(err)
	}
	if result.JUnit.CaseSet != "unknown" || len(result.JUnit.CaseChanges) != 0 || result.JUnit.Delta == nil {
		t.Fatalf("ambiguous JUnit case comparison = %+v", result.JUnit)
	}
}

func TestSandboxJobComparisonHandlesReportAccess(t *testing.T) {
	left, baseline := comparisonArchive(t, "left-archive", `<testsuite><testcase name="test"/></testsuite>`)
	before := api.SandboxJob{ID: "before", State: api.SandboxJobSucceeded, Archive: &baseline}
	after := api.SandboxJob{ID: "after", State: api.SandboxJobFailed, Archive: &api.PersistSandboxWorkspaceResponse{SnapshotID: "unavailable"}}
	for _, tc := range []struct {
		name        string
		err         error
		unavailable bool
	}{
		{"expired at link issuance", &api.APIError{Problem: api.Problem{Status: http.StatusNotFound, Code: api.CodeSandboxSnapshotNotFound}}, true},
		{"expired during download", &api.APIError{Problem: api.Problem{Status: http.StatusNotFound, Code: "http_error"}}, true},
		{"authorization denied", &api.APIError{Problem: api.Problem{Status: http.StatusForbidden, Code: "forbidden"}}, false},
		{"checksum mismatch", errors.New("verification failed"), false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			read := func(ctx context.Context, receipt api.PersistSandboxWorkspaceResponse, inspect func(io.Reader, int64) error) error {
				if receipt.SnapshotID == after.Archive.SnapshotID {
					return tc.err
				}
				return comparisonReader(left, nil)(ctx, receipt, inspect)
			}
			result, err := sandboxreport.CompareJobs(t.Context(), before.ID, after.ID, "junit.xml", testJobLookup(before, after), read)
			if tc.unavailable {
				if err != nil || result.After.JobID != after.ID || result.JUnit.After.Status != "unavailable" ||
					result.JUnit.Before.Counts == nil || result.JUnit.Delta != nil || len(result.JUnit.CaseChanges) != 0 {
					t.Fatalf("expired report comparison = %+v, %v", result, err)
				}
			} else if !errors.Is(err, tc.err) || result.Before.JobID != "" || result.JUnit != nil {
				t.Fatalf("unverified report comparison = %+v, %v", result, err)
			}
		})
	}
}

func testJobLookup(before, after api.SandboxJob) func(context.Context, string) (api.SandboxJob, error) {
	return func(_ context.Context, id string) (api.SandboxJob, error) {
		switch id {
		case before.ID:
			return before, nil
		case after.ID:
			return after, nil
		default:
			return api.SandboxJob{}, fmt.Errorf("unexpected job ID %q", id)
		}
	}
}

func comparisonArchive(t *testing.T, id, junit string) ([]byte, api.PersistSandboxWorkspaceResponse) {
	t.Helper()
	source := t.TempDir()
	if err := os.WriteFile(filepath.Join(source, "junit.xml"), []byte(junit), 0o600); err != nil {
		t.Fatal(err)
	}
	var packed bytes.Buffer
	if err := workspacearchive.Create(&packed, source, api.CIJUnitMaxBytes, 10); err != nil {
		t.Fatal(err)
	}
	return packed.Bytes(), api.PersistSandboxWorkspaceResponse{
		SnapshotID: id, Bytes: int64(packed.Len()), SHA256: fmt.Sprintf("%x", sha256.Sum256(packed.Bytes())),
	}
}

func comparisonReader(before, after []byte) sandboxreport.VerifiedArchiveReader {
	return func(_ context.Context, receipt api.PersistSandboxWorkspaceResponse, inspect func(io.Reader, int64) error) error {
		body := before
		if receipt.SnapshotID == "right-archive" {
			body = after
		}
		return workspacearchive.ReadVerified(bytes.NewReader(body), receipt.Bytes, receipt.SHA256, func(r io.Reader) error {
			return inspect(r, api.CIJUnitMaxBytes)
		})
	}
}

func TestSandboxJobComparisonOverlapsVerifiedReads(t *testing.T) {
	const report = `<testsuite name="unit"><testcase name="ready"/></testsuite>`
	left, baseline := comparisonArchive(t, "left-archive", report)
	right, candidate := comparisonArchive(t, "right-archive", report)
	before := api.SandboxJob{ID: "before", Archive: &baseline}
	after := api.SandboxJob{ID: "after", Archive: &candidate}
	inspect := comparisonReader(left, right)
	rightStarted := make(chan struct{})
	ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
	defer cancel()
	read := func(ctx context.Context, receipt api.PersistSandboxWorkspaceResponse, visit func(io.Reader, int64) error) error {
		if receipt.SnapshotID == "right-archive" {
			close(rightStarted)
		} else {
			select {
			case <-rightStarted:
			case <-ctx.Done():
				return ctx.Err()
			}
		}
		return inspect(ctx, receipt, visit)
	}
	result, err := sandboxreport.CompareJobs(ctx, before.ID, after.ID, "junit.xml", testJobLookup(before, after), read)
	if err != nil || result.JUnit == nil || result.JUnit.Delta == nil || result.JUnit.Delta.Tests != 0 {
		t.Fatalf("comparison = %+v, %v", result.JUnit, err)
	}
}
