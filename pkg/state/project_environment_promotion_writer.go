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

type ProjectPromotionWriterEvidence struct {
	Receipt              api.ProjectPromotionPostgresWriterReceipt `json:"receipt"`
	BackupPolicyRevision int64                                     `json:"backup_policy_revision"`
	EnvironmentID        string                                    `json:"environment_id"`
}

func validateAdmissionWriter(p ProjectEnvironmentPromotion, admission ProjectEnvironmentPromotionBackupAdmission, workloads []ProjectEnvironmentPromotionWorkload) error {
	e := p.WriterEvidence
	if e == nil {
		return nil
	}
	if !e.valid() || e.Receipt.Dispatch != nil || e.EnvironmentID != admission.EnvironmentID || e.BackupPolicyRevision != admission.PolicyRevision {
		return ErrInvalidArgument
	}
	gate := e.Receipt.Admission.Verdict
	if gate.Source.ReleaseSetID != p.SourceReleaseSetID || gate.Destination.ReleaseSetID != p.PreviousTargetReleaseSetID {
		return ErrInvalidArgument
	}
	for _, workload := range workloads {
		if workload.WorkloadSlug == gate.Evidence.App && workload.SourceDeploymentID == gate.Source.DeploymentID &&
			workload.PreviousTargetDeploymentID == gate.Destination.DeploymentID {
			return nil
		}
	}
	return ErrInvalidArgument
}

func (e *ProjectPromotionWriterEvidence) valid() bool {
	a := e.Receipt.Admission
	return e.EnvironmentID != "" && e.BackupPolicyRevision >= 0 && !a.CheckedAt.IsZero() &&
		a.Verdict.Matches(a.Verdict.Evidence) && (e.Receipt.Dispatch == nil || e.validObservation(*e.Receipt.Dispatch))
}

func (e *ProjectPromotionWriterEvidence) validObservation(check api.ProjectPromotionPostgresWriterObservation) bool {
	v := check.Verdict
	return !check.CheckedAt.IsZero() && v.Evidence == e.Receipt.Admission.Verdict.Evidence &&
		v.Status != "" && v.Code != "" && v.NextStep != "" &&
		(v.Status != "passed" || v.SamePassingRun(e.Receipt.Admission.Verdict))
}

func clonePromotionWriterEvidence(e *ProjectPromotionWriterEvidence) *ProjectPromotionWriterEvidence {
	if e == nil {
		return nil
	}
	copy := *e
	copy.Receipt.Admission = clonePromotionWriterObservation(e.Receipt.Admission)
	if e.Receipt.Dispatch != nil {
		dispatch := clonePromotionWriterObservation(*e.Receipt.Dispatch)
		copy.Receipt.Dispatch = &dispatch
	}
	return &copy
}

func clonePromotionWriterObservation(check api.ProjectPromotionPostgresWriterObservation) api.ProjectPromotionPostgresWriterObservation {
	v := &check.Verdict
	if v.Source != nil {
		source := *v.Source
		v.Source = &source
	}
	if v.Destination != nil {
		destination := *v.Destination
		v.Destination = &destination
	}
	v.Cases = slices.Clone(v.Cases)
	for i := range v.Cases {
		v.Cases[i].VerifyArgs = slices.Clone(v.Cases[i].VerifyArgs)
	}
	return check
}

func insertPromotionWriterEvidence(ctx context.Context, db sqlc.DBTX, id string, e *ProjectPromotionWriterEvidence) error {
	raw, err := json.Marshal(e)
	if err != nil {
		return err
	}
	return mapErr(sqlc.New().InsertPromotionWriterEvidence(ctx, db, sqlc.InsertPromotionWriterEvidenceParams{PromotionID: id, Payload: raw}))
}

func readPromotionWriterEvidence(ctx context.Context, db sqlc.DBTX, p ProjectEnvironmentPromotion) (*ProjectPromotionWriterEvidence, error) {
	raw, err := sqlc.New().ReadPromotionWriterEvidence(ctx, db, sqlc.ReadPromotionWriterEvidenceParams{
		PromotionID: p.ID, AccountID: p.AccountID, ProjectID: p.ProjectID,
	})
	if errors.Is(err, pgx.ErrNoRows) {
		return nil, nil
	}
	if err != nil {
		return nil, mapErr(err)
	}
	var e ProjectPromotionWriterEvidence
	if err := json.Unmarshal(raw, &e); err != nil || !e.valid() {
		return nil, errors.New("invalid stored promotion writer evidence")
	}
	return &e, nil
}

func savePromotionWriterDispatch(ctx context.Context, db sqlc.DBTX, id string, check *api.ProjectPromotionPostgresWriterObservation) error {
	if check == nil {
		return nil
	}
	raw, err := json.Marshal(check)
	if err != nil {
		return err
	}
	rows, err := sqlc.New().SavePromotionWriterDispatch(ctx, db, sqlc.SavePromotionWriterDispatchParams{PromotionID: id, Observation: raw})
	if err != nil {
		return mapErr(err)
	}
	if rows != 1 {
		return ErrConflict
	}
	return nil
}

type queuedPromotionWriterKey struct{}
type queuedPromotionWriter struct {
	promotionID, token string
	generation         int64
	check              api.ProjectPromotionPostgresWriterObservation
}

func WithQueuedPromotionWriterCheck(ctx context.Context, id, token string, generation int64, check api.ProjectPromotionPostgresWriterObservation) context.Context {
	return context.WithValue(ctx, queuedPromotionWriterKey{}, queuedPromotionWriter{id, token, generation, check})
}

func queuedPromotionWriterCheck(ctx context.Context, p ProjectEnvironmentPromotion, token string, generation int64) (*api.ProjectPromotionPostgresWriterObservation, error) {
	e := p.WriterEvidence
	if e == nil {
		return nil, nil
	}
	v, ok := ctx.Value(queuedPromotionWriterKey{}).(queuedPromotionWriter)
	if !ok || v.promotionID != p.ID || v.token != token || v.generation != generation || !e.validObservation(v.check) {
		return nil, ErrConflict
	}
	return &v.check, nil
}

func writerSnapshotConflict(admission api.ProjectPromotionPostgresWriterGate, check *api.ProjectPromotionPostgresWriterObservation, now time.Time) *api.ProjectPromotionPostgresWriterObservation {
	if check != nil && check.Verdict.Status == "stale" {
		return check
	}
	return &api.ProjectPromotionPostgresWriterObservation{CheckedAt: now, Verdict: api.ProjectPromotionPostgresWriterGate{
		Evidence: admission.Evidence, Status: "stale", Code: "postgres_writer_promotion_snapshot_changed",
		NextStep: "Preview the current releases and review writer evidence before approving a new promotion.",
	}}
}

func queuedPromotionWriterConflict(h *api.ProjectPromotionHealth, now time.Time) *api.ProjectPromotionHealth {
	next := queuedPromotionDecision(h, "conflict", now)
	next.Message = "PostgreSQL writer evidence needs review. Inspect the writer receipt before starting another promotion."
	return next
}
