// Package postgresrehearsal reads the result of a disposable upgrade rehearsal.
package postgresrehearsal

import (
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"regexp"
	"strings"
)

const MaxReportBytes = 512 << 10

var (
	githubRun = regexp.MustCompile(`^[1-9][0-9]{0,19}\.[1-9][0-9]{0,9}$`)
	localRun  = regexp.MustCompile(`^[0-9a-f]{32}$`)
	commitSHA = regexp.MustCompile(`^[0-9a-f]{40}$`)
)

// GitHubArtifact identifies the artifact for one GitHub Actions attempt.
func GitHubArtifact(runID string) (string, string, bool) {
	run, attempt, _ := strings.Cut(runID, ".")
	return run, "postgres-rehearsal-" + run + "-" + attempt, githubRun.MatchString(runID)
}

type Report struct {
	SchemaVersion  int            `json:"schema_version"`
	RunID          string         `json:"run_id"`
	BaseSHA        string         `json:"base_sha"`
	HeadSHA        string         `json:"head_sha"`
	Status         string         `json:"status"`
	FailedStep     string         `json:"failed_step,omitempty"`
	FailedLog      string         `json:"failed_log,omitempty"`
	ErrorType      string         `json:"error_type,omitempty"`
	RuntimeChecks  RuntimeChecks  `json:"runtime_checks"`
	BaseMigrations []string       `json:"base_migrations,omitempty"`
	HeadMigrations []string       `json:"head_migrations,omitempty"`
	SchemaDiff     []SchemaChange `json:"schema_diff"`
}

type RuntimeChecks struct {
	Base      *Check `json:"base,omitempty"`
	Candidate *Check `json:"candidate,omitempty"`
}

type Check struct {
	Status    string `json:"status"`
	Log       string `json:"log"`
	ErrorType string `json:"error_type,omitempty"`
}

type SchemaChange struct {
	Kind   string `json:"kind"`
	Table  string `json:"table"`
	Name   string `json:"name"`
	Change string `json:"change"`
}

// Read verifies a completed result against the requested attempt and, when
// supplied, the commits the caller expects to release. It reads report
// metadata only. The original artifact keeps the SQL definitions and logs.
func Read(reader io.Reader, runID, baseSHA, headSHA string) (Report, error) {
	if !githubRun.MatchString(runID) && !localRun.MatchString(runID) {
		return Report{}, errors.New("run ID must be a GitHub run and attempt (RUN.ATTEMPT) or a local rehearsal ID")
	}
	if (baseSHA != "" || headSHA != "") && (!commitSHA.MatchString(baseSHA) || !commitSHA.MatchString(headSHA)) {
		return Report{}, errors.New("supply both expected commits as full Git SHAs")
	}
	data, err := io.ReadAll(io.LimitReader(reader, MaxReportBytes+1))
	if err != nil {
		return Report{}, fmt.Errorf("read rehearsal report: %w", err)
	}
	if len(data) > MaxReportBytes {
		return Report{}, errors.New("rehearsal report exceeds 512 KiB")
	}
	var report Report
	if json.Unmarshal(data, &report) != nil || (report.SchemaVersion != 1 && report.SchemaVersion != 2) ||
		!commitSHA.MatchString(report.BaseSHA) || !commitSHA.MatchString(report.HeadSHA) || !report.validResult() {
		return Report{}, errors.New("invalid PostgreSQL rehearsal report")
	}
	if report.RunID != runID || baseSHA != "" && (baseSHA != report.BaseSHA || headSHA != report.HeadSHA) {
		return Report{}, errors.New("rehearsal report does not match the requested run and commits")
	}
	return report, nil
}

func (r Report) validResult() bool {
	base, candidate := r.RuntimeChecks.Base, r.RuntimeChecks.Candidate
	if !base.valid("base-smoke.log") || !candidate.valid("candidate-smoke.log") {
		return false
	}
	switch r.Status {
	case "passed":
		return r.FailedStep == "" && r.FailedLog == "" &&
			(r.SchemaVersion == 1 || base != nil && base.Status == "passed" && candidate != nil && candidate.Status == "passed")
	case "failed":
		switch r.FailedStep {
		case "checkouts", "database_setup", "seed", "base_schema", "candidate_schema", "database_cleanup":
			return r.FailedLog == ""
		case "base_release":
			return r.FailedLog == "" || r.FailedLog == "base.log"
		case "candidate_release":
			return r.FailedLog == "" || r.FailedLog == "candidate.log"
		case "app_smoke_query":
			return r.SchemaVersion == 1 && (r.FailedLog == "" || r.FailedLog == "smoke.log")
		case "base_smoke":
			return base != nil && base.Status == "failed" && r.FailedLog == base.Log
		case "candidate_smoke":
			return candidate != nil && candidate.Status == "failed" && r.FailedLog == candidate.Log
		}
	}
	return false
}

func (c *Check) valid(log string) bool {
	return c == nil || (c.Log == log && (c.Status == "passed" || c.Status == "failed"))
}
