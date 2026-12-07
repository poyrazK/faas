package main

import (
	"archive/zip"
	"bufio"
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"regexp"
	"strconv"
	"strings"

	"github.com/onebox-faas/faas/pkg/api"
)

const (
	recoveryCIArtifactPrefix = "gregale-postgres-recovery"
	recoveryCIReportFilename = recoveryCIArtifactPrefix + ".json"
	maxRecoveryCIArchive     = 2 << 20
	maxRecoveryCIReport      = 1 << 20
)

var (
	recoveryCIRepoPattern         = regexp.MustCompile(`^[a-zA-Z0-9_.-]+/[a-zA-Z0-9_.-]+$`)
	recoveryCIWorkflowNamePattern = regexp.MustCompile(`^[a-zA-Z0-9_.-]+\.ya?ml$`)
	recoveryCIArtifactPattern     = regexp.MustCompile(`^[a-zA-Z0-9_.-]{1,160}$`)
)

type postgresRecoveryCIGitHubRepo struct {
	ID       json.Number `json:"id"`
	FullName string      `json:"full_name"`
}

type postgresRecoveryCIGitHubRun struct {
	ID             json.Number                   `json:"id"`
	Attempt        json.Number                   `json:"run_attempt"`
	Path           string                        `json:"path"`
	HeadSHA        string                        `json:"head_sha"`
	Status         string                        `json:"status"`
	Repository     postgresRecoveryCIGitHubRepo  `json:"repository"`
	HeadRepository *postgresRecoveryCIGitHubRepo `json:"head_repository"`
}

func validRecoveryCIGitHubNumber(value string) bool {
	number, err := strconv.ParseUint(value, 10, 64)
	return err == nil && number != 0 && strconv.FormatUint(number, 10) == value
}

func validRecoveryCIReportRepo(repo string) bool {
	owner, name, _ := strings.Cut(repo, "/")
	return len(repo) <= 200 && recoveryCIRepoPattern.MatchString(repo) &&
		owner != "." && owner != ".." && name != "." && name != ".."
}

func recoveryCIWorkflowPath(path string) string {
	name := strings.TrimPrefix(path, ".github/workflows/")
	if !recoveryCIWorkflowNamePattern.MatchString(name) {
		return ""
	}
	return ".github/workflows/" + name
}

func readRecoveryCIGitHubRun(ctx context.Context, repo, runID, attempt, workflow, commit, excludedEnv string) (postgresRecoveryCIGitHubRun, error) {
	var run postgresRecoveryCIGitHubRun
	endpoint := "repos/" + repo + "/actions/runs/" + runID
	if attempt != "" {
		endpoint += "/attempts/" + attempt
	}
	raw, status, err := readRecoveryCIGitHubResponse(ctx, excludedEnv, 256<<10, endpoint)
	if err != nil {
		return run, recoveryCIGitHubReadProblem(status, "recovery_ci_run_unavailable", "Could not read the selected GitHub run attempt.", "Authenticate gh for github.com and check the repository, run ID, and attempt.")
	}
	if json.Unmarshal(raw, &run) != nil {
		return run, invalidRecoveryCIReport("GitHub returned invalid run metadata.")
	}
	if !run.matches(repo, runID, attempt, workflow, commit) || (run.HeadRepository != nil && run.HeadRepository.ID != run.Repository.ID) {
		return run, recoveryCIReportProblem(http.StatusConflict, "recovery_ci_run_mismatch", "The GitHub run does not match the expected repository, workflow, attempt, and reviewed commit.", "Select the run that checked this release record.")
	}
	if run.Status != "completed" {
		return run, recoveryCIReportProblem(http.StatusConflict, "recovery_ci_run_pending", "This GitHub run attempt has not completed.", "Read the report again after the attempt finishes.")
	}
	return run, nil
}

func readRecoveryCIGitHubResponse(ctx context.Context, excludedEnv string, maxBodyBytes int64, endpoint string) ([]byte, int, error) {
	// gh exits nonzero for HTTP errors, so retain the response status for
	// retry classification. Bound the body separately from the headers.
	const maxHeaderBytes = 64 << 10
	var raw bytes.Buffer
	_, cmdErr := copyPostgresRecoveryCIGitHub(ctx, excludedEnv, &raw, maxBodyBytes+maxHeaderBytes, "--include", endpoint)
	response, err := http.ReadResponse(bufio.NewReader(&raw), &http.Request{Method: http.MethodGet})
	if err != nil {
		return nil, 0, err
	}
	defer response.Body.Close()
	status := response.StatusCode
	if cmdErr != nil {
		return nil, status, cmdErr
	}
	if status != http.StatusOK {
		return nil, status, fmt.Errorf("unexpected GitHub response status %d", status)
	}
	body, err := io.ReadAll(io.LimitReader(response.Body, maxBodyBytes+1))
	if int64(len(body)) > maxBodyBytes {
		return nil, status, errPostgresCIGitHubResponseTooLarge
	}
	return body, status, err
}

func recoveryCIGitHubReadProblem(status int, code, detail, hint string) error {
	retryable := status == http.StatusNotFound || status == http.StatusTooManyRequests ||
		status >= http.StatusInternalServerError && status <= 599
	return &api.APIError{Problem: api.Problem{
		Status: http.StatusBadGateway, Code: code, Title: "PostgreSQL recovery CI report",
		Detail: detail, Hint: hint, Retryable: &retryable,
	}}
}

func (run postgresRecoveryCIGitHubRun) matches(repo, runID, attempt, workflow, commit string) bool {
	path, _, _ := strings.Cut(run.Path, "@")
	return run.ID.String() == runID && validRecoveryCIGitHubNumber(run.Attempt.String()) &&
		(attempt == "" || run.Attempt.String() == attempt) && strings.EqualFold(run.Repository.FullName, repo) &&
		validRecoveryCIGitHubNumber(run.Repository.ID.String()) && run.HeadSHA == commit &&
		path != "" && recoveryCIWorkflowPath(path) == path && (workflow == "" || workflow == path)
}

func downloadRecoveryCIReport(ctx context.Context, run postgresRecoveryCIGitHubRun, name, excludedEnv string) ([]byte, error) {
	repo := "repos/" + run.Repository.FullName + "/actions/"
	query := url.Values{"name": {name}}
	path := repo + "runs/" + run.ID.String() + "/artifacts?" + query.Encode()
	raw, status, err := readRecoveryCIGitHubResponse(ctx, excludedEnv, 128<<10, path)
	if err != nil {
		return nil, recoveryCIGitHubReadProblem(status, "recovery_ci_artifact_list_failed", "Could not list artifacts for the GitHub run.", "Check gh read access to the repository's Actions artifacts.")
	}
	var list struct {
		TotalCount int `json:"total_count"`
		Artifacts  []struct {
			ID          json.Number `json:"id"`
			Name        string      `json:"name"`
			Size        int64       `json:"size_in_bytes"`
			Expired     bool        `json:"expired"`
			Digest      string      `json:"digest"`
			WorkflowRun *struct {
				ID           json.Number `json:"id"`
				RepositoryID json.Number `json:"repository_id"`
				HeadSHA      string      `json:"head_sha"`
			} `json:"workflow_run"`
		} `json:"artifacts"`
	}
	if json.Unmarshal(raw, &list) != nil {
		return nil, invalidRecoveryCIReport("GitHub returned invalid artifact metadata.")
	}
	if list.TotalCount == 0 && len(list.Artifacts) == 0 {
		return nil, recoveryCIReportProblem(http.StatusNotFound, "recovery_ci_report_missing", "This run attempt has no recovery report with the selected artifact name.", "Check the recovery Action and its artifact upload step. Use --artifact if the step used a custom name.")
	}
	if list.TotalCount != 1 || len(list.Artifacts) != 1 {
		return nil, recoveryCIReportProblem(http.StatusConflict, "recovery_ci_artifact_ambiguous", "The report artifact is ambiguous within this run.", "Use an artifact name unique to the run attempt and recovery job.")
	}
	artifact := list.Artifacts[0]
	if artifact.Name != name || !validRecoveryCIGitHubNumber(artifact.ID.String()) ||
		(artifact.WorkflowRun != nil && (artifact.WorkflowRun.ID != run.ID ||
			artifact.WorkflowRun.RepositoryID != run.Repository.ID || artifact.WorkflowRun.HeadSHA != run.HeadSHA)) {
		return nil, invalidRecoveryCIReport("GitHub returned artifact metadata for a different run.")
	}
	if artifact.Expired {
		return nil, recoveryCIReportProblem(http.StatusGone, "recovery_ci_artifact_expired", "GitHub has expired this recovery report artifact.", "Run the check again for fresh evidence.")
	}
	if artifact.Size <= 0 || artifact.Size > maxRecoveryCIArchive {
		return nil, invalidRecoveryCIReport("The recovery report archive is empty or too large.")
	}
	zipped, status, err := readRecoveryCIGitHubResponse(ctx, excludedEnv, maxRecoveryCIArchive, repo+"artifacts/"+artifact.ID.String()+"/zip")
	if err != nil {
		return nil, recoveryCIGitHubReadProblem(status, "recovery_ci_artifact_download_failed", "Could not read the recovery report archive.", "Check the artifact's retention and GitHub Actions access.")
	}
	if artifact.Digest != "" && !strings.EqualFold(artifact.Digest, fmt.Sprintf("sha256:%x", sha256.Sum256(zipped))) {
		return nil, invalidRecoveryCIReport("The archive did not match its GitHub artifact digest.")
	}
	return readRecoveryCIArchive(zipped)
}

func readRecoveryCIArchive(zipped []byte) ([]byte, error) {
	archive, err := zip.NewReader(bytes.NewReader(zipped), int64(len(zipped)))
	if err != nil {
		return nil, invalidRecoveryCIReport("The recovery report artifact is not a readable ZIP archive.")
	}
	var report *zip.File
	for _, file := range archive.File {
		if file.Name != recoveryCIReportFilename {
			continue
		}
		if report != nil || !file.Mode().IsRegular() || file.UncompressedSize64 > maxRecoveryCIReport {
			return nil, invalidRecoveryCIReport("The archive does not contain a unique, bounded regular report file.")
		}
		report = file
	}
	if report == nil {
		return nil, invalidRecoveryCIReport("The expected recovery report file is missing from the archive root.")
	}
	body, err := report.Open()
	if err != nil {
		return nil, invalidRecoveryCIReport("The recovery report file could not be opened.")
	}
	defer body.Close()
	raw, err := io.ReadAll(io.LimitReader(body, maxRecoveryCIReport+1))
	if err != nil || len(raw) > maxRecoveryCIReport {
		return nil, invalidRecoveryCIReport("The recovery report file could not be read within the size limit.")
	}
	return raw, nil
}

func invalidRecoveryCIReport(detail string) error {
	return recoveryCIReportProblem(http.StatusBadGateway, "recovery_ci_report_invalid", detail, "Upload the unmodified recovery Action report for this run attempt.")
}

func recoveryCIReportProblem(status int, code, detail, hint string) error {
	return &api.APIError{Problem: api.Problem{
		Status: status, Code: code, Title: "PostgreSQL recovery CI report", Detail: detail, Hint: hint,
	}}
}
