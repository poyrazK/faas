// adr: 20261217120200
package state

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/state/sqlc"
)

// HostedJobVisible limits the tool to manually runnable account jobs. An
// environment GitOps job has a separate owner and execution authority.
func HostedJobVisible(j Job) bool {
	return (j.Kind == "batch" || j.Kind == "recurring") && j.EnvironmentGitSourceID == "" && j.Status != "deleted"
}

// HostedJobRevision fingerprints the fields captured by a manual run. The
// hash can be displayed to a reviewer without exposing job environment data.
func HostedJobRevision(j Job) (string, error) {
	if !HostedJobVisible(j) || j.Status != "active" || j.ImageMaterializationStatus != "ready" ||
		j.ImageStorageKey == "" || j.ImageResolvedDigest == "" {
		return "", ErrConflict
	}
	env, err := jobEffectiveEnv(j.EnvOverrides, nil)
	if err != nil {
		return "", err
	}
	raw, err := json.Marshal([]any{"hosted-job-v1", j.ID, j.AccountID, j.Name, j.Kind,
		j.ImageRef, j.ImageResolvedDigest, j.ImageStorageKey, j.RAMMB, j.TaskTimeoutS,
		j.MaxParallelism, j.RetryMax, j.Command, env, j.FailureRules,
		j.ImageConfigRecorded, j.ImageEntrypoint, j.ImageCmd, j.UpdatedAt.UTC()})
	if err != nil {
		return "", err
	}
	digest := sha256.Sum256(raw)
	return hex.EncodeToString(digest[:]), nil
}

type HostedJobRunPin struct {
	AppID, OrgID, Revision string
	Approval               *AgentApproval
}

func (p *HostedJobRunPin) matches(app App, job Job) bool {
	revision, err := HostedJobRevision(job)
	return err == nil && revision == p.Revision && p.AppID != "" && app.ID == p.AppID &&
		app.AccountID == job.AccountID && app.OrgID == p.OrgID && app.Status == AppActive && app.PreviewOfSlug == "" && !IsAPISandbox(app)
}

// JobRunCreate calls this while holding the job row lock. Keep the app
// identity stable through the same transaction as the execution snapshot.
func (s *PgStore) checkHostedJobRun(ctx context.Context, tx pgx.Tx, jobID, accountID string, pin *HostedJobRunPin) error {
	if !validUUID(pin.AppID) {
		return ErrInvalidArgument
	}
	if _, err := sqlc.New().LockHostedJobApp(ctx, tx, sqlc.LockHostedJobAppParams{
		AppID: mustPgUUID(pin.AppID), AccountID: mustPgUUID(accountID), OrgID: pin.OrgID,
	}); err != nil {
		return mapErr(err)
	}
	job, err := jobByIDWith(ctx, tx.QueryRow, jobID, false)
	if err != nil {
		return err
	}
	if revision, err := HostedJobRevision(job); err != nil || revision != pin.Revision {
		return ErrConflict
	}
	return nil
}

func hostedJobApprovalBinding(jobID, accountID string, approval AgentApproval) (AgentApprovalBinding, bool) {
	return AgentApprovalBinding{KeyID: approval.KeyID, Method: approval.Method, Path: approval.Path, BodySHA256: approval.BodySHA256},
		validUUID(approval.ID) && validUUID(approval.KeyID) && validUUID(approval.OrgID) &&
			approval.AccountID == accountID && approval.Category == api.AgentApprovalProduction &&
			approval.Method == "POST" && approval.Path == "/v1/jobs/"+jobID+"/runs" && len(approval.BodySHA256) == sha256.Size
}

// Consume only when the pinned run and its tasks are ready to commit.
func consumeHostedJobApproval(ctx context.Context, tx pgx.Tx, jobID, accountID string, want AgentApproval) error {
	binding, ok := hostedJobApprovalBinding(jobID, accountID, want)
	if !ok {
		return ErrInvalidArgument
	}
	q := sqlc.New()
	row, err := q.GetAgentApproval(ctx, tx, mustPgUUID(want.ID))
	if err != nil {
		return mapErr(err)
	}
	if !validHostedProductionDecision(agentApprovalFromRow(row), want, binding, time.Now()) {
		return ErrNotFound
	}
	id, err := q.ConsumeAgentApproval(ctx, tx, sqlc.ConsumeAgentApprovalParams{
		KeyID: mustPgUUID(binding.KeyID), Method: binding.Method, Path: binding.Path, BodySha256: binding.BodySHA256,
	})
	if err != nil {
		return mapErr(err)
	}
	if pgUUIDString(id) != want.ID {
		return ErrNotFound
	}
	return nil
}
