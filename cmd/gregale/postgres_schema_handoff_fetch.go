package main

import (
	"archive/zip"
	"context"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"net/http"
	"os"
	"os/signal"
	"strings"
	"time"

	"github.com/onebox-faas/faas/pkg/api"
)

const (
	// The archive accommodates the largest supported evidence set plus ZIP framing.
	maxPostgresSchemaHandoffArchive = 2*api.MaxPromotionPostgresSchemaBaselines*maxPostgresSchemaBaselineBytes +
		maxPostgresSchemaReviewBytes + api.MaxPromotionPostgresSchemaManifestBytes + maxPostgresSchemaHandoffBytes + (2 << 20)
	maxPostgresSchemaHandoffArtifactReceipt = 16 << 10
)

type postgresSchemaHandoffArtifactReceipt struct {
	SchemaVersion int    `json:"schema_version"`
	Repository    string `json:"repository"`
	RepositoryID  string `json:"repository_id"`
	Workflow      string `json:"workflow"`
	RunID         string `json:"run_id"`
	RunAttempt    string `json:"run_attempt"`
	CommitSHA     string `json:"commit_sha"`
	ArtifactID    string `json:"artifact_id"`
	HandoffSHA256 string `json:"handoff_sha256"`
}

type postgresSchemaHandoffArtifact struct {
	ID          json.Number `json:"id"`
	Size        int64       `json:"size_in_bytes"`
	Expired     bool        `json:"expired"`
	Digest      string      `json:"digest"`
	WorkflowRun *struct {
		ID           json.Number `json:"id"`
		RepositoryID json.Number `json:"repository_id"`
		HeadSHA      string      `json:"head_sha"`
	} `json:"workflow_run"`
}

func cmdPostgresSchemaHandoff(args []string) int {
	if len(args) > 0 {
		switch args[0] {
		case "prepare":
			return cmdPostgresSchemaHandoffPrepare(args[1:])
		case "fetch":
			return cmdPostgresSchemaHandoffFetch(args[1:])
		}
	}
	PrintUsage(os.Stderr, "usage: gregale postgres schema handoff <prepare|fetch>", "postgres")
	return 1
}

func cmdPostgresSchemaHandoffPrepare(args []string) int {
	fs := newFlagSet("postgres schema handoff prepare", flag.ContinueOnError)
	artifact := fs.String("artifact-id", "", "exact artifact ID returned by the GitHub upload step")
	digest := fs.String("handoff-sha256", "", "handoff checksum from the trusted schema review")
	out := fs.String("out", "", "new file for the trusted artifact receipt")
	if err := parseInterspersed(fs, args); err != nil {
		return 1
	}
	if fs.NArg() != 0 || *artifact == "" || *digest == "" || *out == "" {
		PrintUsage(os.Stderr, "usage: gregale postgres schema handoff prepare --artifact-id ID --handoff-sha256 SHA256 --out FILE [--json]", "postgres")
		return 1
	}
	repository := os.Getenv("GITHUB_REPOSITORY")
	workflowRef, ok := strings.CutPrefix(os.Getenv("GITHUB_WORKFLOW_REF"), repository+"/")
	workflow, ref, _ := strings.Cut(workflowRef, "@")
	receipt := postgresSchemaHandoffArtifactReceipt{
		SchemaVersion: 1, Repository: repository, RepositoryID: os.Getenv("GITHUB_REPOSITORY_ID"), Workflow: workflow,
		RunID: os.Getenv("GITHUB_RUN_ID"), RunAttempt: os.Getenv("GITHUB_RUN_ATTEMPT"), CommitSHA: os.Getenv("GITHUB_SHA"),
		ArtifactID: *artifact, HandoffSHA256: *digest,
	}
	if !ok || ref == "" || !receipt.valid() {
		return printErr("PostgreSQL schema handoff", schemaHandoffArtifactProblem(http.StatusBadRequest, "handoff_artifact_receipt_invalid",
			"A valid GitHub Actions run identity, exact artifact ID, and trusted review checksum are required.", "Run prepare in the trusted review job after uploading the handoff."))
	}
	if err := writeNewPrivateJSONFile(*out, receipt); err != nil {
		return printErr("PostgreSQL schema handoff", err)
	}
	if jsonOutput {
		return jsonOut(writeJSON(receipt))
	}
	_, _ = fmt.Fprintf(osStdout, "Saved PostgreSQL handoff artifact receipt %q\n", *out)
	return 0
}

func (receipt postgresSchemaHandoffArtifactReceipt) valid() bool {
	return receipt.SchemaVersion == 1 && validRecoveryCIReportRepo(receipt.Repository) && validRecoveryCIGitHubNumber(receipt.RepositoryID) &&
		receipt.Workflow != "" && recoveryCIWorkflowPath(receipt.Workflow) == receipt.Workflow &&
		validRecoveryCIGitHubNumber(receipt.RunID) && validRecoveryCIGitHubNumber(receipt.RunAttempt) && validGitOpsPlanCommit(receipt.CommitSHA) &&
		validRecoveryCIGitHubNumber(receipt.ArtifactID) && validPostgresSchemaReviewFingerprint(receipt.HandoffSHA256)
}

func readPostgresSchemaHandoffArtifactReceipt(path string) (postgresSchemaHandoffArtifactReceipt, error) {
	var receipt postgresSchemaHandoffArtifactReceipt
	body, err := readHostingSetupFile(path, maxPostgresSchemaHandoffArtifactReceipt)
	if err == nil {
		decoder := json.NewDecoder(strings.NewReader(body))
		decoder.DisallowUnknownFields()
		var trailing any
		if decoder.Decode(&receipt) == nil && decoder.Decode(&trailing) == io.EOF && receipt.valid() {
			return receipt, nil
		}
	}
	return receipt, schemaHandoffArtifactProblem(http.StatusBadRequest, "handoff_artifact_receipt_invalid",
		"The supplied file is not a valid version 1 PostgreSQL handoff artifact receipt.", "Use the receipt from the trusted review job.")
}

func cmdPostgresSchemaHandoffFetch(args []string) int {
	fs := newFlagSet("postgres schema handoff fetch", flag.ContinueOnError)
	stamp := fs.String("receipt", "", "trusted artifact receipt from the review job")
	out := fs.String("out", "", "new private directory for the verified schema handoff")
	if err := parseInterspersed(fs, args); err != nil {
		return 1
	}
	if fs.NArg() != 0 || *stamp == "" || *out == "" {
		PrintUsage(os.Stderr, "usage: gregale postgres schema handoff fetch --receipt FILE --out DIR [--json]", "postgres")
		return 1
	}
	receipt, err := readPostgresSchemaHandoffArtifactReceipt(*stamp)
	if err != nil {
		return printErr("PostgreSQL schema handoff", err)
	}
	directory, err := resolvePostgresSchemaBundleDirectory(*out)
	if err != nil {
		return printErr("PostgreSQL schema handoff", schemaHandoffArtifactProblem(http.StatusConflict, "handoff_directory_unavailable",
			err.Error(), "Choose a new output directory under a writable parent."))
	}
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt)
	defer stop()
	ctx, cancel := context.WithTimeout(ctx, 3*time.Minute)
	defer cancel()
	if err := receipt.fetch(ctx, directory); err != nil {
		return printErr("PostgreSQL schema handoff", err)
	}
	if jsonOutput {
		return jsonOut(writeJSON(struct {
			SchemaVersion int                      `json:"schema_version"`
			Status        string                   `json:"status"`
			Code          string                   `json:"code"`
			Handoff       postgresSchemaHandoffRef `json:"handoff"`
			ActionInputs  map[string]string        `json:"action_inputs"`
		}{
			SchemaVersion: 1, Status: "fetched", Code: "handoff_artifact_verified",
			Handoff:      postgresSchemaHandoffRef{Directory: directory, SHA256: receipt.HandoffSHA256},
			ActionInputs: map[string]string{"handoff-dir": directory, "expected-handoff-sha256": receipt.HandoffSHA256},
		}))
	}
	_, _ = fmt.Fprintf(osStdout, "Verified PostgreSQL handoff from GitHub artifact %s\nHandoff directory %q\nHandoff checksum %s\n",
		receipt.ArtifactID, directory, receipt.HandoffSHA256)
	return 0
}

func (receipt postgresSchemaHandoffArtifactReceipt) fetch(ctx context.Context, output string) error {
	endpoint := "repos/" + receipt.Repository + "/actions/"
	data, err := readPostgresRecoveryCIGitHub(ctx, "FAAS_TOKEN", 256<<10, endpoint+"runs/"+receipt.RunID+"/attempts/"+receipt.RunAttempt)
	if err != nil {
		return unavailableSchemaHandoffArtifact("Could not read the selected GitHub run attempt.")
	}
	var run postgresRecoveryCIGitHubRun
	if json.Unmarshal(data, &run) != nil || run.Repository.ID.String() != receipt.RepositoryID ||
		!run.matches(receipt.Repository, receipt.RunID, receipt.RunAttempt, receipt.Workflow, receipt.CommitSHA) {
		return mismatchedSchemaHandoffArtifact("The GitHub run attempt differs from the trusted artifact receipt.")
	}
	artifactEndpoint := endpoint + "artifacts/" + receipt.ArtifactID
	artifact, err := receipt.readArtifact(ctx, artifactEndpoint)
	if err != nil {
		return err
	}
	return receipt.downloadArtifact(ctx, output, artifactEndpoint, artifact)
}

func (receipt postgresSchemaHandoffArtifactReceipt) readArtifact(ctx context.Context, endpoint string) (postgresSchemaHandoffArtifact, error) {
	var artifact postgresSchemaHandoffArtifact
	data, err := readPostgresRecoveryCIGitHub(ctx, "FAAS_TOKEN", 128<<10, endpoint)
	if err != nil {
		return artifact, unavailableSchemaHandoffArtifact("Could not read the selected GitHub artifact metadata.")
	}
	if json.Unmarshal(data, &artifact) != nil || artifact.ID.String() != receipt.ArtifactID || artifact.WorkflowRun == nil ||
		artifact.WorkflowRun.ID.String() != receipt.RunID || artifact.WorkflowRun.RepositoryID.String() != receipt.RepositoryID ||
		artifact.WorkflowRun.HeadSHA != receipt.CommitSHA {
		return artifact, mismatchedSchemaHandoffArtifact("The GitHub artifact differs from the repository, run, commit, or artifact ID in the trusted receipt.")
	}
	if artifact.Expired {
		return artifact, schemaHandoffArtifactProblem(http.StatusGone, "handoff_artifact_expired",
			"GitHub has expired the schema handoff artifact.", "Rerun the trusted review job and use its new artifact receipt.")
	}
	if artifact.Size <= 0 || artifact.Size > maxPostgresSchemaHandoffArchive {
		return artifact, invalidSchemaHandoffArtifact("The schema handoff archive is empty or exceeds the supported size.")
	}
	return artifact, nil
}

func (receipt postgresSchemaHandoffArtifactReceipt) downloadArtifact(ctx context.Context, output, endpoint string, artifact postgresSchemaHandoffArtifact) error {
	archive, err := os.CreateTemp("", ".gregale-schema-handoff-*.zip")
	if err != nil {
		return schemaHandoffArtifactProblem(http.StatusServiceUnavailable, "handoff_artifact_write_failed",
			"Could not create private scratch storage for the archive.", "Check temporary disk space and retry retrieval.")
	}
	defer func() { _ = archive.Close(); _ = os.Remove(archive.Name()) }()
	hash := sha256.New()
	size, err := copyPostgresRecoveryCIGitHub(ctx, "FAAS_TOKEN", io.MultiWriter(archive, hash), maxPostgresSchemaHandoffArchive, endpoint+"/zip")
	if errors.Is(err, errPostgresCIGitHubResponseTooLarge) {
		return invalidSchemaHandoffArtifact("The downloaded archive exceeds the supported size.")
	}
	var scratchError *os.PathError
	if errors.As(err, &scratchError) && scratchError.Op == "write" {
		return schemaHandoffArtifactProblem(http.StatusServiceUnavailable, "handoff_artifact_write_failed",
			"Could not save the archive to private scratch storage.", "Check temporary disk space and retry retrieval.")
	}
	if err != nil {
		if _, refreshedErr := receipt.readArtifact(ctx, endpoint); refreshedErr != nil {
			var problem *api.APIError
			if errors.As(refreshedErr, &problem) && problem.Problem.Code == "handoff_artifact_expired" {
				return refreshedErr
			}
		}
		return unavailableSchemaHandoffArtifact("Could not download the selected GitHub artifact.")
	}
	if artifact.Digest != "" && !strings.EqualFold(artifact.Digest, fmt.Sprintf("sha256:%x", hash.Sum(nil))) {
		return invalidSchemaHandoffArtifact("The downloaded archive does not match the GitHub artifact digest.")
	}
	contents, err := zip.NewReader(archive, size)
	if err != nil {
		return invalidSchemaHandoffArtifact("The schema handoff artifact is not a readable ZIP archive.")
	}
	return publishPostgresSchemaHandoffArchive(ctx, output, contents, receipt.HandoffSHA256)
}

func schemaHandoffArtifactProblem(status int, code, detail, hint string) error {
	return &api.APIError{Problem: api.Problem{
		Status: status, Code: code, Title: "PostgreSQL schema handoff", Detail: detail, Hint: hint,
	}}
}

func unavailableSchemaHandoffArtifact(detail string) error {
	return schemaHandoffArtifactProblem(http.StatusBadGateway, "handoff_artifact_unavailable", detail,
		"Check read access to GitHub Actions and retry with the same trusted receipt.")
}

func mismatchedSchemaHandoffArtifact(detail string) error {
	return schemaHandoffArtifactProblem(http.StatusConflict, "handoff_artifact_identity_mismatch", detail,
		"Use the receipt from the exact trusted review job and artifact upload.")
}

func invalidSchemaHandoffArtifact(detail string) error {
	return schemaHandoffArtifactProblem(http.StatusBadGateway, "handoff_artifact_invalid", detail,
		"Upload the complete, unmodified schema handoff directory from the trusted review job.")
}
