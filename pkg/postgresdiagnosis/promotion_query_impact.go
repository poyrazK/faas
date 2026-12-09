package postgresdiagnosis

import (
	"cmp"
	"context"
	"slices"
	"time"

	"github.com/google/uuid"
	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/dbqueryinsights"
)

const promotionQueryWindow = api.PostgresPromotionQueryWindow

const LatestPromotion = "latest"

func PromotionSelector(value string) (string, error) {
	if value == LatestPromotion {
		return value, nil
	}
	id, err := uuid.Parse(value)
	if err != nil || id == uuid.Nil {
		return "", api.ErrValidation("promotion must be a promotion UUID or latest")
	}
	return id.String(), nil
}

type PromotionQueryImpact api.PostgresPromotionQueryImpact

func (r PromotionQueryImpact) insufficient(code, action string) *PromotionQueryImpact {
	r.Status, r.Code, r.NextAction = "insufficient_evidence", code, action
	return &r
}

// ReadPromotionQueryImpact resolves a promotion for the already-selected app
// and binding. It reads retained statistics and does not run queries on the database.
func ReadPromotionQueryImpact(ctx context.Context, client *api.Client, target IncidentTarget, promotionID string, now time.Time) *PromotionQueryImpact {
	out := PromotionQueryImpact{Scope: "database_wide"}
	if promotionID != LatestPromotion {
		out.PromotionID = promotionID
	}
	if target.ProjectID == "" || target.Scope == api.DefaultEnvScope || !api.ValidProjectEnvironmentSlug(target.Scope) {
		return out.insufficient("promotion_scope_unavailable", "Select a project app and the promotion's named destination environment.")
	}
	projects, err := client.ListProjects(ctx)
	if err != nil {
		return out.insufficient("promotion_unavailable", "Check access to the selected app's project and promotion.")
	}
	index := slices.IndexFunc(projects, func(project api.ProjectSummaryResponse) bool { return project.ID == target.ProjectID })
	if index < 0 || !api.ValidProjectSlug(projects[index].Slug) {
		return out.insufficient("promotion_unavailable", "Check access to the selected app's project and promotion.")
	}
	project := projects[index].Slug
	if promotionID == LatestPromotion {
		promotion, unavailable := ResolveLatestPromotion(ctx, client, target, project)
		if unavailable != nil {
			return unavailable
		}
		return ComparePromotionQueryImpact(ctx, client, target, promotion, now)
	}
	promotion, err := client.GetProjectEnvironmentPromotionStatus(ctx, project, target.Scope, promotionID)
	if err != nil || promotion.PromotionID != promotionID || promotion.ProjectSlug != project || promotion.ToEnvironment != target.Scope {
		return out.insufficient("promotion_unavailable", "Use a promotion ID from the selected project and destination environment.")
	}
	return ComparePromotionQueryImpact(ctx, client, target, promotion, now)
}

// PromotionQueryEvidenceReader provides release metadata and retained query intervals.
type PromotionQueryEvidenceReader interface {
	GetProjectReleaseSet(context.Context, string, string, string) (api.ProjectReleaseSetResponse, error)
	GetActiveProjectReleaseSet(context.Context, string, string) (api.ProjectReleaseSetResponse, error)
	ListProjectReleaseSets(context.Context, string, string, string, int) (api.ProjectReleaseSetListResponse, error)
	GetManagedPostgresQueryInsightsBetween(context.Context, string, string, time.Time, time.Time) (api.ManagedPostgresQueryInsights, error)
}

// ComparePromotionQueryImpact reads the query windows for a promotion that the
// caller has already authorized and matched to the target's project and scope.
func ComparePromotionQueryImpact(ctx context.Context, client PromotionQueryEvidenceReader, target IncidentTarget, promotion api.ProjectEnvironmentPromotionStatusResponse, now time.Time) *PromotionQueryImpact {
	out := PromotionQueryImpact{Scope: "database_wide", PromotionID: promotion.PromotionID}
	if saved := promotion.PostgresQueryCapture; saved != nil && saved.DatabaseID == target.DatabaseID && saved.AppID == target.AppID &&
		(saved.EnvironmentID == target.EnvironmentID || target.EnvironmentID == "") && saved.PromotionID == promotion.PromotionID {
		if saved.Result != nil {
			out = PromotionQueryImpact(*saved.Result)
			out.Capture = &saved.PostgresPromotionQueryCaptureMetadata
			return &out
		}
		out.Capture = &saved.PostgresPromotionQueryCaptureMetadata
		out.PreviousReleaseID, out.TargetReleaseID = saved.PreviousReleaseID, saved.TargetReleaseID
		retry := saved.ReadyAt
		if !now.Before(retry) {
			retry = now.Add(time.Minute)
		}
		out.RetryAt = &retry
		return out.insufficient("capture_pending", "Retry this promotion after the scheduled capture.")
	}
	project := promotion.ProjectSlug
	if promotion.RollbackStatus != "" || promotion.RollbackStartedAt != "" {
		return out.insufficient("promotion_rolled_back", "Inspect the promotion and its rollback before comparing query performance.")
	}
	if promotion.Status != "succeeded" || promotion.VerificationStatus != "verified" || promotion.ReleaseGraph == nil {
		return out.insufficient("cutover_unverified", "Wait for a verified promotion with a recorded target release.")
	}
	graph := promotion.ReleaseGraph
	if !queryImpactReleaseID(graph.PreviousTargetReleaseSetID) || !queryImpactReleaseID(graph.TargetReleaseSetID) ||
		graph.PreviousTargetReleaseSetID == graph.TargetReleaseSetID || graph.RestoredTargetReleaseSetID != "" {
		return out.insufficient("cutover_unverified", "Select a verified promotion with distinct previous and target release graphs.")
	}
	out.PreviousReleaseID, out.TargetReleaseID = graph.PreviousTargetReleaseSetID, graph.TargetReleaseSetID
	previous, err := client.GetProjectReleaseSet(ctx, project, target.Scope, out.PreviousReleaseID)
	if err != nil {
		return out.insufficient("release_history_unavailable", "Confirm access to the previous serving release graph and retry.")
	}
	if !impactReleaseMatches(previous, target, out.PreviousReleaseID) || previous.Active || previous.ExpiresAt == nil || previous.TTLSeconds <= 0 {
		return out.insufficient("cutover_unverified", "The previous serving release's retirement could not be verified.")
	}
	active, err := client.GetActiveProjectReleaseSet(ctx, project, target.Scope)
	if err != nil {
		return out.insufficient("release_history_unavailable", "Confirm access to the serving release graph and retry.")
	}
	if !active.Active || active.ID != out.TargetReleaseID {
		return out.insufficient("release_changed_again", "Use the promotion for the active target release.")
	}
	confirmed, completionErr := time.Parse(time.RFC3339Nano, promotion.CompletedAt)
	created, creationErr := time.Parse(time.RFC3339Nano, promotion.CreatedAt)
	// Release retirement sets expires_at to the routing transition time plus
	// that release's rollback TTL. Verification completes after publication.
	cutover := previous.ExpiresAt.Add(-time.Duration(previous.TTLSeconds) * time.Second).UTC()
	if !impactReleaseMatches(active, target, out.TargetReleaseID) || completionErr != nil || creationErr != nil ||
		active.CreatedAt.Before(created) || cutover.Before(active.CreatedAt) || confirmed.Before(cutover) {
		return out.insufficient("cutover_unverified", "The release records could not establish a verified cutover interval.")
	}

	out.CutoverAt = &cutover
	out.Before = &IncidentWindow{Start: cutover.Add(-promotionQueryWindow), End: cutover}
	out.After = &IncidentWindow{Start: confirmed, End: confirmed.Add(promotionQueryWindow)}
	switch {
	case out.Before.Start.Before(now.Add(-dbqueryinsights.Retention)):
		return out.insufficient("history_expired", "Select a recent promotion with both query windows inside retained history.")
	case previous.CreatedAt.After(out.Before.Start):
		return out.insufficient("release_changed_before_cutover", "The previous release is too recent for the full baseline window.")
	case now.Before(out.After.End):
		out.RetryAt = &out.After.End
		return out.insufficient("waiting_for_samples", "Retry after the post-verification window ends.")
	}
	if code := readQueryImpactReleaseHistory(ctx, client, project, target, out); code != "" {
		return out.insufficient(code, "Use a promotion with a continuous baseline and follow-up window.")
	}

	before, err := client.GetManagedPostgresQueryInsightsBetween(ctx, target.Organization, target.DatabaseID, out.Before.Start, out.Before.End)
	if err != nil || !queryReportMatchesWindow(before, target.DatabaseID, *out.Before) {
		return out.insufficient("query_window_unavailable", "Verify access to retained Query Insights and retry.")
	}
	after, err := client.GetManagedPostgresQueryInsightsBetween(ctx, target.Organization, target.DatabaseID, out.After.Start, out.After.End)
	if err != nil || !queryReportMatchesWindow(after, target.DatabaseID, *out.After) {
		return out.insufficient("query_window_unavailable", "Verify access to retained Query Insights and retry.")
	}
	current, err := client.GetActiveProjectReleaseSet(ctx, project, target.Scope)
	if err != nil {
		return out.insufficient("release_history_unavailable", "Confirm access to the serving release graph and retry.")
	}
	if !current.Active || !impactReleaseMatches(current, target, out.TargetReleaseID) {
		return out.insufficient("release_changed_again", "The serving release changed during query comparison.")
	}

	comparison, err := CompareQueryInsights(before, after)
	if err != nil {
		return out.insufficient("query_window_unavailable", "Retry once complete query observations are available.")
	}
	out.Comparison = &comparison
	if comparison.Verdict != "compared" {
		return out.insufficient(comparison.Code, comparison.NextStep)
	}
	slices.SortStableFunc(comparison.Queries, func(a, b QueryComparisonRow) int {
		aCompared, bCompared := a.Verdict != "insufficient_evidence", b.Verdict != "insufficient_evidence"
		switch {
		case aCompared && bCompared:
			return cmp.Compare(b.After.ExecutionMSPerMinute-b.Before.ExecutionMSPerMinute,
				a.After.ExecutionMSPerMinute-a.Before.ExecutionMSPerMinute)
		case aCompared:
			return -1
		case bCompared:
			return 1
		default:
			return 0
		}
	})
	out.Status, out.Code = "compared", "promotion_query_windows_compared"
	return &out
}

func queryImpactReleaseID(id string) bool {
	parsed, err := uuid.Parse(id)
	return err == nil && parsed != uuid.Nil && parsed.String() == id
}

func impactReleaseMatches(release api.ProjectReleaseSetResponse, target IncidentTarget, id string) bool {
	return release.ID == id && release.ProjectID == target.ProjectID && release.Environment == target.Scope &&
		!release.CreatedAt.IsZero() && slices.ContainsFunc(release.Members, func(member api.ProjectReleaseSetMemberResponse) bool {
		return member.AppID == target.AppID && member.DeploymentID != ""
	})
}

func queryReportMatchesWindow(report api.ManagedPostgresQueryInsights, databaseID string, window IncidentWindow) bool {
	return report.DatabaseID == databaseID && report.Since.Equal(window.Start) && report.Until != nil &&
		report.Until.Equal(window.End) && report.ObservedBoots != nil
}

func readQueryImpactReleaseHistory(ctx context.Context, client PromotionQueryEvidenceReader, project string, target IncidentTarget, impact PromotionQueryImpact) string {
	seen := map[string]bool{}
	var cursor string
	for {
		page, err := client.ListProjectReleaseSets(ctx, project, target.Scope, cursor, api.ProjectReleaseSetPageMax)
		if err != nil {
			return "release_history_unavailable"
		}
		for _, release := range page.Items {
			if release.ProjectID != target.ProjectID || release.Environment != target.Scope || release.CreatedAt.IsZero() {
				return "release_history_unavailable"
			}
			if release.CreatedAt.Before(impact.Before.Start) {
				return ""
			}
			if release.ID == impact.PreviousReleaseID || release.ID == impact.TargetReleaseID || !release.CreatedAt.Before(impact.After.End) {
				continue
			}
			if release.CreatedAt.Before(*impact.CutoverAt) {
				return "release_changed_before_cutover"
			}
			return "release_changed_again"
		}
		if page.NextBefore == "" {
			return ""
		}
		if len(page.Items) == 0 || seen[page.NextBefore] {
			return "release_history_unavailable"
		}
		seen[page.NextBefore] = true
		cursor = page.NextBefore
	}
}
