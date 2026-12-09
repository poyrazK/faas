package apidserver

import (
	"errors"
	"net/http"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/apid/projectaccess"
	"github.com/onebox-faas/faas/pkg/state"
)

func (s *server) attachPromotionPostgresWriterPreflight(r *http.Request, acct state.Account, plan *projectEnvironmentPromotionPlan,
	evidence api.ProjectPromotionPostgresWriterEvidence, qualificationID string) {
	gate := s.readPromotionPostgresWriterPreflight(r, acct, plan, evidence, qualificationID)
	if gate.Status == "passed" && !gate.Matches(evidence) {
		gate = writerGate(evidence, "insufficient_evidence", "postgres_writer_preflight_unavailable",
			"Repeat preflight when complete PostgreSQL writer evidence is available for these releases.")
	}
	plan.Preview.PostgresWriterPreflight = &api.ProjectPromotionPostgresWriterPreflight{
		QualificationID: qualificationID, ManifestSHA256: evidence.Fingerprint(), ReviewedBaseSHA: evidence.BaseSHA,
		Status: gate.Status, Code: gate.Code, NextStep: gate.NextStep, Retryable: gate.Retryable(),
		Source: gate.Source, Destination: gate.Destination,
	}
	plan.Preview.PromotionToken = ""
	if gate.Status != "passed" {
		plan.Preview.CanPromote = false
		plan.Preview.BlockingReasons = append(plan.Preview.BlockingReasons, gate.NextStep)
	}
}

func (s *server) readPromotionPostgresWriterPreflight(r *http.Request, acct state.Account, plan *projectEnvironmentPromotionPlan,
	evidence api.ProjectPromotionPostgresWriterEvidence, qualificationID string) api.ProjectPromotionPostgresWriterGate {
	p, authenticated := principalFrom(r)
	if !authenticated || !principalHasScope(p, []string{api.ScopeAdmin, api.ScopeProjectEnvironmentRead}) ||
		!principalHasScope(p, []string{api.ScopeAdmin, api.ScopeProjectEnvironmentQualify}) {
		return writerGate(evidence, "blocked", "postgres_writer_preflight_access_required",
			"Use a credential with project environment read and qualify access.")
	}
	if grant, scoped := projectaccess.From(r.Context()); scoped && !grant.Org.Personal {
		return writerGate(evidence, "blocked", "postgres_writer_workspace_unavailable",
			"Hosted PostgreSQL PR evidence is available for personal workspace promotions.")
	}

	changed := writerGate(evidence, "stale", "postgres_writer_source_qualification_changed",
		"Qualify the current source release and rerun the PostgreSQL writer preflight.")
	unavailable := writerGate(evidence, "insufficient_evidence", "postgres_writer_evidence_unavailable",
		"Retry when the source environment qualification can be read.")
	if plan.FromReleaseSet == nil {
		return changed
	}
	qualification := plan.Qualification
	if qualification == nil {
		store, ok := s.store.(state.ProjectEnvironmentQualificationStore)
		if !ok {
			return unavailable
		}
		latest, err := store.LatestProjectEnvironmentQualification(r.Context(), acct.ID, plan.ProjectID,
			plan.Preview.FromEnvironment, plan.FromReleaseSet.ID)
		if errors.Is(err, state.ErrNotFound) {
			return changed
		}
		if err != nil {
			return unavailable
		}
		qualification = &latest
	}
	if qualification.ID != qualificationID || qualification.AccountID != acct.ID || qualification.ProjectID != plan.ProjectID ||
		qualification.EnvironmentSlug != plan.Preview.FromEnvironment || qualification.ReleaseSetID != plan.FromReleaseSet.ID ||
		qualification.ConfigurationVersion != plan.SourceConfig.Version || qualification.ConfigurationHash != configHashOrEmpty(plan.SourceConfig) ||
		qualification.Status != "passed" || !timeNow().UTC().Before(qualification.ExpiresAt) {
		return changed
	}
	return s.readPromotionPostgresWriter(r.Context(), acct, plan, evidence)
}
