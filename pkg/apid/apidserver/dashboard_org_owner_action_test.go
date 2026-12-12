package apidserver_test

import (
	"net/http"
	"strings"
	"testing"

	"github.com/google/uuid"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/apid/apidserver"
)

// TestOrgOwnerActionPages pins ADR-20261128150000: the confirm pages the CLI
// opens for transferring ownership and deleting an organization render for a
// signed-in browser, and a malformed new owner is refused before the page.
func TestOrgOwnerActionPages(t *testing.T) {
	e, cookie := apidserver.SetupWithSessionFreshStepUpForTest(t)
	org := apidserver.SeedSharedOrgWithOutsideOwner(t, e, "owner-pages", "Owner Pages", api.PlanPro)
	base := "/dashboard/orgs/" + org.Slug
	for _, tc := range []struct {
		path   string
		status int
		want   string
	}{
		{path: base + "/transfer?to=" + uuid.NewString(), status: http.StatusOK, want: "Transfer organization ownership"},
		{path: base + "/delete", status: http.StatusOK, want: "Delete organization"},
		{path: base + "/transfer?to=not-an-id", status: http.StatusBadRequest},
		{path: "/dashboard/orgs/Not_A_Slug/delete", status: http.StatusBadRequest},
		// ADR-20261129140000: the move confirm page.
		{path: base + "/move?kind=project&name=shop", status: http.StatusOK, want: "Move project shop"},
		{path: base + "/move?kind=app&name=api&from=acme", status: http.StatusOK, want: "Move app api"},
		{path: base + "/move?kind=database&name=shop", status: http.StatusBadRequest},
		{path: base + "/move?kind=app&name=api&from=Not_A_Slug", status: http.StatusBadRequest},
		// ADR-20261204061753: the convert confirm page.
		{path: base + "/convert", status: http.StatusOK, want: "Convert to a personal account"},
	} {
		rec := e.DoWithCookie(t, http.MethodGet, tc.path, cookie)
		if rec.Code != tc.status || !strings.Contains(rec.Body.String(), tc.want) {
			t.Errorf("GET %s = %d, want %d containing %q: %s", tc.path, rec.Code, tc.status, tc.want, rec.Body.String())
		}
	}
	// Rendering the page changes nothing: the organization is still there.
	if got, err := (*e.Store()).OrgByID(t.Context(), org.ID); err != nil || got.DeletedPending {
		t.Fatalf("org after viewing the delete page = %+v, %v", got, err)
	}
}
