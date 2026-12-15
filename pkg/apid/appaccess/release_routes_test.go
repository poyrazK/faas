package appaccess

import (
	"net/http"
	"testing"

	"github.com/onebox-faas/faas/pkg/state"
)

func TestCompanyReleaseRoutesFollowRoles(t *testing.T) {
	for _, tc := range []struct {
		role    state.OrgRole
		pattern string
		allowed bool
	}{
		{state.OrgRoleViewer, "GET /v1/apps/{slug}/release-automation", true},
		{state.OrgRoleDeveloper, "PUT /v1/apps/{slug}/deployment-promotions/{attempt_id}/replays/{run}", true},
		{state.OrgRoleViewer, "PUT /v1/apps/{slug}/deployment-promotions/{attempt_id}/replays/{run}", false},
		{state.OrgRoleDeveloper, "PUT /v1/apps/{slug}/deployment-check-policy", false},
		{state.OrgRoleAdmin, "PUT /v1/apps/{slug}/deployment-check-policy", true},
		{state.OrgRoleAdmin, "POST /dashboard/apps/{slug}/deployment-check-policy", true},
	} {
		t.Run(string(tc.role)+"/"+tc.pattern, func(t *testing.T) {
			store, owner, actor, org, app := fixture(t, tc.role)
			r := request(actor, &state.APIKey{OrgID: org.ID}, tc.pattern, "/v1/apps/team-api", app.Slug, "")
			subject, problem := Authorize(r, store, nil, actor, app)
			if tc.allowed {
				if problem != nil || subject.ID != owner.ID {
					t.Fatalf("authorization = %v, subject = %q", problem, subject.ID)
				}
			} else if problem == nil || problem.Status != http.StatusForbidden {
				t.Fatalf("authorization = %v, want forbidden", problem)
			}
		})
	}
}
