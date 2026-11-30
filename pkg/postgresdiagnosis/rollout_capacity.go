package postgresdiagnosis

import (
	"context"
	"encoding/hex"
	"slices"
	"strings"
	"time"

	"github.com/onebox-faas/faas/pkg/api"
)

type RolloutCandidate struct {
	ImageDigest  string `json:"image_digest,omitempty"`
	SourceSHA256 string `json:"source_sha256,omitempty"`
	CommitSHA    string `json:"commit_sha,omitempty"`
}

func NewRolloutCandidate(image, sourceSHA256, commitSHA string) RolloutCandidate {
	if image != "" {
		digest, _ := api.DeploymentImageDigest(image)
		return RolloutCandidate{ImageDigest: strings.TrimPrefix(digest, "@")}
	}
	if len(sourceSHA256) != 64 {
		return RolloutCandidate{}
	}
	if _, err := hex.DecodeString(sourceSHA256); err != nil {
		return RolloutCandidate{}
	}
	return RolloutCandidate{SourceSHA256: sourceSHA256, CommitSHA: commitSHA}
}

type RolloutCapacityPreview struct {
	CapacityFindings
	App                 string           `json:"app"`
	AppID               string           `json:"app_id,omitempty"`
	Scope               string           `json:"scope"`
	EnvironmentID       string           `json:"environment_id,omitempty"`
	Candidate           RolloutCandidate `json:"candidate"`
	ServingDeploymentID string           `json:"serving_deployment_id,omitempty"`
	Basis               string           `json:"basis"`
	ExtraInstances      int64            `json:"extra_instances,omitempty"`
	PoolMax             int64            `json:"pool_max,omitempty"`
}

// ReadRolloutCapacity estimates the extra connections during request-mode
// overlap. The caller supplies the app identity and the candidate pinned by
// the preview. A nil review requests a fresh release review.
func ReadRolloutCapacity(ctx context.Context, client *api.Client, target IncidentTarget, review *api.AppReleaseReview, candidate RolloutCandidate, poolMax int64) *RolloutCapacityPreview {
	out := &RolloutCapacityPreview{
		App: target.App, AppID: target.AppID, Scope: target.Scope, EnvironmentID: target.EnvironmentID,
		Candidate: candidate, Basis: "rollout_overlap", PoolMax: poolMax,
		CapacityFindings: CapacityFindings{Status: "unknown"},
	}
	if target.AppID == "" || target.Scope != api.DefaultEnvScope && (target.ProjectID == "" || target.EnvironmentID == "") {
		out.Code, out.Detail, out.NextAction = "rollout_scope_unverified", "The existing app and environment could not be verified.", "review_deploy_target"
		return out
	}
	ctx, cancel := context.WithTimeout(ctx, api.DataAPIConnectionBudgetReadTimeout)
	defer cancel()
	databases, unavailable := readBoundCapacityDatabases(ctx, client, target)
	if unavailable.Code != "" {
		out.CapacityFindings = unavailable
		return out
	}
	if len(databases) == 0 {
		return nil
	}
	if candidate.ImageDigest == "" && candidate.SourceSHA256 == "" {
		out.Code, out.Detail, out.NextAction = "rollout_candidate_unpinned", "Use an immutable image or a prepared source archive to estimate rollout capacity.", "pin_deploy_candidate"
		return out
	}
	if review == nil {
		observed, err := ReadReleaseReview(ctx, client, target.App, target.Scope)
		if err == nil {
			review = &observed
		}
	}
	if review == nil || !releaseReviewMatchesTarget(*review, target) || len(review.ServingDeploymentIDs) != 1 ||
		review.LatestDeploymentID == "" || review.LatestDeploymentID != review.ServingDeploymentIDs[0] {
		out.Code, out.Detail, out.NextAction = "rollout_baseline_unverified", "A single serving release with no newer candidate is needed to estimate additional overlap.", "review_serving_release"
		return out
	}
	out.ServingDeploymentID = review.ServingDeploymentIDs[0]
	out.ExtraInstances = api.RolloutConcurrencyGrant
	scenario, err := NewCapacityScenario(out.ExtraInstances, poolMax)
	if err != nil {
		out.Code, out.Detail, out.NextAction = "postgres_pool_max_unknown", "Supply the candidate's total pool cap per replica for each bound database.", "provide_postgres_pool_max"
		return out
	}

	findings := make([]CapacityPlan, 0, len(databases))
	for _, item := range databases {
		findings = append(findings, readBoundCapacityFinding(ctx, client, target, scenario, item, readRolloutCapacityPlan))
	}
	if slices.ContainsFunc(findings, func(p CapacityPlan) bool { return p.ProjectedConnections != nil }) {
		fresh, err := ReadReleaseReview(ctx, client, target.App, target.Scope)
		if err != nil || !releaseReviewMatchesTarget(fresh, target) || fresh.ConfigurationHash != review.ConfigurationHash ||
			fresh.WorkloadRevision != review.WorkloadRevision || fresh.WorkloadConfigHash != review.WorkloadConfigHash ||
			fresh.LatestDeploymentID != review.LatestDeploymentID || !slices.Equal(fresh.ServingDeploymentIDs, review.ServingDeploymentIDs) {
			out.Code, out.Detail, out.NextAction = "rollout_baseline_changed", "The release or configuration changed during the capacity check.", "refresh_deploy_preview"
			return out
		}
	}
	out.CapacityFindings = summarizeCapacityFindings("rollout", findings)
	return out
}

func releaseReviewMatchesTarget(review api.AppReleaseReview, target IncidentTarget) bool {
	return review.AppID == target.AppID && Scope(review.Scope) == target.Scope && review.ProjectID == target.ProjectID &&
		review.EnvironmentID == target.EnvironmentID && len(review.ConfigurationHash) == 64
}

func readRolloutCapacityPlan(ctx context.Context, client *api.Client, target IncidentTarget, scenario CapacityScenario) (CapacityPlan, error) {
	budget, scopeVerified := readCapacityBudget(ctx, client, target)
	now := time.Now().UTC()
	snapshot := projectIncidentConnectionBudget(target.DatabaseID, budget, scopeVerified, now)
	if snapshot.HeadroomConnections != nil && (budget.Inventory.OverlapConsumers != 0 || budget.Enforced) {
		// The database-wide snapshot cannot attribute existing overlap to a
		// release. Reservations likewise do not expose remaining rollout demand.
		snapshot.HeadroomConnections = nil
		snapshot.Status, snapshot.Code, snapshot.NextAction = "unknown", "rollout_overlap_unverified", "review_rollout_overlap"
	}
	finding, err := assessCapacityPlan(target, scenario, budget.DatabaseName, snapshot, now)
	if finding.Code == "rollout_overlap_unverified" {
		finding.Detail = "The database budget does not establish how much rollout overlap is already counted."
	}
	return finding, err
}
