package mcpmanagement

import (
	"errors"
	"fmt"

	"github.com/google/uuid"
	"github.com/onebox-faas/faas/pkg/api"
)

type environmentPromotionWriterReview struct {
	Manifest            api.ProjectPromotionPostgresWriterEvidence `json:"manifest"`
	Status              string                                     `json:"status"`
	Code                string                                     `json:"code"`
	NextStep            string                                     `json:"next_step"`
	Source              api.ProjectPromotionPostgresWriterRelease  `json:"source"`
	Destination         api.ProjectPromotionPostgresWriterRelease  `json:"destination"`
	EnforcedAtPromotion bool                                       `json:"enforced_at_promotion"`
}

func (m *management) requirePromotionWriterRead() error {
	if !m.hasCapability(api.ScopeManagedPostgresRead) {
		return invalid("postgres_writer_access_required", "PostgreSQL read access is required for a writer-gated promotion")
	}
	return nil
}

func reviewedEnvironmentPromotionWriter(preview api.ProjectEnvironmentPromotionPreviewResponse, manifest api.ProjectPromotionPostgresWriterEvidence) (*api.ProjectPromotionPostgresWriterGate, error) {
	gate := preview.PostgresWriter
	if gate == nil {
		return nil, invalid("postgres_writer_admission_unavailable", "Use a Gregale server that supports binding reviewed writer evidence to a promotion.")
	}
	if gate.Evidence != manifest || !postgresWriterGateMatchesSelection(preview, manifest.Selection()) {
		return nil, invalid("invalid_response", "the writer verdict did not match the manifest and selected releases")
	}
	if gate.Status != "passed" {
		detail := gate.NextStep
		if release := gate.Source; release != nil && release.CommitSHA != "" && release.CommitSHA != manifest.HeadSHA {
			detail += fmt.Sprintf(" Running source commit %s. Reviewed head commit %s.", release.CommitSHA, manifest.HeadSHA)
		}
		if release := gate.Destination; release != nil && release.CommitSHA != "" && release.CommitSHA != manifest.BaseSHA {
			detail += fmt.Sprintf(" Running destination commit %s. Reviewed base commit %s.", release.CommitSHA, manifest.BaseSHA)
		}
		return gate, invalid(gate.Code, detail)
	}
	if !gate.Matches(manifest) {
		return nil, invalid("invalid_response", "the passing writer verdict lacks complete evidence for the selected releases")
	}
	return gate, nil
}

func (p *environmentPlan) checkPromotionWriter(preview api.ProjectEnvironmentPromotionPreviewResponse) error {
	review := p.PostgresWriter
	if review == nil {
		return nil
	}
	gate, err := reviewedEnvironmentPromotionWriter(preview, review.Manifest)
	if err != nil {
		if gate != nil && gate.Retryable() {
			return invalid(api.CodePromotionPostgresWriterUnavailable, err.Error())
		}
		var detail *inputError
		if errors.As(err, &detail) {
			return invalid("plan_stale", fmt.Sprintf("PostgreSQL writer check blocked (%s). %s", detail.code, detail.message))
		}
		return err
	}
	if gate.WriterRunID != p.writerRunID || *gate.Source != review.Source || *gate.Destination != review.Destination {
		return invalid("plan_stale", "The reviewed PostgreSQL writer rehearsal or release pair changed. Create a new plan.")
	}
	if !gate.EnforcedAtPromotion || preview.PromotionToken == "" {
		return invalid("plan_stale", "Gregale could not verify that the preview enforces writer evidence. Create a new plan.")
	}
	return nil
}

func validStoredEnvironmentPromotionWriter(p environmentPlan, runID string) bool {
	review := p.PostgresWriter
	if review == nil {
		return runID == ""
	}
	id, err := uuid.Parse(runID)
	return err == nil && id != uuid.Nil && id.String() == runID && p.Action == "environment_promotion" &&
		review.EnforcedAtPromotion && review.Status == "passed" && review.Code == "writer_cases_passed" && review.Manifest.Valid() &&
		review.Source.CommitSHA == review.Manifest.HeadSHA && review.Destination.CommitSHA == review.Manifest.BaseSHA &&
		review.Source.DeploymentID != "" && review.Destination.DeploymentID != "" && review.Source.DeploymentID != review.Destination.DeploymentID
}
