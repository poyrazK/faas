package state

import (
	"context"
	"encoding/json"
	"errors"
	"slices"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/state/sqlc"
)

// ProjectPromotionSchemaEvidence freezes the manifest and admission verdict
// atomically with the operation. Dispatch can add its own observation.
type ProjectPromotionSchemaEvidence struct {
	Manifest             api.ProjectPromotionPostgresSchemaManifest `json:"manifest"`
	Receipt              api.ProjectPromotionPostgresSchemaReceipt  `json:"receipt"`
	BackupPolicyRevision int64                                      `json:"backup_policy_revision"`
}

func validateAdmissionSchema(p ProjectEnvironmentPromotion, admission ProjectEnvironmentPromotionBackupAdmission) error {
	if e := p.SchemaEvidence; e != nil && (!e.valid(p.ProjectID) || e.Receipt.Dispatch != nil ||
		e.Manifest.EnvironmentID != admission.EnvironmentID || e.BackupPolicyRevision != admission.PolicyRevision) {
		return ErrInvalidArgument
	}
	return nil
}

func (e *ProjectPromotionSchemaEvidence) valid(projectID string) bool {
	return e.BackupPolicyRevision >= 0 && e.Manifest.Valid() && e.Manifest.ProjectID == projectID &&
		e.validObservation(e.Receipt.Admission) && e.Receipt.Admission.Verdict.Matches(e.Manifest) &&
		(e.Receipt.Dispatch == nil || e.validObservation(*e.Receipt.Dispatch))
}

func (e *ProjectPromotionSchemaEvidence) validObservation(check api.ProjectPromotionPostgresSchemaObservation) bool {
	return !check.CheckedAt.IsZero() && check.Verdict.ManifestSHA256 == e.Manifest.Fingerprint() &&
		(check.Verdict.Matches(e.Manifest) || check.Verdict.Status == "drift" || check.Verdict.Status == "unknown")
}

func clonePromotionSchemaEvidence(e *ProjectPromotionSchemaEvidence) *ProjectPromotionSchemaEvidence {
	if e == nil {
		return nil
	}
	copy := *e
	copy.Manifest.Databases = slices.Clone(e.Manifest.Databases)
	copy.Receipt.Admission.Verdict.Databases = slices.Clone(e.Receipt.Admission.Verdict.Databases)
	if e.Receipt.Dispatch != nil {
		dispatch := *e.Receipt.Dispatch
		dispatch.Verdict.Databases = slices.Clone(dispatch.Verdict.Databases)
		copy.Receipt.Dispatch = &dispatch
	}
	return &copy
}

func insertPromotionSchemaEvidence(ctx context.Context, db sqlc.DBTX, promotion ProjectEnvironmentPromotion, evidence *ProjectPromotionSchemaEvidence) error {
	raw, err := json.Marshal(evidence)
	if err != nil {
		return err
	}
	_, err = db.Exec(ctx, `
		insert into project_environment_promotion_schema_evidence (promotion_id, payload)
		values ($1, $2::jsonb)
	`, promotion.ID, raw)
	return mapErr(err)
}

func readPromotionSchemaEvidence(ctx context.Context, db sqlc.DBTX, promotion ProjectEnvironmentPromotion) (*ProjectPromotionSchemaEvidence, error) {
	var raw []byte
	err := db.QueryRow(ctx, `
		select e.payload from project_environment_promotion_schema_evidence e
		join project_environment_promotions p on p.id = e.promotion_id
		where p.id = $1 and p.account_id = $2 and p.project_id = $3
	`, promotion.ID, promotion.AccountID, promotion.ProjectID).Scan(&raw)
	if errors.Is(err, pgx.ErrNoRows) {
		return nil, nil
	}
	if err != nil {
		return nil, mapErr(err)
	}
	var evidence ProjectPromotionSchemaEvidence
	if err := json.Unmarshal(raw, &evidence); err != nil || !evidence.valid(promotion.ProjectID) {
		return nil, errors.New("invalid stored promotion schema evidence")
	}
	return &evidence, nil
}

func savePromotionSchemaDispatch(ctx context.Context, db sqlc.DBTX, id string, check api.ProjectPromotionPostgresSchemaObservation) error {
	raw, err := json.Marshal(check)
	if err != nil {
		return err
	}
	tag, err := db.Exec(ctx, `
		update project_environment_promotion_schema_evidence
		set payload = jsonb_set(payload, '{receipt,dispatch}', $2::jsonb)
		where promotion_id = $1
	`, id, raw)
	if err != nil {
		return mapErr(err)
	}
	if tag.RowsAffected() != 1 {
		return ErrConflict
	}
	return nil
}

type queuedPromotionSchemaKey struct{}

type queuedPromotionSchema struct {
	promotionID, leaseToken string
	generation              int64
	check                   api.ProjectPromotionPostgresSchemaObservation
}

// WithQueuedPromotionSchemaCheck passes an external catalog observation to
// the dispatch transaction, bound to the current promotion lease.
func WithQueuedPromotionSchemaCheck(ctx context.Context, promotionID, leaseToken string, generation int64, check api.ProjectPromotionPostgresSchemaObservation) context.Context {
	return context.WithValue(ctx, queuedPromotionSchemaKey{}, queuedPromotionSchema{promotionID, leaseToken, generation, check})
}

func queuedPromotionSchemaCheck(ctx context.Context, p ProjectEnvironmentPromotion, leaseToken string, generation int64) (*api.ProjectPromotionPostgresSchemaObservation, error) {
	if p.SchemaEvidence == nil {
		return nil, nil
	}
	value, ok := ctx.Value(queuedPromotionSchemaKey{}).(queuedPromotionSchema)
	if !ok || value.promotionID != p.ID || value.leaseToken != leaseToken || value.generation != generation ||
		!p.SchemaEvidence.validObservation(value.check) {
		return nil, ErrConflict
	}
	return &value.check, nil
}

func queuedPromotionSchemaConflict(h *api.ProjectPromotionHealth, now time.Time) *api.ProjectPromotionHealth {
	next := queuedPromotionDecision(h, "conflict", now)
	next.Message = "Destination PostgreSQL schema needs review. Review the schema receipt before starting another promotion."
	return next
}
