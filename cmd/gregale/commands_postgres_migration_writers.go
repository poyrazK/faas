package main

import (
	"context"
	"path"
	"slices"
	"strconv"
	"strings"

	"github.com/onebox-faas/faas/pkg/postgresrehearsal"
)

type stagedWriterCaseReport struct {
	postgresrehearsal.StagedWriterResult
	VerifyArgs []string `json:"verify_args"`
}

type stagedWriterCompatibilityReport struct {
	Status     string                   `json:"status"`
	Code       string                   `json:"code"`
	Path       string                   `json:"path"`
	NextAction string                   `json:"next_action,omitempty"`
	Cases      []stagedWriterCaseReport `json:"cases,omitempty"`
}

func loadStagedWriterCases(ctx context.Context, report postgresMigrationSuggestionReport, options postgresMigrationSuggestionOptions) ([]postgresrehearsal.StagedWriterCase, *stagedWriterCompatibilityReport) {
	file := postgresrehearsal.StagedWriterFixturePath(report.Path)
	result := &stagedWriterCompatibilityReport{
		Status: "blocked", Code: "writer_case_config_unavailable",
		Path:       path.Join(report.Root, file),
		NextAction: "Commit a regular writer case file within 16 KiB at this path, then rerun verification.",
	}
	repo, err := gitRootFromCwd("")
	if err != nil {
		return nil, result
	}
	entry, err := rehearsalGitOutput(ctx, repo, "ls-tree", "--full-tree", "--format=%(objectmode) %(objectname)",
		report.HeadSHA, "--", ":(literal)"+result.Path)
	if err != nil {
		return nil, result
	}
	if entry == "" {
		if options.writerCase != "" {
			result.Code = "writer_case_not_found"
			result.NextAction = "Commit a fixture containing the selected writer case at this path."
		} else {
			result.Status, result.Code = "not_configured", "writer_cases_not_configured"
			result.NextAction = "Commit a writer case file at this path to verify writes and legacy reads after backfill."
		}
		return nil, result
	}
	fields := strings.Fields(entry)
	if len(fields) != 2 || (fields[0] != "100644" && fields[0] != "100755") {
		return nil, result
	}
	size, err := rehearsalGitOutput(ctx, repo, "cat-file", "-s", fields[1])
	length, lengthErr := strconv.Atoi(strings.TrimSpace(size))
	if err != nil || lengthErr != nil || length > postgresrehearsal.MaxStagedWriterConfigBytes {
		return nil, result
	}
	data, err := rehearsalGitOutput(ctx, repo, "cat-file", "blob", fields[1])
	if err != nil {
		return nil, result
	}
	cases, err := postgresrehearsal.ParseStagedWriterCases([]byte(data), report.StagedPlan.ColumnWidening)
	if err != nil {
		result.Code = "invalid_writer_case_config"
		result.NextAction = "Commit up to eight uniquely named cases with an INSERT or UPDATE on the staged table and a SELECT returning one boolean."
		return nil, result
	}
	if options.writerCase != "" {
		selected := slices.IndexFunc(cases, func(item postgresrehearsal.StagedWriterCase) bool { return item.Name == options.writerCase })
		if selected < 0 {
			result.Code = "writer_case_not_found"
			result.NextAction = "Choose a writer case from the committed fixture for this migration."
			return nil, result
		}
		cases = cases[selected : selected+1]
	}
	result.Status, result.Code = "not_run", "writer_backfill_required"
	result.NextAction = "Resolve the expansion, backfill, or smoke-check failure and rerun verification."
	result.Cases = make([]stagedWriterCaseReport, 0, len(cases))
	for _, item := range cases {
		args := []string{"postgres", "migration", "suggest", "--root", report.Root, "--base-ref", report.BaseSHA,
			"--head-ref", report.HeadSHA, "--file", report.Path, "--verify", "--major", strconv.Itoa(options.major), "--writer-case", item.Name, "--json"}
		if options.workload != "" {
			args = append(args, "--workload", options.workload)
		}
		result.Cases = append(result.Cases, stagedWriterCaseReport{
			StagedWriterResult: postgresrehearsal.StagedWriterResult{Name: item.Name, Status: "not_run", Code: "writer_backfill_required"},
			VerifyArgs:         args,
		})
	}
	return cases, result
}

func (r *stagedWriterCompatibilityReport) run(ctx context.Context, runtime postgresrehearsal.SQLSession, staged postgresrehearsal.StagedColumnChange,
	paritySQL string, cases []postgresrehearsal.StagedWriterCase,
) {
	status, results := postgresrehearsal.RunStagedWriterCases(ctx, runtime, staged, paritySQL, cases)
	r.Status, r.Code, r.NextAction = status, "writer_cases_"+status, ""
	for i, item := range results {
		r.Cases[i].StagedWriterResult = item.PostgresMigrationWriterCaseResult
	}
	switch status {
	case "failed":
		r.NextAction = "Check the failing writer case and rerun it against the pinned commits."
	case "incomplete":
		r.NextAction = "Check the disposable database connection and rerun verification to finish the writer cases."
	}
}
