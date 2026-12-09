package mcpmanagement

import (
	"context"

	"github.com/modelcontextprotocol/go-sdk/mcp"
	"github.com/onebox-faas/faas/pkg/api"
)

const postgresWriterEvidenceTool = "gregale_get_postgres_writer_evidence"

type postgresWriterEvidenceArgs struct {
	Project         string `json:"project" jsonschema:"Project slug containing the workload"`
	FromEnvironment string `json:"from_environment" jsonschema:"Named source environment serving the candidate release"`
	ToEnvironment   string `json:"to_environment" jsonschema:"Named destination environment serving the current release"`
	App             string `json:"app" jsonschema:"App slug of the workload in both environments"`
	PR              int64  `json:"pr" jsonschema:"Positive GitHub pull request number for the retained rehearsal"`
	Migration       string `json:"migration" jsonschema:"Repository-relative migrations/*.sql path covered by the rehearsal"`
}

type postgresWriterEvidenceResult struct {
	Project         string                                      `json:"project"`
	FromEnvironment string                                      `json:"from_environment"`
	ToEnvironment   string                                      `json:"to_environment"`
	Selection       api.ProjectPromotionPostgresWriterSelection `json:"selection"`
	Status          string                                      `json:"status"`
	Code            string                                      `json:"code"`
	NextStep        string                                      `json:"next_step"`
	Retryable       bool                                        `json:"retryable"`
	Source          *api.ProjectPromotionPostgresWriterRelease  `json:"source,omitempty"`
	Destination     *api.ProjectPromotionPostgresWriterRelease  `json:"destination,omitempty"`
	RehearsalBase   string                                      `json:"rehearsal_base_sha,omitempty"`
	RehearsalHead   string                                      `json:"rehearsal_head_sha,omitempty"`
	Manifest        *api.ProjectPromotionPostgresWriterEvidence `json:"manifest,omitempty"`
}

func registerPostgresWriterEvidence(s *mcp.Server, m *management) {
	if m.hasCapability(api.ScopeManagedPostgresRead) {
		register(s, m, postgresWriterEvidenceTool, "Check retained PostgreSQL staged writer compatibility for one workload, GitHub pull request, and migration on the releases currently serving two project environments. Returns the reason and next step, both live releases when available, and a reviewable CI manifest only for a verified pass. Requires PostgreSQL read access and consent for the workload in both environments. Read-only.", m.getPostgresWriterEvidence)
	}
}

type postgresWriterEnvironmentPair struct {
	projectID, appID, fromID, toID string
}

func (m *management) postgresWriterEnvironmentAccess(ctx context.Context, args postgresWriterEvidenceArgs) (postgresWriterEnvironmentPair, error) {
	sourceApp, from, err := m.appEnvironment(ctx, args.App, args.Project, args.FromEnvironment, false)
	if err != nil {
		return postgresWriterEnvironmentPair{}, err
	}
	targetApp, to, err := m.appEnvironment(ctx, args.App, args.Project, args.ToEnvironment, false)
	if err != nil {
		return postgresWriterEnvironmentPair{}, err
	}
	if from.ID == to.ID || from.ProjectID != to.ProjectID || sourceApp.ID != targetApp.ID ||
		sourceApp.ProjectID != from.ProjectID || targetApp.ProjectID != to.ProjectID {
		return postgresWriterEnvironmentPair{}, invalid("environment_access_denied", "source and destination must refer to the same project and workload")
	}
	return postgresWriterEnvironmentPair{projectID: from.ProjectID, appID: sourceApp.ID, fromID: from.ID, toID: to.ID}, nil
}

func (m *management) getPostgresWriterEvidence(ctx context.Context, args postgresWriterEvidenceArgs) (any, error) {
	selection := api.ProjectPromotionPostgresWriterSelection{App: args.App, PR: args.PR, Migration: args.Migration}
	if !api.ValidProjectSlug(args.Project) || !api.ValidProjectEnvironmentSlug(args.FromEnvironment) ||
		!api.ValidProjectEnvironmentSlug(args.ToEnvironment) || args.FromEnvironment == args.ToEnvironment || !selection.Valid() {
		return nil, invalid("invalid_argument", "select a project, two different named environments, an app, a positive PR number, and a repository-relative migrations/*.sql file")
	}
	pair, err := m.postgresWriterEnvironmentAccess(ctx, args)
	if err != nil {
		return nil, err
	}
	preview, err := m.client.GetProjectEnvironmentPromotionPreviewWithOptions(ctx, args.Project, args.ToEnvironment, args.FromEnvironment,
		api.ProjectEnvironmentPromotionPreviewOptions{PostgresWriterSelection: &selection})
	if err != nil {
		return nil, err
	}
	if preview.ProjectSlug != args.Project || preview.FromEnvironment != args.FromEnvironment || preview.ToEnvironment != args.ToEnvironment {
		return nil, invalid("invalid_response", "writer preview did not match the selected project and environments")
	}

	result := postgresWriterEvidenceResult{
		Project: args.Project, FromEnvironment: args.FromEnvironment, ToEnvironment: args.ToEnvironment, Selection: selection,
		Status: "insufficient_evidence", Code: "postgres_writer_selection_unavailable",
		NextStep: "Use a server that resolves writer evidence for the selected workload and both current releases.",
	}
	if gate := preview.PostgresWriter; gate != nil {
		if !postgresWriterGateMatchesSelection(preview, selection) {
			return nil, invalid("invalid_response", "writer verdict did not match the selected workload, rehearsal, and releases")
		}
		result.Status, result.Code, result.NextStep, result.Retryable = gate.Status, gate.Code, gate.NextStep, gate.Retryable()
		result.Source, result.Destination = gate.Source, gate.Destination
		if api.ValidPromotionWriterCommit(gate.RehearsalBaseSHA) && api.ValidPromotionWriterCommit(gate.RehearsalHeadSHA) {
			result.RehearsalBase, result.RehearsalHead = gate.RehearsalBaseSHA, gate.RehearsalHeadSHA
		}
		if gate.Status == "passed" {
			evidence := gate.Evidence
			if !gate.Matches(evidence) {
				return nil, invalid("invalid_response", "passing writer verdict lacks complete evidence for the selected releases")
			}
			if err := m.checkWriterManifestOutput(evidence); err != nil {
				return nil, err
			}
			result.Manifest = &evidence
		}
	}
	return &guardedRead{value: result, check: func(ctx context.Context) error {
		current, err := m.postgresWriterEnvironmentAccess(ctx, args)
		if err != nil {
			return err
		}
		if current != pair {
			return invalid("environment_access_denied", "project, workload, or environment identity changed during writer evidence inspection")
		}
		return nil
	}}, nil
}

func postgresWriterGateMatchesSelection(preview api.ProjectEnvironmentPromotionPreviewResponse, selection api.ProjectPromotionPostgresWriterSelection) bool {
	gate := preview.PostgresWriter
	if gate == nil || gate.Evidence.SchemaVersion != 1 || gate.Evidence.Selection() != selection ||
		gate.Status == "" || gate.Code == "" || gate.NextStep == "" {
		return false
	}
	var change api.ProjectEnvironmentPromotionChange
	for _, item := range preview.Changes {
		if item.WorkloadSlug == selection.App {
			change = item
			break
		}
	}
	return postgresWriterReleaseMatches(gate.Source, change.SourceDeploymentID, preview.FromReleaseSet) &&
		postgresWriterReleaseMatches(gate.Destination, change.TargetDeploymentID, preview.ToReleaseSet)
}

func (m *management) checkWriterManifestOutput(evidence api.ProjectPromotionPostgresWriterEvidence) error {
	for _, field := range []string{evidence.App, evidence.Migration, evidence.BaseSHA, evidence.HeadSHA} {
		if m.clean(field) != field {
			return invalid("invalid_response", "writer manifest cannot be returned with its original selectors")
		}
	}
	return nil
}

func postgresWriterReleaseMatches(release *api.ProjectPromotionPostgresWriterRelease, deploymentID string, set *api.ProjectReleaseSetResponse) bool {
	if release == nil {
		return true
	}
	var setID string
	if set != nil {
		setID = set.ID
	}
	return release.DeploymentID != "" && release.DeploymentID == deploymentID && release.ReleaseSetID == setID &&
		(release.CommitSHA == "" || api.ValidPromotionWriterCommit(release.CommitSHA))
}
