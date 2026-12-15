//go:build !no_pg

package apidserver_test

import (
	"net/http"
	"strings"
	"testing"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/apid/apidserver"
)

// A standalone app files every issue under "application", so an alert filter
// for "production" would mute every alert; it is refused with the names that
// do match (Issues hunt r143).
func TestIssueLifecycleAlertRefusesEnvironmentThatNeverMatches(t *testing.T) {
	e := apidserver.SetupPGHandler(t, api.PlanPro)
	app := apidserver.SeedPGApp(t, e, "alert-environments")
	endpoint := "/v1/apps/" + app.Slug + "/issue-lifecycle-alert-policy"
	zero := int64(0)
	w := e.Do(t, http.MethodPut, endpoint, api.UpdateIssueLifecycleAlertPolicyRequest{ExpectedRevision: &zero, Environments: []string{"production"}, CooldownSeconds: 60}, nil)
	if w.Code != http.StatusBadRequest || !strings.Contains(w.Body.String(), "application") {
		t.Fatalf("production filter on a standalone app = %d %s", w.Code, w.Body)
	}
	ok := e.Do(t, http.MethodPut, endpoint, api.UpdateIssueLifecycleAlertPolicyRequest{ExpectedRevision: &zero, Environments: []string{"application"}, CooldownSeconds: 60}, nil)
	if ok.Code != http.StatusOK {
		t.Fatalf("application filter = %d %s", ok.Code, ok.Body)
	}
}
