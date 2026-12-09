package state

import (
	"context"
	"encoding/json"
	"fmt"
	"strconv"
	"strings"
	"time"

	"github.com/google/uuid"
	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/state/sqlc"
)

const gitHubProductionCheckPrefix = "gregale/production-verification/"

type GitHubProductionCheckReader interface {
	ReadGitHubProductionCheck(context.Context, string) (GitHubProductionCheck, error)
}

// GitHubProductionCheck includes the bound publishing target and the status
// rendered by read-only release surfaces.
type GitHubProductionCheck struct {
	api.ReleaseGitHubProductionCheck
	DeploymentID      string
	AccountID         string
	AppSlug           string
	Revision          int
	CommitSHA         string
	Repository        string
	InstallationID    int64
	AttemptID         string
	Proof             *api.PromotionServingVerification
	ComparisonPath    string
	InvestigationPath string
}

func (c GitHubProductionCheck) Key() string { return gitHubProductionCheckPrefix + c.DeploymentID }

type gitHubProductionCheckSource struct {
	status, rollout, servingID, predecessorID string
	step, steps, traffic                      int
	newer                                     bool
	acceptedAt                                *time.Time
	proof                                     json.RawMessage
	decision                                  json.RawMessage
	comparison                                *api.ReleaseComparisonEvidence
}

func (s *PgStore) ReadGitHubProductionCheck(ctx context.Context, deploymentID string) (GitHubProductionCheck, error) {
	return ReadGitHubProductionCheck(ctx, s.pool, deploymentID)
}

// ReadGitHubProductionCheck takes one database snapshot of the release, its
// current traffic and any retained gateway proof. The publisher passes its
// transaction to this reader after taking its per-deployment lock.
func ReadGitHubProductionCheck(ctx context.Context, db sqlc.DBTX, deploymentID string) (GitHubProductionCheck, error) {
	id, err := uuid.Parse(deploymentID)
	if err != nil {
		return GitHubProductionCheck{}, ErrNotFound
	}
	out := GitHubProductionCheck{DeploymentID: id.String()}
	row, err := sqlc.New().ReadGitHubProductionCheckSnapshot(ctx, db, sqlc.ReadGitHubProductionCheckSnapshotParams{
		DeploymentID: mustPgUUID(out.DeploymentID), CheckName: out.Key(),
	})
	if err != nil {
		return GitHubProductionCheck{}, mapErr(err)
	}
	out.AccountID, out.AppSlug, out.Repository = row.AccountID, row.Slug, row.GithubRepoFullName.String
	out.InstallationID, out.CommitSHA, out.Revision = row.GithubInstallationID.Int64, row.CommitSha.String, int(row.Revision)
	out.AttemptID = row.AttemptID
	source := gitHubProductionCheckSource{
		status: row.Status, rollout: row.RolloutState, servingID: row.ServingDeploymentID, predecessorID: row.StagedPredecessorID,
		step: int(row.CanaryStep), steps: int(row.CanaryTotalSteps), traffic: int(row.TrafficPercent), newer: row.NewerExists,
		proof: row.ProductionProof, decision: row.RolloutDecision,
	}
	if row.AcceptedAt.Valid {
		source.acceptedAt = &row.AcceptedAt.Time
	}
	if row.AcceptedAt.Valid && (len(row.IncidentRepairCheck) > 0 || row.SavedPreviewAbortedAt.Valid) {
		var check IncidentRepairCheck
		var verification api.PromotionServingVerifications
		if json.Unmarshal(row.ServingVerification, &verification) == nil {
			if row.SavedPreviewAbortedAt.Valid {
				check.StagedPreviewCheckID, check.Path = verification.StagedPreviewCheckID, row.ProductionCheckPath
			} else if json.Unmarshal(row.IncidentRepairCheck, &check) != nil {
				check = IncidentRepairCheck{}
			}
			deployment := Deployment{ID: out.DeploymentID, AppID: row.AppID, Status: DeploymentStatus(row.Status),
				RolloutState: row.RolloutState, RolloutDecision: row.RolloutDecision, TrafficPercent: int(row.TrafficPercent),
				CanaryStep: int(row.CanaryStep), CanaryTotalSteps: int(row.CanaryTotalSteps)}
			if row.RolloutCompletedAt.Valid {
				deployment.RolloutCompletedAt = &row.RolloutCompletedAt.Time
			}
			if row.RolloutAbortedAt.Valid {
				deployment.RolloutAbortedAt = &row.RolloutAbortedAt.Time
			}
			if row.SavedPreviewAbortedAt.Valid {
				deployment.RolloutState = "aborted"
				deployment.RolloutAbortedAt = &row.SavedPreviewAbortedAt.Time
			}
			receipt := api.DeploymentPromotionReceipt{AppID: row.AppID, Scope: api.DefaultEnvScope, AttemptID: row.AttemptID,
				DeploymentID: out.DeploymentID, ExpectedServingDeploymentID: row.AcceptedPredecessorID,
				AcceptedAt: row.AcceptedAt.Time, ServingVerification: &verification}
			if check.Target.FromComparison != "" || check.StagedPreviewCheckID != "" {
				source.comparison = ProjectComparisonRelease(deployment, receipt, check, row.ServingDeploymentID)
			}
			if source.comparison != nil {
				out.ComparisonPath = source.comparison.Path
				if row.SavedPreviewAbortedAt.Valid && source.comparison.Status == api.ReleaseGitHubCheckAborted &&
					source.comparison.Rollout != nil && source.comparison.Rollout.Check != nil &&
					source.comparison.Rollout.Check.Status == api.PromotionServingFailed {
					failure := source.comparison.Rollout.Check.Candidate
					if failure.HTTPStatus >= 500 && failure.HTTPStatus <= 599 && !failure.CheckedAt.After(row.SavedPreviewAbortedAt.Time) {
						out.InvestigationPath = api.ProductionRolloutAttemptPath(out.AppSlug, out.AttemptID)
					}
				}
			}
		}
	}
	if !api.ValidAgentRepository(out.Repository) || !api.ValidSourceConfigurationCommit(out.CommitSHA) {
		return GitHubProductionCheck{}, ErrNotFound
	}
	out.ReleaseGitHubProductionCheck = source.project(out.DeploymentID)
	if row.WorkflowOptedIn {
		delivery := &api.ReleaseGitHubWorkflowDelivery{EventID: api.GitHubTaskProductionVerified + ":" + out.DeploymentID}
		switch {
		case row.ProductionWorkflowDeliveredAt.Valid:
			delivery.Status, delivery.DeliveredAt = "delivered", &row.ProductionWorkflowDeliveredAt.Time
			smoke := &api.ReleaseGitHubProductionSmoke{Status: api.GitHubProductionSmokeAwaitingRun}
			if len(row.Attempts) > 0 {
				if err := json.Unmarshal(row.Attempts, &smoke.Attempts); err != nil {
					return GitHubProductionCheck{}, err
				}
				for i := range smoke.Attempts {
					attempt := &smoke.Attempts[i]
					attempt.RunID = strconv.FormatInt(row.WorkflowRunID, 10)
					attempt.JobURL = fmt.Sprintf("https://github.com/%s/runs/%s/jobs/%s", out.Repository, attempt.RunID, attempt.JobID)
				}
				if len(smoke.Attempts) > 0 {
					smoke.Status = smoke.Attempts[0].Status
				}
			}
			delivery.Smoke = smoke
		case out.Status == api.ReleaseGitHubCheckVerified:
			delivery.Status = "pending"
			if row.OutboxStatus == "dead" {
				delivery.Status = "failed"
			}
		case out.Status == api.ReleaseGitHubCheckAborted || out.Status == api.ReleaseGitHubCheckFailed || out.Status == api.ReleaseGitHubCheckSuperseded:
			delivery.Status = "suppressed"
		default:
			delivery.Status = "waiting_for_verification"
		}
		if !row.ProductionWorkflowDeliveredAt.Valid {
			if proof := source.retainedProof(out.DeploymentID); proof != nil && proof.Status == api.PromotionServingVerified && proof.VerifiesExpectedDeployment() {
				out.Proof = proof
			}
		}
		out.WorkflowDelivery = delivery
	}
	if row.CheckRunID > 0 {
		out.URL = fmt.Sprintf("https://github.com/%s/runs/%d", out.Repository, row.CheckRunID)
	}
	return out, nil
}

func (s gitHubProductionCheckSource) project(id string) api.ReleaseGitHubProductionCheck {
	var out api.ReleaseGitHubProductionCheck
	if s.comparison != nil {
		out.Status, out.Message = s.comparison.Status, s.comparison.Message
		return out
	}
	switch {
	case s.rollout == "aborted":
		out.Status, out.Message = api.ReleaseGitHubCheckAborted, "Canary rollout aborted."
		predecessorID := s.predecessorID
		var decision api.RolloutDecision
		if json.Unmarshal(s.decision, &decision) == nil && decision.Kind == api.RolloutDecisionAbort && decision.Validate() == nil {
			reason := strings.ReplaceAll(strings.TrimPrefix(decision.Rule, "abort_"), "_", " ")
			if decision.Rule == api.RolloutRuleAbort5xx {
				reason = "HTTP 5xx regression"
			}
			out.Message += " Reason: " + reason + "."
			if decision.StableDeploymentID != "" {
				predecessorID = decision.StableDeploymentID
			}
		}
		if previous, err := uuid.Parse(predecessorID); err == nil && previous.String() == s.servingID {
			out.Message += fmt.Sprintf(" Restored predecessor %s is receiving 100%% of traffic.", previous)
		}
	case s.status == string(DeployFailed):
		out.Status, out.Message = api.ReleaseGitHubCheckFailed, "Release failed before production verification."
	case s.status == string(DeploySuperseded), s.status == string(DeployCancelled), s.traffic == 0 && (s.newer || s.acceptedAt != nil):
		out.Status, out.Message = api.ReleaseGitHubCheckSuperseded, "Release is no longer the production candidate."
	case s.status != string(DeployLive):
		out.Status, out.Message = api.ReleaseGitHubCheckBuilding, "Preparing the production release."
	case s.traffic == 0:
		out.Status, out.Message = api.ReleaseGitHubCheckStaged, "Release is staged at 0% traffic."
	case s.traffic < 100 && s.rollout == "complete" && s.acceptedAt != nil:
		out.Status, out.Message = api.ReleaseGitHubCheckSuperseded, "Production traffic is shared with another release."
	case s.traffic < 100:
		out.Status, out.Message = api.ReleaseGitHubCheckRollingOut, fmt.Sprintf("Release is receiving %d%% of production traffic.", s.traffic)
		if s.steps > 0 {
			out.Message += fmt.Sprintf(" Canary step %d of %d.", min(s.step+1, s.steps), s.steps)
		}
	default:
		out.Status, out.Message = api.ReleaseGitHubCheckVerifying, "Release is at 100% traffic. Waiting for the canonical production response."
		proof := s.exactProof(id)
		if proof != nil && proof.Status == api.PromotionServingVerified && proof.VerifiesExpectedDeployment() {
			out.Status, out.Message = api.ReleaseGitHubCheckVerified, fmt.Sprintf("Production responded with HTTP %d from deployment %s.", proof.HTTPStatus, id)
		} else if proof != nil && proof.Status == api.PromotionServingFailed && proof.HTTPStatus >= 100 && proof.HTTPStatus <= 599 && !proof.VerifiesExpectedDeployment() {
			out.Status, out.Message = api.ReleaseGitHubCheckFailed, fmt.Sprintf("Deployment %s returned HTTP %d at the canonical production URL.", id, proof.HTTPStatus)
		}
	}
	return out
}

func (s gitHubProductionCheckSource) exactProof(deploymentID string) *api.PromotionServingVerification {
	if deploymentID != s.servingID {
		return nil
	}
	return s.retainedProof(deploymentID)
}

func (s gitHubProductionCheckSource) retainedProof(deploymentID string) *api.PromotionServingVerification {
	if s.comparison != nil {
		return s.comparison.Verification
	}
	if s.acceptedAt == nil {
		return nil
	}
	var proof api.PromotionServingVerification
	if json.Unmarshal(s.proof, &proof) != nil || proof.CheckedAt.IsZero() || proof.CheckedAt.Before(*s.acceptedAt) ||
		!proof.MatchesExpectedDeployment(deploymentID) || !proof.MatchesExpectedDeployment(proof.ObservedDeploymentID) {
		return nil
	}
	return &proof
}

var _ GitHubProductionCheckReader = (*PgStore)(nil)
