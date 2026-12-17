// adr: 20261217124800
package state

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"slices"
	"strings"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/state/sqlc"
)

type HostedWorkflowResumeStore interface {
	ResumeHostedWorkflow(context.Context, WorkflowResumeOptions, AgentApproval, string) (*WorkflowResume, error)
}

type hostedWorkflowResumePin struct {
	orgID, reviewID string
}

// HostedWorkflowReviewID binds what the owner sees to the captured execution and continuation.
func HostedWorkflowReviewID(run WorkflowRun, reopened, preserved []string) string {
	snapshot := sha256.Sum256(run.DefinitionSnapshot)
	raw, _ := json.Marshal([]any{run.AppID, run.ID, run.WorkflowName, run.DeploymentID, run.Status, run.ResumeCount,
		run.UpdatedAt.UTC().Format(time.RFC3339Nano), snapshot, reopened, preserved})
	digest := sha256.Sum256(raw)
	return hex.EncodeToString(digest[:])
}

const hostedWorkflowPathPrefix = "/v1/workflows/runs/"
const hostedWorkflowPathSuffix = "/resume?hosted_review="

func HostedWorkflowResumePath(runID, reviewID string) string {
	return hostedWorkflowPathPrefix + runID + hostedWorkflowPathSuffix + reviewID
}

func ParseHostedWorkflowResumePath(path string) (runID, reviewID string, ok bool) {
	rest, prefix := strings.CutPrefix(path, hostedWorkflowPathPrefix)
	runID, reviewID, suffix := strings.Cut(rest, hostedWorkflowPathSuffix)
	_, err := hex.DecodeString(reviewID)
	return runID, reviewID, prefix && suffix && validUUID(runID) && len(reviewID) == sha256.Size*2 && err == nil
}

func hostedWorkflowApprovalBinding(opts WorkflowResumeOptions, approval AgentApproval, review string) (AgentApprovalBinding, bool) {
	path := HostedWorkflowResumePath(opts.RunID, review)
	_, _, parsed := ParseHostedWorkflowResumePath(path)
	return AgentApprovalBinding{KeyID: approval.KeyID, Method: approval.Method, Path: approval.Path, BodySHA256: approval.BodySHA256},
		parsed && validUUID(opts.AppID) && validUUID(opts.AccountID) && validUUID(approval.OrgID) && validUUID(approval.ID) && validUUID(approval.KeyID) &&
			opts.PlatformTenantID == "" && approval.AccountID == opts.AccountID && approval.Category == api.AgentApprovalProduction &&
			approval.Method == "POST" && approval.Path == path && len(approval.BodySHA256) == sha256.Size
}

func validHostedProductionDecision(a, want AgentApproval, binding AgentApprovalBinding, now time.Time) bool {
	return a.ID == want.ID && a.AccountID == want.AccountID && a.OrgID == want.OrgID && a.DecidedBy == want.AccountID &&
		a.Category == api.AgentApprovalProduction && a.EffectiveStatus(now) == api.AgentApprovalApproved && sameApprovalBinding(a, binding)
}

// The approval and its unique continuation are committed together. Only a
// consumed approval on this binding can be used to look up this receipt.
func (s *PgStore) ResumeHostedWorkflow(ctx context.Context, opts WorkflowResumeOptions, want AgentApproval, review string) (*WorkflowResume, error) {
	binding, ok := hostedWorkflowApprovalBinding(opts, want, review)
	if !ok {
		return nil, ErrInvalidArgument
	}
	tx, err := s.pool.Begin(ctx)
	if err != nil {
		return nil, err
	}
	defer func() { _ = tx.Rollback(ctx) }()
	q := sqlc.New()
	row, err := q.GetAgentApproval(ctx, tx, mustPgUUID(want.ID))
	if err != nil {
		return nil, mapErr(err)
	}
	if !validHostedProductionDecision(agentApprovalFromRow(row), want, binding, time.Now()) {
		return nil, ErrNotFound
	}
	opts.hosted = &hostedWorkflowResumePin{orgID: want.OrgID, reviewID: review}
	_, record, _, err := resumeWorkflowRunTx(ctx, tx, opts, false)
	if err != nil {
		return nil, err
	}
	if !time.Now().Before(row.ExpiresAt.Time) {
		return nil, ErrNotFound
	}
	id, err := q.ConsumeAgentApproval(ctx, tx, sqlc.ConsumeAgentApprovalParams{
		KeyID: mustPgUUID(binding.KeyID), Method: binding.Method, Path: binding.Path, BodySha256: binding.BodySHA256,
	})
	if err != nil {
		return nil, mapErr(err)
	}
	if pgUUIDString(id) != want.ID {
		return nil, ErrNotFound
	}
	if err := tx.Commit(ctx); err != nil {
		return nil, err
	}
	return record, nil
}

func (m *MemStore) ResumeHostedWorkflow(ctx context.Context, opts WorkflowResumeOptions, want AgentApproval, review string) (*WorkflowResume, error) {
	binding, ok := hostedWorkflowApprovalBinding(opts, want, review)
	if !ok {
		return nil, ErrInvalidArgument
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	now := time.Now()
	a := m.agentApprovals[want.ID]
	if !validHostedProductionDecision(a, want, binding, now) || !m.hasKeyLocked(a.KeyID) {
		return nil, ErrNotFound
	}
	opts.hosted = &hostedWorkflowResumePin{orgID: want.OrgID, reviewID: review}
	_, record, _, err := m.resumeWorkflowRunLocked(opts, false)
	if err != nil {
		return nil, err
	}
	a.Status, a.ConsumedAt = api.AgentApprovalConsumed, now
	m.agentApprovals[a.ID] = a
	return record, nil
}

func (p *hostedWorkflowResumePin) check(run WorkflowRun, steps map[string]WorkflowStep, reopened []string) error {
	preserved := slices.DeleteFunc(sortedWorkflowStepNames(steps), func(name string) bool {
		return slices.Contains(reopened, name)
	})
	if HostedWorkflowReviewID(run, reopened, preserved) != p.reviewID {
		return ErrWorkflowResumeConflict
	}
	return nil
}

func lockHostedWorkflowApp(ctx context.Context, tx pgx.Tx, opts WorkflowResumeOptions) error {
	var id string
	err := tx.QueryRow(ctx, `SELECT a.id::text FROM apps a
		WHERE a.id=$1::uuid AND a.account_id=$2::uuid AND (a.org_id IS NULL OR a.org_id=$3::uuid)
		  AND a.status='active' AND a.preview_of_slug IS NULL
		  AND NOT EXISTS (SELECT 1 FROM scenario_test_action_policies p WHERE p.app_id=a.id)
		FOR SHARE OF a`, opts.AppID, opts.AccountID, opts.hosted.orgID).Scan(&id)
	return mapErr(err)
}

func hostedWorkflowDefaultDeployment(ctx context.Context, tx pgx.Tx, run WorkflowRun) error {
	if run.PlatformTenantID != "" || run.DeploymentID == "" {
		return ErrWorkflowRunNotFound
	}
	var id string
	err := tx.QueryRow(ctx, `SELECT id::text FROM deployments
		WHERE id=$1::uuid AND app_id=$2::uuid AND scope='default' AND deleted_at IS NULL FOR SHARE`,
		run.DeploymentID, run.AppID).Scan(&id)
	return mapErr(err)
}
