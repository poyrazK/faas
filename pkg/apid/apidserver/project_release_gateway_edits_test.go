package apidserver

import (
	"strconv"
	"testing"
	"time"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/state"
)

func TestProjectReleaseGatewayPageMarksPrunedHistoryAndKeepsCursor(t *testing.T) {
	now := time.Unix(1800000000, 0).UTC()
	diff := api.ProjectReleaseActivationDiff{
		AgainstActivation: &api.ProjectReleaseActivation{RecordedAt: now.Add(-state.EdgeRuleChangeLogRetention - time.Hour)},
		Membership:        api.ProjectActivationMembershipComplete,
		ImpactTimeline:    &api.ProjectReleaseImpactTimeline{BaselineMembership: api.ProjectReleaseImpactComplete},
	}
	var edits []state.EdgeRuleChange
	for i := api.ProjectActivationInterveningPageSize + 1; i > 0; i-- {
		edits = append(edits, state.EdgeRuleChange{ID: int64(i), AppID: "app", CreatedAt: now})
	}
	page := api.ProjectReleaseGatewayEditPage{Coverage: api.ProjectReleaseImpactComplete}
	fillProjectGatewayEditPage(&page, edits, map[string]string{"app": "api"}, diff, now)
	if page.Coverage != api.ProjectReleaseImpactPartial || page.RetentionCutoff == nil ||
		!page.RetentionCutoff.Equal(now.Add(-state.EdgeRuleChangeLogRetention)) || len(page.Items) != api.ProjectActivationInterveningPageSize {
		t.Fatalf("gateway page = %+v", page)
	}
	key, id, err := parseProjectGatewayCursor(page.NextBefore)
	if err != nil || !key.CreatedAt.Equal(now) || strconv.FormatInt(id, 10) != page.Items[len(page.Items)-1].ID {
		t.Fatalf("gateway cursor = %v %d %v", key, id, err)
	}
}
