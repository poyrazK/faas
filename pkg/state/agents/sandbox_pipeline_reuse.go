package agents

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/jackc/pgx/v5"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/state/agents/sqlc"
)

// Hash the admitted execution, excluding scheduling identity, branch names
// already resolved to a commit, and snapshot IDs/expiry. Never use a default
// preset as a stable runtime identity. Bump the version for semantic changes.
func pipelineFingerprint(in SandboxJobInput) (string, error) {
	if in.WorkflowStage == nil || in.Definition == nil || in.Definition.Revision <= 0 ||
		in.TemplateID == "" || in.TemplateBuild == nil || in.TemplateBuild.BuildID == "" ||
		in.EffectiveNetwork == nil || in.EffectiveNetwork.Mode != api.SandboxNetworkNone || in.EffectiveNetwork.EgressProxy != "" ||
		len(in.Secrets) > 0 || len(in.SecretBindings) > 0 || len(in.Cache) > 0 || in.RerunOf != "" || in.GitHubEvent != nil ||
		in.AdmittedRAMMB <= 0 || in.TimeoutSeconds <= 0 {
		return "", api.ErrValidation("pipeline inputs are not eligible for result reuse")
	}
	spec := in.CreateSandboxJobRequest
	var digest string
	if spec.SnapshotID != "" {
		if in.SourceSnapshot == nil || in.SourceSnapshot.ID != spec.SnapshotID || spec.Repository != "" {
			return "", ErrSnapshotUnavailable
		}
		digest = in.SourceSnapshot.SHA256
		if !pipelineDigest(digest, sha256.Size) {
			return "", ErrSnapshotUnavailable
		}
		spec.SnapshotID = ""
	} else if spec.Repository == "" || spec.InstallationID <= 0 || !pipelineDigest(spec.Ref, 20) {
		return "", api.ErrValidation("pipeline reuse requires a pinned commit or snapshot checksum")
	}
	data, err := json.Marshal([]any{"sandbox-stage-v1", in.Definition, spec, digest, in.PreviousOutputs, in.TemplateID, in.TemplateBuild, in.EffectiveNetwork, in.AdmittedRAMMB, in.PipelineArtifactBytes})
	if err != nil {
		return "", err
	}
	return fmt.Sprintf("%x", sha256.Sum256(data)), nil
}

func pipelineDigest(d string, size int) bool {
	if len(d) != size*2 || strings.Trim(d, "0") == "" || d != strings.ToLower(d) {
		return false
	}
	_, err := hex.DecodeString(d)
	return err == nil
}

// Resolve or register an execution in the same account transaction that
// creates its session. A hit never inserts a new job, session or charge.
func (s *Store) matchPipelineJob(ctx context.Context, tx pgx.Tx, a SandboxAdmission, req SandboxJobInput) (SandboxJob, string, error) {
	var empty SandboxJob
	digest, err := pipelineFingerprint(req)
	if err != nil {
		return empty, "", err
	}
	if a.TenantID != "" || a.NetworkMode != api.SandboxNetworkNone || a.EgressProxyID != "" || len(a.CredentialsSealed) > 0 || a.TemplateID != req.TemplateID || a.TemplateBuild == nil || *a.TemplateBuild != *req.TemplateBuild || a.WorkspaceSnapshotID != req.SnapshotID {
		return empty, "", api.ErrValidation("invalid pipeline reuse admission")
	}
	account := a.AccountID
	// A replay of a consumer must keep its original source, even across TTL.
	prior, err := s.q.SandboxPipelineReceiptJob(ctx, tx, sqlc.SandboxPipelineReceiptJobParams{AccountID: account, EventName: req.WorkflowStage.EventName()})
	if err == nil {
		job, err := decodeSandboxJob(s.q.ReadSandboxJob(ctx, tx, sqlc.ReadSandboxJobParams{ID: prior, AccountID: account}))
		return job, digest, err
	}
	if !errors.Is(err, pgx.ErrNoRows) {
		return empty, "", err
	}
	job, err := decodeSandboxJob(s.q.FindSandboxPipelineProducer(ctx, tx, sqlc.FindSandboxPipelineProducerParams{
		AccountID: account, RunID: req.WorkflowStage.RunID, Fingerprint: digest, TtlSeconds: int32(req.reuseTTLSeconds),
	}))
	if errors.Is(err, ErrNotFound) {
		return empty, digest, nil
	}
	if err != nil {
		return empty, "", err
	}
	if job.Request.WorkflowStage == nil || job.AccountID != account || job.CancelRequested {
		return empty, digest, nil
	}
	// A producer may have evaluated its gate and still be archiving.
	// Never let a new consumer inherit an expired exception. Existing
	// consumer receipts were resolved above and keep their original result.
	if q := job.Progress.Quality; q != nil && q.TestGate != nil {
		now := time.Now()
		for _, match := range q.TestGate.Quarantined {
			if !now.Before(match.ExpiresAt) {
				return empty, digest, nil
			}
		}
	}
	mode := api.SandboxPipelineJoined
	if job.View().Done() {
		usable, err := s.pipelineOutputsReady(ctx, tx, job)
		if err != nil || !usable {
			return empty, digest, err
		}
		mode = api.SandboxPipelineReused
	}
	// A hit must still satisfy the live source and build eligibility checks
	// normally performed by insertSandbox.
	if a.WorkspaceSnapshotID != "" {
		protected, _, err := s.usableSnapshot(ctx, tx, account, a.WorkspaceSnapshotID)
		if err != nil {
			return empty, "", err
		}
		if protected && !a.AppReadAllowed {
			return empty, "", ErrSandboxAppReadRequired
		}
	}
	valid, err := s.q.SandboxTemplateBuildAvailable(ctx, tx, sqlc.SandboxTemplateBuildAvailableParams{AccountID: account, TemplateID: a.TemplateID, BuildID: a.TemplateBuild.BuildID})
	if err != nil {
		return empty, "", err
	}
	if !valid {
		return empty, "", ErrSandboxTemplateBuildUnavailable
	}
	err = s.recordPipelineReceipt(ctx, tx, account, req, job.ID, digest, mode)
	return job, digest, err
}

func (s *Store) recordPipelineReceipt(ctx context.Context, tx pgx.Tx, account string, req SandboxJobInput, jobID, digest, mode string) error {
	decision, err := json.Marshal(req.PipelineDecision)
	if err != nil {
		return err
	}
	n, err := s.q.RecordSandboxPipelineReceipt(ctx, tx, sqlc.RecordSandboxPipelineReceiptParams{
		AccountID: account, EventName: req.WorkflowStage.EventName(), JobID: jobID, Fingerprint: digest, TtlSeconds: int32(req.reuseTTLSeconds), Mode: mode, Decision: decision,
	})
	if err == nil && n == 0 {
		return ErrWorkflowStageInactive
	}
	return err
}

func (s *Store) pipelineOutputsReady(ctx context.Context, tx pgx.Tx, job SandboxJob) (bool, error) {
	v := job.View()
	if v.State != api.SandboxJobSucceeded || v.Failure != nil || v.OutputError != "" ||
		job.Request.OutputFile != "" && len(v.Outputs) == 0 ||
		job.Request.MissingQuality(v.Quality) || v.Quality != nil && !v.Quality.Passed ||
		job.Request.Repository != "" && (v.Checkout == nil || v.Checkout.CommitSHA != job.Request.Ref) {
		return false, nil
	}
	paths := job.Request.Artifacts
	if job.Request.Artifact != "" {
		if v.Archive == nil {
			return false, nil
		}
		paths = []string{job.Request.Artifact}
		v.Artifacts = []api.SandboxJobArtifact{{Path: job.Request.Artifact, Archive: *v.Archive}}
	}
	if len(paths) != len(v.Artifacts) {
		return false, nil
	}
	for i, item := range v.Artifacts {
		a := item.Archive
		if paths[i] != item.Path || !isUUID(a.SnapshotID) || !pipelineDigest(a.SHA256, sha256.Size) {
			return false, nil
		}
		row, err := s.q.GetSandboxSnapshot(ctx, tx, sqlc.GetSandboxSnapshotParams{AccountID: job.AccountID, SnapshotID: a.SnapshotID})
		if errors.Is(err, pgx.ErrNoRows) {
			return false, nil
		}
		if err != nil {
			return false, err
		}
		if row.State != SandboxSnapshotReady || row.DeleteRequestedAt.Valid || !row.ExpiresAt.Time.After(time.Now()) ||
			row.RequiresAppRead || row.SandboxID != job.SandboxID || row.Bytes != a.Bytes || row.Sha256 != a.SHA256 {
			return false, nil
		}
	}
	return true, nil
}

func (s *Store) SandboxPipelineReceiptJob(ctx context.Context, account, event string) (string, error) {
	id, err := s.q.SandboxPipelineReceiptJob(ctx, s.pool, sqlc.SandboxPipelineReceiptJobParams{AccountID: account, EventName: event})
	if errors.Is(err, pgx.ErrNoRows) {
		return "", ErrNotFound
	}
	return id, err
}

func (s *Store) SandboxPipelineSharedInput(ctx context.Context, stage SandboxWorkflowStage, name string) (bool, error) {
	return s.q.SandboxPipelineSharedInput(ctx, s.pool, sqlc.SandboxPipelineSharedInputParams{
		AccountID: stage.AccountID, EventName: stage.EventName(), StepName: name, JobID: stage.PreviousJobID,
	})
}

// A stopped owner stays in the handoff queue until teardown. Check under
// the same admission lock so the last detach cannot race a new join.
func (s *Store) CancelUnsharedPipelineJob(ctx context.Context, account, jobID string) error {
	return s.locked(ctx, account, func(tx pgx.Tx) error {
		return s.cancelUnsharedPipelineJobLocked(ctx, tx, account, jobID)
	})
}

func (s *Store) cancelUnsharedPipelineJobLocked(ctx context.Context, tx pgx.Tx, account, jobID string) error {
	waiting, err := s.q.SandboxPipelineHasFollowers(ctx, tx, sqlc.SandboxPipelineHasFollowersParams{AccountID: account, JobID: jobID})
	if err != nil || waiting {
		return err
	}
	err = s.cancelJobLocked(ctx, tx, account, jobID, &SandboxJob{})
	if errors.Is(err, ErrNotFound) {
		return nil
	}
	return err
}
