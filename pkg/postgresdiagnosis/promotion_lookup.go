package postgresdiagnosis

import (
	"context"
	"time"

	"github.com/onebox-faas/faas/pkg/api"
)

const (
	promotionLookupPageSize = 10
	promotionLookupMaxPages = 2
)

// ResolveLatestPromotion finds the verified promotion for the serving graph in
// an already authorized destination. Callers with consent restrictions must
// authorize its source before exposing the result or reading the query windows.
func ResolveLatestPromotion(ctx context.Context, client *api.Client, target IncidentTarget, project string) (api.ProjectEnvironmentPromotionStatusResponse, *PromotionQueryImpact) {
	ctx, cancel := context.WithTimeout(ctx, 5*time.Second)
	defer cancel()
	var empty api.ProjectEnvironmentPromotionStatusResponse
	out := PromotionQueryImpact{Scope: "database_wide"}
	active, err := client.GetActiveProjectReleaseSet(ctx, project, target.Scope)
	if err != nil || !active.Active || !queryImpactReleaseID(active.ID) || !impactReleaseMatches(active, target, active.ID) {
		return empty, out.insufficient("release_history_unavailable", "Confirm access to the serving release for the selected app and environment.")
	}
	incomplete := out.insufficient("promotion_lookup_incomplete", "Retry the lookup or supply the exact promotion UUID for the serving release.")
	var cursor string
	for range promotionLookupMaxPages {
		page, err := client.ListProjectEnvironmentPromotions(ctx, project, target.Scope, cursor, promotionLookupPageSize, "", "succeeded")
		if err != nil || page.Items == nil || len(page.Items) > promotionLookupPageSize {
			return empty, incomplete
		}
		for _, row := range page.Items {
			if row.ProjectSlug != project || row.ToEnvironment != target.Scope || !queryImpactReleaseID(row.PromotionID) {
				return empty, incomplete
			}
			if row.Status != "succeeded" || row.VerificationStatus != "verified" || row.RollbackStatus != "" {
				continue
			}
			promotion, err := client.GetProjectEnvironmentPromotionStatus(ctx, project, target.Scope, row.PromotionID)
			if err != nil || promotion.PromotionID != row.PromotionID || promotion.ProjectSlug != project ||
				promotion.ToEnvironment != target.Scope || promotion.FromEnvironment != row.FromEnvironment {
				return empty, incomplete
			}
			if promotion.Status == "succeeded" && promotion.VerificationStatus == "verified" && promotion.RollbackStatus == "" &&
				promotion.RollbackStartedAt == "" && promotion.ReleaseGraph != nil && promotion.ReleaseGraph.RestoredTargetReleaseSetID == "" &&
				promotion.ReleaseGraph.TargetReleaseSetID == active.ID {
				// Exact UUID reads can use historical evidence. A latest
				// lookup still has to return the currently serving graph.
				if promotion.PostgresQueryCapture != nil {
					current, err := client.GetActiveProjectReleaseSet(ctx, project, target.Scope)
					if err != nil {
						return empty, incomplete
					}
					if !current.Active || !impactReleaseMatches(current, target, active.ID) {
						return empty, out.insufficient("release_changed_again", "Rerun the report for the current serving release.")
					}
				}
				return promotion, nil
			}
		}
		if page.NextBefore == "" {
			current, err := client.GetActiveProjectReleaseSet(ctx, project, target.Scope)
			if err != nil {
				return empty, incomplete
			}
			if !current.Active || !impactReleaseMatches(current, target, active.ID) {
				return empty, out.insufficient("release_changed_again", "Rerun the report for the current serving release.")
			}
			return empty, out.insufficient("promotion_not_found", "Inspect the serving release for a verified environment promotion.")
		}
		if page.NextBefore == cursor || len(page.Items) == 0 {
			return empty, incomplete
		}
		cursor = page.NextBefore
	}
	return empty, incomplete
}
