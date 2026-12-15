package apidserver

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"slices"
	"strings"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/apid/postgresaccess"
	"github.com/onebox-faas/faas/pkg/apid/projectaccess"
	"github.com/onebox-faas/faas/pkg/apid/promotion"
	"github.com/onebox-faas/faas/pkg/managedpostgres"
	"github.com/onebox-faas/faas/pkg/platformflags"
	"github.com/onebox-faas/faas/pkg/state"
)

func readPromotionPostgresSchemaBaselines(r *http.Request) (*api.ProjectPromotionPostgresSchemaManifest, error) {
	values, provided := r.URL.Query()["postgres_schema_baselines"]
	if !provided {
		return nil, nil
	}
	invalid := errors.New("invalid PostgreSQL schema manifest")
	if len(values) != 1 || len(values[0]) > api.MaxPromotionPostgresSchemaManifestBytes {
		return nil, invalid
	}
	decoder := json.NewDecoder(strings.NewReader(values[0]))
	decoder.DisallowUnknownFields()
	var manifest api.ProjectPromotionPostgresSchemaManifest
	var trailing any
	if decoder.Decode(&manifest) != nil || decoder.Decode(&trailing) != io.EOF || !manifest.Valid() {
		return nil, invalid
	}
	return &manifest, nil
}

func (s *server) attachPromotionPostgresSchema(r *http.Request, acct state.Account, plan *projectEnvironmentPromotionPlan, manifest api.ProjectPromotionPostgresSchemaManifest) {
	gate := s.observePromotionPostgresSchema(r, acct, plan, manifest).Verdict
	if gate.Code == "postgres_schema_inventory_mismatch" && !s.canReadPromotionPostgres(r) {
		gate.Databases = slices.DeleteFunc(gate.Databases, func(row api.ProjectPromotionPostgresSchemaRow) bool {
			return !slices.ContainsFunc(manifest.Databases, func(baseline api.ProjectPromotionPostgresSchemaBaseline) bool {
				return baseline.DatabaseID == row.DatabaseID
			})
		})
	}
	plan.Preview.PostgresSchema = &gate
	if gate.Matches(manifest) {
		if problem := bindPromotionPostgresSchema(plan, &manifest); problem == nil {
			return
		}
		gate = promotion.UnknownPostgresSchema("postgres_schema_identity_unavailable", "Refresh the schema preview before requesting approval.")
		gate.ManifestSHA256 = manifest.Fingerprint()
		plan.Preview.PostgresSchema = &gate
	}
	plan.Preview.CanPromote = false
	plan.Preview.PromotionToken = ""
	plan.Preview.BlockingReasons = append(plan.Preview.BlockingReasons, gate.NextStep)
}

func bindPromotionPostgresSchema(plan *projectEnvironmentPromotionPlan, manifest *api.ProjectPromotionPostgresSchemaManifest) *api.Problem {
	if manifest == nil {
		return nil
	}
	if !manifest.Valid() || plan.ProjectID != manifest.ProjectID || plan.TargetEnvironment.ID != manifest.EnvironmentID {
		return promotionResumeConflict("use a schema manifest captured from this exact project and destination environment")
	}
	if plan.Preview.PromotionToken != "" {
		token, err := promotion.TokenWithPostgresSchema(plan.Preview.PromotionToken, *manifest)
		if err != nil {
			return api.ErrInternal("could not bind the PostgreSQL schema manifest")
		}
		plan.Preview.PromotionToken = token
	}
	plan.SchemaManifest = manifest
	plan.Preview.PromotionHash = promotion.SchemaHash(plan.Preview.PromotionHash, manifest)
	return nil
}

func (s *server) observePromotionPostgresSchema(r *http.Request, acct state.Account, plan *projectEnvironmentPromotionPlan, manifest api.ProjectPromotionPostgresSchemaManifest) api.ProjectPromotionPostgresSchemaObservation {
	grant, _ := projectaccess.From(r.Context())
	return s.observePromotionPostgresSchemaInScope(r.Context(), acct, plan, manifest, flagSubject(r, actorAccount(r, acct)), grant.Org.Slug)
}

func (s *server) observePromotionPostgresSchemaInScope(ctx context.Context, acct state.Account, plan *projectEnvironmentPromotionPlan,
	manifest api.ProjectPromotionPostgresSchemaManifest, subject platformflags.Subject, organizationSlug string) api.ProjectPromotionPostgresSchemaObservation {
	if plan.ProjectID == manifest.ProjectID && plan.TargetEnvironment.ID == manifest.EnvironmentID &&
		s.capGate != nil && !s.capGate.Enabled("managed-postgres", subject) {
		return schemaObservation(manifest, promotion.UnknownPostgresSchema("postgres_schema_unavailable", "Managed PostgreSQL must be available for the destination."))
	}
	return schemaObservation(manifest, s.readPromotionPostgresSchema(ctx, acct, organizationSlug, plan, manifest))
}

func schemaObservation(manifest api.ProjectPromotionPostgresSchemaManifest, gate api.ProjectPromotionPostgresSchemaGate) api.ProjectPromotionPostgresSchemaObservation {
	gate.ManifestSHA256 = manifest.Fingerprint()
	return api.ProjectPromotionPostgresSchemaObservation{CheckedAt: timeNow().UTC(), Verdict: gate}
}

func (s *server) readPromotionPostgresSchema(ctx context.Context, acct state.Account, organizationSlug string, plan *projectEnvironmentPromotionPlan, manifest api.ProjectPromotionPostgresSchemaManifest) api.ProjectPromotionPostgresSchemaGate {
	if plan.ProjectID != manifest.ProjectID || plan.TargetEnvironment.ID != manifest.EnvironmentID {
		return promotion.UnknownPostgresSchema("postgres_schema_destination_mismatch", "Use a schema manifest captured from this exact project and destination environment.")
	}
	unavailable := promotion.UnknownPostgresSchema("postgres_schema_unavailable", "Verify PostgreSQL catalog availability for the destination and retry preflight.")
	if s.managedPostgres == nil || s.managedPostgresBindings == nil {
		return unavailable
	}
	ctx, err := postgresaccess.PersonalContext(ctx, s.store, acct.ID)
	if err != nil || managedpostgres.Organization(ctx) == "" {
		return unavailable
	}
	target := promotion.PostgresRecoveryTarget{
		AccountID: acct.ID, ProjectID: plan.ProjectID, OrganizationID: managedpostgres.Organization(ctx), OrganizationSlug: organizationSlug,
		Environment: plan.TargetEnvironment.Slug, Apps: plan.Apps, ReleaseGraphMode: plan.ReleaseGraphMode,
	}
	return promotion.CheckPostgresSchema(ctx, target, s.store, s.managedPostgresBindings, s.managedPostgres, manifest)
}

func promotionSchemaAdmissionProblem(check api.ProjectPromotionPostgresSchemaObservation) *api.Problem {
	status := http.StatusServiceUnavailable
	code := api.CodePromotionPostgresSchemaUnavailable
	retryable := !check.Verdict.RequiresReview()
	if !retryable {
		status, code = http.StatusConflict, api.CodePromotionPostgresSchemaNeedsReview
	}
	problem := api.NewProblem(status, code, "Promotion schema check blocked", check.Verdict.NextStep)
	problem.Retryable, problem.PromotionSchemaCheck = &retryable, &check
	return problem
}

func matchesStoredPromotionSchema(manifest *api.ProjectPromotionPostgresSchemaManifest, evidence *state.ProjectPromotionSchemaEvidence) bool {
	if manifest == nil || evidence == nil {
		return manifest == nil && evidence == nil
	}
	return manifest.Fingerprint() == evidence.Manifest.Fingerprint()
}

func (s *server) observeQueuedPromotionPostgresSchema(ctx context.Context, p state.ProjectEnvironmentPromotion, acct state.Account, plan *projectEnvironmentPromotionPlan, planErr error) api.ProjectPromotionPostgresSchemaObservation {
	manifest := p.SchemaEvidence.Manifest
	unavailable := promotion.UnknownPostgresSchema("postgres_schema_unavailable", "Verify PostgreSQL catalog availability for the destination.")
	if plan.TargetEnvironment.ID != "" && plan.TargetEnvironment.ID != manifest.EnvironmentID {
		return schemaObservation(manifest, promotion.UnknownPostgresSchema("postgres_schema_destination_mismatch", "Review the replacement destination and approve a new promotion."))
	}
	if planErr != nil || acct.ID != p.AccountID {
		return schemaObservation(manifest, unavailable)
	}
	project, err := s.store.ProjectByID(ctx, p.ProjectID)
	if err != nil || project.AccountID != p.AccountID {
		return schemaObservation(manifest, unavailable)
	}
	var organizationSlug string
	if project.OrgID != "" {
		org, err := s.store.OrgByID(ctx, project.OrgID)
		if err != nil {
			return schemaObservation(manifest, unavailable)
		}
		if !org.Personal {
			organizationSlug = org.Slug
			ctx = managedpostgres.WithOwnership(ctx, org.ID, acct.ResourceOwnerID())
		}
	}
	return schemaObservation(manifest, s.readPromotionPostgresSchema(ctx, acct, organizationSlug, plan, manifest))
}
