package main

import (
	"context"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"strings"

	"github.com/onebox-faas/faas/pkg/api"
)

type projectEnvironmentWriterEvidenceResult struct {
	ProjectSlug     string                                      `json:"project_slug"`
	FromEnvironment string                                      `json:"from_environment"`
	ToEnvironment   string                                      `json:"to_environment"`
	PostgresWriter  api.ProjectPromotionPostgresWriterGate      `json:"postgres_writer"`
	Manifest        *api.ProjectPromotionPostgresWriterEvidence `json:"manifest,omitempty"`
	Path            string                                      `json:"path,omitempty"`
}

func cmdProjectsEnvironmentWriterEvidence(args []string) int {
	fs := newFlagSet("environment writer evidence", flag.ContinueOnError)
	from := fs.String("from", "", "source environment")
	to := fs.String("to", "", "destination environment")
	app := fs.String("app", "", "workload app slug")
	pr := fs.Int64("pr", 0, "tracked GitHub pull request number")
	migration := fs.String("migration", "", "repository-relative migration file")
	out := fs.String("out", "", "new file for the writer evidence manifest")
	check := fs.Bool("check", false, "check the verdict without saving a file")
	if err := parseInterspersed(fs, args); err != nil {
		return 1
	}
	selection := api.ProjectPromotionPostgresWriterSelection{App: *app, PR: *pr, Migration: *migration}
	if fs.NArg() != 1 || !api.ValidProjectSlug(fs.Arg(0)) || !api.ValidProjectEnvironmentSlug(*from) ||
		!api.ValidProjectEnvironmentSlug(*to) || *from == *to || !selection.Valid() ||
		(*check && flagWasSet(fs, "out")) || (!*check && strings.TrimSpace(*out) == "") {
		PrintUsage(osStderr, "usage: gregale environment writer evidence <project> --from ENV --to ENV --app APP --pr NUMBER --migration PATH (--check | --out FILE)", "projects environments")
		return 1
	}
	project := fs.Arg(0)
	client, err := authedClient()
	if err != nil {
		return printErr("Not logged in", err)
	}
	preview, err := client.GetProjectEnvironmentPromotionPreviewWithOptions(context.Background(), project, *to, *from,
		api.ProjectEnvironmentPromotionPreviewOptions{PostgresWriterSelection: &selection})
	if err != nil {
		return printErr("Could not resolve PostgreSQL writer evidence", err)
	}
	gate := resolvedPostgresWriterGate(preview, project, *from, *to, selection)
	result := projectEnvironmentWriterEvidenceResult{
		ProjectSlug: project, FromEnvironment: *from, ToEnvironment: *to, PostgresWriter: gate,
	}
	if gate.Status == "passed" {
		encoded, err := json.MarshalIndent(gate.Evidence, "", "  ")
		if err != nil {
			return printErr("Could not encode PostgreSQL writer evidence", err)
		}
		if len(encoded)+1 > api.MaxPromotionPostgresWriterEvidenceBytes {
			return printErr("Could not write PostgreSQL writer evidence", errors.New("the manifest exceeds the promotion evidence size limit"))
		}
		if !*check {
			if err := writeNewPrivateJSONFile(*out, gate.Evidence); err != nil {
				return printErr("Could not write PostgreSQL writer evidence", err)
			}
			result.Path = *out
		}
		result.Manifest = &gate.Evidence
	}
	if jsonOutput {
		if code := jsonOut(writeJSON(result)); code != 0 {
			return code
		}
	} else {
		renderPromotionPostgresWriter(&gate)
		if result.Manifest == nil {
			_, _ = fmt.Fprintln(osStdout, gate.NextStep)
		} else if result.Path != "" {
			_, _ = fmt.Fprintf(osStdout, "Saved PostgreSQL writer evidence to %q\n", result.Path)
		}
	}
	if result.Manifest == nil {
		return 1
	}
	return 0
}

func resolvedPostgresWriterGate(preview api.ProjectEnvironmentPromotionPreviewResponse, project, from, to string, selection api.ProjectPromotionPostgresWriterSelection) api.ProjectPromotionPostgresWriterGate {
	gate := preview.PostgresWriter
	if preview.ProjectSlug != project || preview.FromEnvironment != from || preview.ToEnvironment != to ||
		gate == nil || gate.Evidence.SchemaVersion != 1 || gate.Evidence.Selection() != selection ||
		gate.Status == "" || gate.Code == "" || gate.NextStep == "" ||
		gate.Status == "passed" && (!gate.Matches(gate.Evidence) || !writerGateMatchesPreview(&preview, gate)) {
		return api.ProjectPromotionPostgresWriterGate{
			Evidence: api.ProjectPromotionPostgresWriterEvidence{
				SchemaVersion: 1, App: selection.App, PR: selection.PR, Migration: selection.Migration,
			},
			Status: "insufficient_evidence", Code: "postgres_writer_selection_unavailable",
			NextStep: "Use a server that resolves writer evidence for the selected workload and both current releases.",
		}
	}
	return *gate
}
