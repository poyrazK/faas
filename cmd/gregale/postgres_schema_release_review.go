package main

import (
	"bytes"
	"context"
	"encoding/json"
	"flag"
	"fmt"
	"os"
	"path"
	"strconv"
	"strings"
	"time"

	"github.com/onebox-faas/faas/pkg/api"
)

const maxPostgresSchemaReviewReportBytes = 16 << 10

type postgresSchemaPRReviewReport struct {
	SchemaVersion           int    `json:"schema_version"`
	Status                  string `json:"status"`
	Code                    string `json:"code"`
	BaseSHA                 string `json:"base_sha"`
	HeadSHA                 string `json:"head_sha"`
	ApprovedManifestSHA256  string `json:"approved_manifest_sha256"`
	CandidateManifestSHA256 string `json:"candidate_manifest_sha256"`
	HandoffSHA256           string `json:"handoff_sha256"`
}

type postgresSchemaReleaseCheck struct {
	SchemaVersion          int    `json:"schema_version"`
	Status                 string `json:"status"`
	Code                   string `json:"code"`
	Detail                 string `json:"detail"`
	ReleaseCommit          string `json:"release_commit,omitempty"`
	ReviewedManifestSHA256 string `json:"reviewed_manifest_sha256,omitempty"`
	ReleaseManifestSHA256  string `json:"release_manifest_sha256,omitempty"`
}

func cmdPostgresSchemaVerify(args []string) int {
	fs := newFlagSet("postgres schema verify", flag.ContinueOnError)
	report := fs.String("review-report", "", "trusted successful PostgreSQL baseline PR check report")
	commit := fs.String("release-commit", "", "exact release commit in the local repository")
	manifest := fs.String("manifest", "", "repository-relative path to the release digest manifest")
	out := fs.String("out", "", "new file for the verified release manifest")
	if err := parseInterspersed(fs, args); err != nil {
		return 1
	}
	if fs.NArg() != 0 || *report == "" || *commit == "" || *manifest == "" || *out == "" {
		PrintUsage(os.Stderr, "usage: gregale postgres schema verify --review-report FILE --release-commit SHA --manifest PATH --out FILE [--json]", "postgres")
		return 1
	}
	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
	defer cancel()
	result := postgresSchemaReleaseCheck{SchemaVersion: 1}
	return result.verify(ctx, *report, *commit, *manifest, *out).render()
}

func (r postgresSchemaReleaseCheck) verify(ctx context.Context, reportPath, commit, name, out string) postgresSchemaReleaseCheck {
	content, err := readHostingSetupFile(reportPath, maxPostgresSchemaReviewReportBytes)
	if err != nil {
		return r.outcome("failed", "postgres_schema_review_report_unavailable", "Retrieve the successful baseline check report from trusted CI.")
	}
	var report postgresSchemaPRReviewReport
	if json.Unmarshal([]byte(content), &report) != nil || report.SchemaVersion != 1 || report.Status != "verified" || report.Code != "schema_proposal_verified" ||
		!validPostgresSchemaGitSHA(report.BaseSHA) || !validPostgresSchemaGitSHA(report.HeadSHA) ||
		!validPostgresSchemaReviewFingerprint(report.ApprovedManifestSHA256) || !validPostgresSchemaReviewFingerprint(report.CandidateManifestSHA256) ||
		(report.HandoffSHA256 != "" && !validPostgresSchemaReviewFingerprint(report.HandoffSHA256)) {
		return r.outcome("blocked", "postgres_schema_review_report_invalid", "Use a verified version 1 baseline check report from trusted CI.")
	}
	r.ReviewedManifestSHA256 = report.CandidateManifestSHA256
	if !validPostgresSchemaGitSHA(commit) {
		return r.outcome("failed", "postgres_schema_release_commit_invalid", "Use the full lowercase release commit SHA.")
	}
	r.ReleaseCommit = commit
	if !validPostgresSchemaGitManifestPath(name) {
		return r.outcome("failed", "postgres_schema_release_manifest_path_invalid", "Use a repository-relative path to the committed schema manifest.")
	}
	resolved, err := postgresSchemaReleaseGit(ctx, "rev-parse", "--verify", "--end-of-options", commit+"^{commit}")
	if err != nil || strings.TrimSpace(resolved) != commit {
		return r.outcome("failed", "postgres_schema_release_commit_unavailable", "Fetch the exact release commit before rerunning the offline check.")
	}
	body, err := readPostgresSchemaReleaseBlob(ctx, commit, name)
	if err != nil {
		return r.outcome("blocked", "postgres_schema_release_manifest_unavailable", "Commit a bounded regular schema manifest at the configured path in the release commit.")
	}
	manifest, err := decodePromotionPostgresSchemaManifest(body)
	if err != nil {
		return r.outcome("blocked", "postgres_schema_release_manifest_invalid", "Use a valid version 1 digest manifest at the release commit.")
	}
	r.ReleaseManifestSHA256 = manifest.Fingerprint()
	if r.ReleaseManifestSHA256 != r.ReviewedManifestSHA256 {
		return r.outcome("blocked", "postgres_schema_release_manifest_mismatch", "Review the manifest in the release commit and rerun the baseline check.")
	}
	if err := publishCustomerOperationReceipt(out, []byte(body)); err != nil {
		return r.outcome("failed", "postgres_schema_release_manifest_write_failed", "Choose a new output file under a writable directory and retry verification.")
	}
	return r.outcome("verified", "postgres_schema_release_manifest_verified", "The committed release manifest matches the reviewed proposal. Use the verified file for live preflight.")
}

func validPostgresSchemaGitSHA(value string) bool {
	return (validGitOpsPlanCommit(value) || validPostgresSchemaReviewFingerprint(value)) && strings.Trim(value, "0") != ""
}

func validPostgresSchemaGitManifestPath(name string) bool {
	return name != "" && name != "." && name != ".." && !strings.HasPrefix(name, "../") && !path.IsAbs(name) &&
		path.Clean(name) == name && !strings.ContainsAny(name, "\\\x00\r\n\t")
}

func readPostgresSchemaReleaseBlob(ctx context.Context, commit, name string) (string, error) {
	entry, err := postgresSchemaReleaseGit(ctx, "ls-tree", "--full-tree", "--format=%(objectmode) %(objecttype) %(objectname)", commit, "--", ":(literal)"+name)
	fields := strings.Fields(entry)
	if err != nil || len(fields) != 3 || (fields[0] != "100644" && fields[0] != "100755") || fields[1] != "blob" || !validPostgresSchemaGitSHA(fields[2]) {
		return "", fmt.Errorf("missing regular schema manifest in release commit")
	}
	size, err := postgresSchemaReleaseGit(ctx, "cat-file", "-s", fields[2])
	length, parseErr := strconv.Atoi(strings.TrimSpace(size))
	if err != nil || parseErr != nil || length <= 0 || length > api.MaxPromotionPostgresSchemaManifestBytes {
		return "", fmt.Errorf("invalid schema manifest blob size")
	}
	return postgresSchemaReleaseGit(ctx, "cat-file", "blob", fields[2])
}

func postgresSchemaReleaseGit(ctx context.Context, args ...string) (string, error) {
	cmd := rehearsalGitCommand(ctx, ".", args...)
	cmd.Env = append(cmd.Env, "GIT_ALLOW_PROTOCOL=")
	var output bytes.Buffer
	cmd.Stdout = &testRehearsalLimitWriter{writer: &output, remaining: api.MaxPromotionPostgresSchemaManifestBytes}
	if err := cmd.Run(); err != nil {
		return "", err
	}
	return output.String(), nil
}

func (r postgresSchemaReleaseCheck) outcome(status, code, detail string) postgresSchemaReleaseCheck {
	r.Status, r.Code, r.Detail = status, code, detail
	return r
}

func (r postgresSchemaReleaseCheck) render() int {
	if jsonOutput {
		if err := writeJSON(r); err != nil {
			return printErr("Could not write schema release check", err)
		}
	} else {
		_, _ = fmt.Fprintf(osStdout, "PostgreSQL schema release check %s (%s)\n%s\n", r.Status, r.Code, r.Detail)
		if r.ReviewedManifestSHA256 != "" {
			_, _ = fmt.Fprintf(osStdout, "Reviewed manifest fingerprint %s\n", r.ReviewedManifestSHA256)
		}
		if r.ReleaseManifestSHA256 != "" {
			_, _ = fmt.Fprintf(osStdout, "Release manifest fingerprint %s\n", r.ReleaseManifestSHA256)
		}
	}
	switch r.Status {
	case "verified":
		return 0
	case "blocked":
		return 2
	default:
		return 1
	}
}
