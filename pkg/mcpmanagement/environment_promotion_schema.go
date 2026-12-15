package mcpmanagement

import (
	"context"
	"errors"
	"time"

	"github.com/google/uuid"
	"github.com/onebox-faas/faas/pkg/api"
)

const (
	codePromotionPostgresSchemaAccess = "postgres_schema_access_required"
)

func (m *management) canReadPromotionSchema() bool {
	return m.hasCapability(api.ScopeManagedPostgresRead) || m.hasCapability(api.ScopeAdmin)
}

func (m *management) requirePromotionSchemaRead() error {
	if !m.canReadPromotionSchema() {
		return invalid(codePromotionPostgresSchemaAccess, "PostgreSQL read access is required for a schema-gated promotion")
	}
	return nil
}

// A saved-plan check exposes identifiers and verdict codes, without native
// prose, promotion credentials, or the individual schema digests.
type environmentPlanSchemaObservation struct {
	CheckedAt      time.Time                               `json:"checked_at"`
	ManifestSHA256 string                                  `json:"manifest_sha256"`
	Status         string                                  `json:"status"`
	Code           string                                  `json:"code"`
	Databases      []api.ProjectPromotionPostgresSchemaRow `json:"databases"`
}

func projectEnvironmentPlanSchema(manifest *api.ProjectPromotionPostgresSchemaManifest, gate *api.ProjectPromotionPostgresSchemaGate, checkedAt time.Time) *environmentPlanSchemaObservation {
	if manifest == nil || gate == nil || checkedAt.IsZero() || gate.ManifestSHA256 != manifest.Fingerprint() {
		return nil
	}
	switch gate.Code {
	case "postgres_schema_matches_baselines", "postgres_schema_drift", "postgres_schema_inventory_mismatch",
		"postgres_schema_destination_mismatch", "postgres_schema_evidence_unavailable", "postgres_schema_inventory_unavailable",
		"postgres_schema_identity_unavailable", "postgres_schema_unavailable":
	default:
		return nil
	}
	if gate.Status != "match" && gate.Status != "drift" && gate.Status != "unknown" {
		return nil
	}
	report := &environmentPlanSchemaObservation{
		CheckedAt: checkedAt, ManifestSHA256: gate.ManifestSHA256, Status: gate.Status, Code: gate.Code,
		Databases: make([]api.ProjectPromotionPostgresSchemaRow, 0, len(gate.Databases)),
	}
	for _, row := range gate.Databases {
		id, err := uuid.Parse(row.DatabaseID)
		if err != nil || id == uuid.Nil || id.String() != row.DatabaseID {
			continue
		}
		switch row.Code {
		case "postgres_schema_matches_baseline", "postgres_schema_drift", "postgres_schema_baseline_missing",
			"postgres_schema_database_not_bound", "postgres_schema_binding_not_ready", "postgres_schema_catalog_unavailable",
			"postgres_schema_catalog_incomplete", "postgres_schema_unchecked":
			if row.Status == "match" || row.Status == "drift" || row.Status == "unknown" {
				report.Databases = append(report.Databases, row)
			}
		}
	}
	return report
}

func environmentPlanSchemaRefusal(plan *environmentPlan, err error) *environmentPlanSchemaObservation {
	var apiErr *api.APIError
	if !errors.As(err, &apiErr) || apiErr.Problem.Code != api.CodePromotionPostgresSchemaNeedsReview {
		return nil
	}
	observation := apiErr.Problem.PromotionSchemaCheck
	if observation == nil || !observation.Verdict.RequiresReview() {
		return nil
	}
	return projectEnvironmentPlanSchema(plan.schemaManifest, &observation.Verdict, observation.CheckedAt)
}

func (m *management) promotionSchemaReviewRecovery(id string) Recovery {
	m.mu.Lock()
	defer m.mu.Unlock()
	if plan := m.environmentPlans[id]; plan != nil && plan.schemaManifest != nil &&
		plan.result == nil && time.Now().Before(plan.ExpiresAt) && m.canReadPromotionSchema() &&
		(!plan.attempted || plan.schemaRefusal != nil) {
		return m.recoveryTool(Recovery{Action: "inspect"}, "gregale_check_environment_plan",
			map[string]any{"plan_id": plan.ID, "project": plan.Project, "environment": plan.Environment})
	}
	return m.recoveryTool(Recovery{Action: "replan"}, "gregale_plan_environment_promotion", nil)
}

func reviewedEnvironmentPromotionSchema(preview api.ProjectEnvironmentPromotionPreviewResponse, manifest *api.ProjectPromotionPostgresSchemaManifest) (*api.ProjectPromotionPostgresSchemaGate, error) {
	gate := preview.PostgresSchema
	if gate == nil || gate.ManifestSHA256 != manifest.Fingerprint() || gate.Code == "" {
		return nil, invalid("postgres_schema_admission_unavailable", "Gregale did not return a schema verdict bound to the reviewed manifest.")
	}
	if gate.RequiresReview() {
		switch gate.Code {
		case "postgres_schema_inventory_mismatch", "postgres_schema_destination_mismatch":
			return nil, invalid(api.CodePromotionPostgresSchemaNeedsReview, "The destination or its PostgreSQL database inventory changed. Review the destination bindings and approved baselines before creating a new plan.")
		default:
			return nil, invalid(api.CodePromotionPostgresSchemaNeedsReview, "The destination PostgreSQL schema drifted. Compare it with the approved baseline and create a new promotion plan.")
		}
	}
	if gate.Status == "unknown" {
		return nil, invalid(api.CodePromotionPostgresSchemaUnavailable, "The destination PostgreSQL schema check is temporarily unavailable.")
	}
	if !gate.Matches(*manifest) || (preview.CanPromote && preview.PromotionToken == "") {
		return nil, invalid("postgres_schema_admission_unavailable", "Gregale did not return complete schema evidence and a matching promotion preview.")
	}
	return gate, nil
}

func (m *management) previewSavedEnvironmentPromotion(ctx context.Context, p *environmentPlan) (api.ProjectEnvironmentPromotionPreviewResponse, error) {
	var opts api.ProjectEnvironmentPromotionPreviewOptions
	if p.schemaManifest != nil {
		if err := m.requirePromotionSchemaRead(); err != nil {
			return api.ProjectEnvironmentPromotionPreviewResponse{}, err
		}
		opts.PostgresSchemaBaselines = p.schemaManifest
	}
	if p.PostgresWriter != nil {
		if err := m.requirePromotionWriterRead(); err != nil {
			return api.ProjectEnvironmentPromotionPreviewResponse{}, err
		}
		opts.PostgresWriterEvidence = &p.PostgresWriter.Manifest
	}
	return m.client.GetProjectEnvironmentPromotionPreviewWithOptions(ctx, p.Project, p.Environment, p.FromEnvironment, opts)
}

func (p *environmentPlan) checkPromotionSchema(preview api.ProjectEnvironmentPromotionPreviewResponse) error {
	if p.schemaManifest == nil {
		return nil
	}
	_, err := reviewedEnvironmentPromotionSchema(preview, p.schemaManifest)
	if promotionCheckHasCode(err, "postgres_schema_admission_unavailable") {
		return invalid(api.CodePromotionPostgresSchemaNeedsReview, "Gregale could not verify that the preview enforces the approved schema baseline. Create a new promotion plan.")
	}
	return err
}

func promotionCheckHasCode(err error, code string) bool {
	var reason *inputError
	return errors.As(err, &reason) && reason.code == code
}

func (p *environmentPlan) checkPromotionPostgres(preview api.ProjectEnvironmentPromotionPreviewResponse) (string, error) {
	schemaErr := p.checkPromotionSchema(preview)
	if schemaErr != nil && !promotionCheckHasCode(schemaErr, api.CodePromotionPostgresSchemaUnavailable) {
		return "postgres_schema", schemaErr
	}
	if writerErr := p.checkPromotionWriter(preview); writerErr != nil &&
		(schemaErr == nil || !promotionCheckHasCode(writerErr, api.CodePromotionPostgresWriterUnavailable)) {
		return "postgres_writer", writerErr
	}
	if schemaErr != nil {
		return "postgres_schema", schemaErr
	}
	return "", nil
}

func validStoredEnvironmentPromotionSchema(p environmentPlan) bool {
	manifest, review := p.schemaManifest, p.PostgresSchema
	if manifest == nil || review == nil {
		return manifest == nil && review == nil
	}
	return p.Action == "environment_promotion" && p.token != "" &&
		manifest.Valid() && manifest.ProjectID == p.ProjectID && manifest.EnvironmentID == p.EnvironmentID &&
		review.Code != "" && !review.RequiresReview() && review.ManifestSHA256 == manifest.Fingerprint() && review.Matches(*manifest)
}
