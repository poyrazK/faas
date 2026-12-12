// Package sandboxreport summarizes reports saved in sandbox job archives.
package sandboxreport

import (
	"context"
	"errors"
	"io"
	"io/fs"
	"net/http"
	"strings"
	"unicode"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/ci"
	"github.com/onebox-faas/faas/pkg/workspacearchive"
)

type JUnitSummary struct {
	JobID     string         `json:"job_id"`
	JobState  string         `json:"job_state"`
	ExitCode  *int           `json:"exit_code,omitempty"`
	Signal    int            `json:"signal,omitempty"`
	Path      string         `json:"path"`
	Counts    ci.TestCounts  `json:"counts"`
	Failures  []JUnitFailure `json:"failures,omitempty"`
	Truncated bool           `json:"truncated,omitempty"`
}

type JUnitFailure struct {
	Suite string `json:"suite,omitempty"`
	Class string `json:"class,omitempty"`
	Name  string `json:"name"`
	Kind  string `json:"kind"`
}

const (
	archiveUnavailable  = "sandbox_job_archive_unavailable"
	reportNotFound      = "sandbox_job_report_not_found"
	reportInvalid       = "sandbox_job_report_invalid"
	reportLimitExceeded = "sandbox_job_report_limit_exceeded"
)

// VerifiedArchiveReader reads an authorized archive and verifies its receipt before returning success.
// Job comparisons may call it concurrently for separate archives.
type VerifiedArchiveReader func(context.Context, api.PersistSandboxWorkspaceResponse, func(io.Reader, int64) error) error

// ValidatePath requires a literal file path relative to the saved artifact directory.
func ValidatePath(path string) error {
	if len(path) > 4096 || !fs.ValidPath(path) || path == "." ||
		strings.ContainsRune(path, '\\') || strings.ContainsFunc(path, unicode.IsControl) {
		return reportError(http.StatusBadRequest, "invalid_argument", "Invalid report path", "provide a file path relative to the saved artifact directory")
	}
	return nil
}

// SummarizeJUnit reads a validated path using the caller's authorized archive reader.
// The reader must verify the entire archive against receipt before returning success.
func SummarizeJUnit(ctx context.Context, job api.SandboxJob, path string, readVerified VerifiedArchiveReader) (JUnitSummary, error) {
	raw, ref, err := readJUnit(ctx, job, path, readVerified)
	if err != nil {
		return JUnitSummary{}, err
	}
	report, err := ci.ParseJUnit(ctx, raw, ref)
	if err != nil {
		return JUnitSummary{}, err
	}
	if err := junitStatusError(report.Status); err != nil {
		return JUnitSummary{}, err
	}
	summary := JUnitSummary{
		JobID: job.ID, JobState: job.State, ExitCode: job.ExitCode, Signal: job.Signal,
		Path: path, Counts: report.TestCounts, Truncated: report.Truncated,
	}
	for _, failure := range report.Failures {
		summary.Failures = append(summary.Failures, JUnitFailure{
			Suite: failure.Suite, Class: failure.Class, Name: failure.Name, Kind: failure.Kind,
		})
	}
	return summary, nil
}

func readJUnit(ctx context.Context, job api.SandboxJob, path string, readVerified VerifiedArchiveReader) ([]byte, ci.ArtifactRef, error) {
	if job.Archive == nil {
		return nil, ci.ArtifactRef{}, reportError(http.StatusNotFound, archiveUnavailable, "Archive unavailable", "the job has no saved result directory")
	}
	var raw []byte
	var size int64
	var missing bool
	err := readVerified(ctx, *job.Archive, func(r io.Reader, maxBytes int64) error {
		var err error
		raw, size, err = workspacearchive.ReadFilePrefix(r, path, api.CIJUnitMaxBytes, maxBytes, api.SandboxArchiveEntriesMax)
		if errors.Is(err, fs.ErrNotExist) {
			// An absent file still requires verification of the archive.
			missing = true
			return nil
		}
		return err
	})
	if err != nil {
		return nil, ci.ArtifactRef{}, err
	}
	if missing {
		return nil, ci.ArtifactRef{}, reportError(http.StatusNotFound, reportNotFound, "JUnit report not found", "the saved artifact has no regular file at that path")
	}
	if size > api.CIJUnitMaxBytes {
		return nil, ci.ArtifactRef{}, reportError(http.StatusRequestEntityTooLarge, reportLimitExceeded, "JUnit report limit exceeded", "the JUnit file is larger than 1 MiB")
	}
	return raw, ci.ArtifactRef{Path: path, Bytes: size}, nil
}

func junitStatusError(status string) error {
	switch status {
	case ci.ReportParsed:
		return nil
	case ci.ReportLimit:
		return reportError(http.StatusRequestEntityTooLarge, reportLimitExceeded, "JUnit report limit exceeded", "the JUnit report exceeds the parser limits")
	default:
		return reportError(http.StatusUnprocessableEntity, reportInvalid, "Invalid JUnit report", "the file is malformed or is not a supported JUnit XML report")
	}
}

func reportError(status int, code, title, detail string) error {
	return &api.APIError{Problem: *api.NewProblem(status, code, title, detail)}
}
