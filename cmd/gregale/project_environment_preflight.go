package main

import (
	"context"
	"flag"
	"fmt"
	"net/http"
	"strings"
	"time"

	"github.com/onebox-faas/faas/pkg/api"
)

type projectEnvironmentPreflightClient interface {
	projectEnvironmentQualificationClient
	GetProjectEnvironmentPromotionPreviewWithOptions(context.Context, string, string, string, api.ProjectEnvironmentPromotionPreviewOptions) (api.ProjectEnvironmentPromotionPreviewResponse, error)
}

type projectEnvironmentPreflightQualification struct {
	ID           string    `json:"id"`
	Status       string    `json:"status"`
	ReleaseSetID string    `json:"release_set_id"`
	ExpiresAt    time.Time `json:"expires_at"`
}

type projectEnvironmentPreflightPreview struct {
	CanPromote                   bool                                         `json:"can_promote"`
	QualificationRequired        bool                                         `json:"qualification_required"`
	ApprovalRequired             bool                                         `json:"approval_required"`
	SyncConfig                   bool                                         `json:"sync_config,omitempty"`
	PostgresSchema               *api.ProjectPromotionPostgresSchemaGate      `json:"postgres_schema,omitempty"`
	PostgresSchemaManifestSHA256 string                                       `json:"postgres_schema_manifest_sha256,omitempty"`
	PostgresWriter               *api.ProjectPromotionPostgresWriterGate      `json:"postgres_writer,omitempty"`
	PostgresWriterPreflight      *api.ProjectPromotionPostgresWriterPreflight `json:"postgres_writer_preflight,omitempty"`
}

// projectEnvironmentPreflightResponse deliberately exposes only the summary
// needed by CI. In particular, it omits qualification fingerprints and the
// promotion token returned by the underlying API preview.
type projectEnvironmentPreflightResponse struct {
	ProjectSlug      string                                   `json:"project_slug"`
	FromEnvironment  string                                   `json:"from_environment"`
	ToEnvironment    string                                   `json:"to_environment"`
	Status           string                                   `json:"status"`
	Qualification    projectEnvironmentPreflightQualification `json:"qualification"`
	PromotionPreview projectEnvironmentPreflightPreview       `json:"promotion_preview"`
	BlockingReasons  []string                                 `json:"blocking_reasons,omitempty"`
}

func cmdProjectsEnvironmentPreflight(args []string) int {
	flags, positional := splitArgsForFlags(args, "sync-config", "postgres-writer-verdict-only")
	fs := newFlagSet("projects-environments-preflight", flag.ContinueOnError)
	from := fs.String("from", "", "source environment to qualify and promote")
	to := fs.String("to", "", "target environment to check")
	profile := fs.String("profile", "", "YAML probe profile for every workload in the active source release set")
	syncConfig := fs.Bool("sync-config", false, "include non-secret source config in the promotion preview")
	schemaBaselinesArg := fs.String("postgres-schema-baselines", "", "reviewed destination PostgreSQL schema manifest")
	writerEvidenceArg := fs.String("postgres-writer-evidence", "", "manifest selecting retained PostgreSQL writer evidence")
	writerVerdictOnly := fs.Bool("postgres-writer-verdict-only", false, "request only the writer verdict using the source qualification")
	if err := fs.Parse(flags); err != nil || len(positional) != 1 || !api.ValidProjectSlug(positional[0]) ||
		!api.ValidProjectEnvironmentSlug(strings.TrimSpace(*from)) || !api.ValidProjectEnvironmentSlug(strings.TrimSpace(*to)) ||
		strings.TrimSpace(*from) == strings.TrimSpace(*to) || strings.TrimSpace(*profile) == "" {
		PrintUsage(osStderr, "usage: gregale environment check <project-slug> --from <environment> --to <environment> --profile <FILE> [--sync-config]", "projects environments")
		return 1
	}
	opts := api.ProjectEnvironmentPromotionPreviewOptions{SyncConfig: *syncConfig}
	if flagWasSet(fs, "postgres-schema-baselines") {
		var err error
		opts.PostgresSchemaBaselines, err = readPromotionPostgresSchemaManifest(*schemaBaselinesArg)
		if err != nil {
			return printErr("Invalid --postgres-schema-baselines", err)
		}
	}
	if flagWasSet(fs, "postgres-writer-evidence") {
		var err error
		opts.PostgresWriterEvidence, err = readPromotionPostgresWriterManifest(*writerEvidenceArg)
		if err != nil {
			return printErr("Invalid --postgres-writer-evidence", err)
		}
	}
	if *writerVerdictOnly && opts.PostgresWriterEvidence == nil {
		return printErr("Invalid writer preflight options", api.ErrValidation("--postgres-writer-verdict-only requires --postgres-writer-evidence"))
	}
	client, err := authedClient()
	if err != nil {
		return printErr("Not logged in", err)
	}
	result, err := runProjectEnvironmentPreflight(context.Background(), client, positional[0], strings.TrimSpace(*from), strings.TrimSpace(*to), strings.TrimSpace(*profile), opts, *writerVerdictOnly, nil)
	if err != nil {
		return printErr("Environment promotion preflight failed", err)
	}
	if jsonOutput {
		if code := jsonOut(writeJSON(result)); code != 0 {
			return code
		}
		return projectEnvironmentPreflightExitCode(result)
	}
	state := strings.ToUpper(result.Status)
	_, _ = fmt.Fprintf(osStdout, "Promotion preflight %s %s -> %s: %s\n",
		result.ProjectSlug, result.FromEnvironment, result.ToEnvironment, state)
	_, _ = fmt.Fprintf(osStdout, "Qualification %s: %s (release set %s; expires %s)\n",
		result.Qualification.ID, result.Qualification.Status, result.Qualification.ReleaseSetID,
		result.Qualification.ExpiresAt.UTC().Format(time.RFC3339))
	previewStatus := "blocked"
	if result.PromotionPreview.CanPromote {
		previewStatus = "promotable"
	}
	_, _ = fmt.Fprintf(osStdout, "Promotion preview: %s", previewStatus)
	if result.PromotionPreview.SyncConfig {
		_, _ = fmt.Fprint(osStdout, "; non-secret config sync included")
	}
	if result.PromotionPreview.ApprovalRequired {
		_, _ = fmt.Fprint(osStdout, "; approval required")
	}
	_, _ = fmt.Fprintln(osStdout)
	for _, reason := range result.BlockingReasons {
		_, _ = fmt.Fprintf(osStdout, "  - %s\n", reason)
	}
	renderPromotionPostgresSchema(result.PromotionPreview.PostgresSchema)
	renderPromotionPostgresWriter(result.PromotionPreview.PostgresWriter)
	if verdict := result.PromotionPreview.PostgresWriterPreflight; verdict != nil {
		_, _ = fmt.Fprintf(osStdout, "PostgreSQL staged writer check: %s (%s)\n", verdict.Status, verdict.Code)
		if verdict.Destination != nil && verdict.Destination.CommitSHA != "" {
			_, _ = fmt.Fprintf(osStdout, "  Running destination commit %s · reviewed rehearsal base %s\n",
				verdict.Destination.CommitSHA, verdict.ReviewedBaseSHA)
		}
		_, _ = fmt.Fprintln(osStdout, "  "+verdict.NextStep)
	}
	return projectEnvironmentPreflightExitCode(result)
}

func projectEnvironmentPreflightExitCode(result projectEnvironmentPreflightResponse) int {
	if result.Status != "ready" {
		return 1
	}
	return 0
}

func runProjectEnvironmentPreflight(ctx context.Context, client projectEnvironmentPreflightClient, projectSlug, fromEnvironment, toEnvironment, profilePath string, opts api.ProjectEnvironmentPromotionPreviewOptions, writerVerdictOnly bool, probeClient *http.Client) (projectEnvironmentPreflightResponse, error) {
	qualificationProfile, err := readProjectEnvironmentQualificationProfile(profilePath)
	if err != nil {
		return projectEnvironmentPreflightResponse{}, err
	}
	qualification, err := qualifyProjectEnvironmentWithProfileAndHTTPClient(ctx, client, projectSlug, fromEnvironment, qualificationProfile, probeClient)
	if err != nil {
		return projectEnvironmentPreflightResponse{}, err
	}
	if writerVerdictOnly {
		if opts.PostgresWriterEvidence == nil || !api.ValidPromotionWriterQualificationID(qualification.ID) {
			return projectEnvironmentPreflightResponse{}, fmt.Errorf("writer verdict requires a reviewed manifest and a valid source qualification ID")
		}
		opts.PostgresWriterQualificationID = qualification.ID
	}
	preview, err := client.GetProjectEnvironmentPromotionPreviewWithOptions(ctx, projectSlug, toEnvironment, fromEnvironment, opts)
	if err != nil {
		return projectEnvironmentPreflightResponse{}, fmt.Errorf("qualification %s was recorded, but promotion preview failed: %w", qualification.ID, err)
	}
	schemaFingerprint := checkPreflightPostgresSchema(&preview, opts.PostgresSchemaBaselines)
	if writerVerdictOnly {
		applyRequestedPromotionWriterPreflight(&preview, *opts.PostgresWriterEvidence, qualification)
	} else if applyRequestedPromotionWriterGate(&preview, opts.PostgresWriterEvidence) && opts.PostgresWriterEvidence != nil &&
		preview.PostgresWriter.Source.ReleaseSetID != qualification.ReleaseSetID {
		gate := *preview.PostgresWriter
		gate.Status, gate.Code = "stale", "postgres_writer_source_release_changed"
		gate.NextStep = "The source release changed during preflight. Qualify the current release and repeat the writer check."
		preview.PostgresWriter = &gate
		applyRequestedPromotionWriterGate(&preview, opts.PostgresWriterEvidence)
	}

	result := projectEnvironmentPreflightResponse{
		ProjectSlug: projectSlug, FromEnvironment: fromEnvironment, ToEnvironment: toEnvironment,
		Status: "ready",
		Qualification: projectEnvironmentPreflightQualification{
			ID: qualification.ID, Status: qualification.Status, ReleaseSetID: qualification.ReleaseSetID, ExpiresAt: qualification.ExpiresAt,
		},
		PromotionPreview: projectEnvironmentPreflightPreview{
			CanPromote: preview.CanPromote, QualificationRequired: preview.QualificationRequired,
			ApprovalRequired: preview.ApprovalRequired, SyncConfig: preview.SyncConfig,
			PostgresSchema: preview.PostgresSchema, PostgresSchemaManifestSHA256: schemaFingerprint,
			PostgresWriter:          preview.PostgresWriter,
			PostgresWriterPreflight: preview.PostgresWriterPreflight,
		},
		BlockingReasons: append([]string(nil), preview.BlockingReasons...),
	}
	if qualification.Status != "passed" {
		result.BlockingReasons = appendUniqueReason(result.BlockingReasons, "source release qualification did not pass")
	}
	qualificationResolved := !preview.QualificationRequired || (preview.Qualification != nil &&
		preview.Qualification.ID == qualification.ID && preview.Qualification.Status == "passed")
	if !qualificationResolved {
		result.BlockingReasons = appendUniqueReason(result.BlockingReasons, "promotion preview did not resolve this passing qualification")
	}
	if !preview.CanPromote || qualification.Status != "passed" || !qualificationResolved {
		result.Status = "blocked"
	}
	return result, nil
}

func checkPreflightPostgresSchema(preview *api.ProjectEnvironmentPromotionPreviewResponse, manifest *api.ProjectPromotionPostgresSchemaManifest) string {
	if manifest == nil {
		return ""
	}
	fingerprint := manifest.Fingerprint()
	if gate := preview.PostgresSchema; gate != nil && gate.ManifestSHA256 != fingerprint {
		preview.PostgresSchema = nil
		if gate.ManifestSHA256 != "" {
			preview.PostgresSchema = &api.ProjectPromotionPostgresSchemaGate{
				Status: "unknown", Code: "postgres_schema_manifest_mismatch",
				NextStep:  "Verify that the deployment job uses the reviewed PostgreSQL schema manifest, then rerun preflight.",
				Databases: []api.ProjectPromotionPostgresSchemaRow{},
			}
		}
	}
	applyRequestedPromotionSchemaGate(preview, manifest)
	return fingerprint
}

func appendUniqueReason(reasons []string, reason string) []string {
	for _, existing := range reasons {
		if existing == reason {
			return reasons
		}
	}
	return append(reasons, reason)
}
