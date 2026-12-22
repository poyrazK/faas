package projectaccess

import (
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strings"
	"testing"

	"github.com/onebox-faas/faas/pkg/authz"
	"github.com/onebox-faas/faas/pkg/state"
)

var registeredRoute = regexp.MustCompile(`mux\.Handle(?:Func)?\("([A-Z]+ /v1/[^"]+)"`)

func TestAccountActivityUsesProjectReadPermission(t *testing.T) {
	const route = "GET /v1/orgs/{organization}/projects/{slug}/environments/{environment}/insights/accounts/{customer}/activity"
	action, ok := Action(route)
	if !ok || action != authz.OrgActionReadProject || !authz.Can(state.OrgRoleViewer, action) || authz.Can(state.OrgRoleBilling, action) {
		t.Fatalf("account activity action = %q, registered = %t; want project read for viewers", action, ok)
	}
}

func TestReleaseRecoveryValidationUsesProjectReadPermission(t *testing.T) {
	const validation = "GET /v1/orgs/{organization}/projects/{slug}/environments/{environment}/insights/release-reviews/{review}/recoveries/{recovery}/validation/"
	for _, report := range []string{"accounts", "retention", "retention/snapshot"} {
		action, ok := Action(validation + report)
		if !ok || action != authz.OrgActionReadProject || !authz.Can(state.OrgRoleViewer, action) || authz.Can(state.OrgRoleBilling, action) {
			t.Errorf("validation %s action = %q, registered = %t; want project read for viewers", report, action, ok)
		}
	}
}

func TestReleaseRecoveryRetentionWritesUseProjectWritePermission(t *testing.T) {
	const route = "PUT /v1/orgs/{organization}/projects/{slug}/environments/{environment}/insights/release-reviews/{review}/recoveries/{recovery}/validation/retention/"
	for _, operation := range []string{"snapshot", "schedule"} {
		action, ok := Action(route + operation)
		if !ok || action != authz.OrgActionDeployProject || !authz.Can(state.OrgRoleDeveloper, action) || authz.Can(state.OrgRoleViewer, action) {
			t.Fatalf("retention %s action = %q, registered = %t; want project write for developers", operation, action, ok)
		}
	}
}

func TestReleaseRecoveryValidationCohortUsesCohortWritePermission(t *testing.T) {
	const route = "POST /v1/orgs/{organization}/projects/{slug}/environments/{environment}/insights/release-reviews/{review}/recoveries/{recovery}/validation/accounts/cohort"
	action, ok := Action(route)
	if !ok || action != authz.OrgActionDeployProject || !authz.Can(state.OrgRoleDeveloper, action) || authz.Can(state.OrgRoleViewer, action) {
		t.Fatalf("validation cohort action = %q, registered = %t; want standard saved cohort write access", action, ok)
	}
}

// An unreviewed project route is refused to every member of a company
// project, owners included (bug hunt 37). Every project route apidserver
// registers must have an action.
func TestEveryProjectRouteIsReviewed(t *testing.T) {
	files, err := filepath.Glob(filepath.Join("..", "apidserver", "*.go"))
	if err != nil || len(files) == 0 {
		t.Fatalf("apidserver sources: %v (%d files)", err, len(files))
	}
	var missing []string
	seen := 0
	for _, file := range files {
		if strings.HasSuffix(file, "_test.go") {
			continue
		}
		src, err := os.ReadFile(file)
		if err != nil {
			t.Fatal(err)
		}
		for _, m := range registeredRoute.FindAllStringSubmatch(string(src), -1) {
			pattern := m[1]
			_, path, _ := strings.Cut(pattern, " ")
			orgPath := strings.HasPrefix(path, "/v1/orgs/{organization}/") && strings.Contains(path, "/projects")
			// Wrap resolves a project from {slug} or an organization path;
			// other /v1/projects routes name none.
			if !orgPath && !(strings.HasPrefix(path, "/v1/projects/{slug}") || path == "/v1/projects") {
				continue
			}
			seen++
			if _, ok := Action(pattern); ok {
				continue
			}
			missing = append(missing, pattern)
		}
	}
	if seen < 80 {
		t.Fatalf("found only %d project routes; the route scan no longer matches apidserver's registrations", seen)
	}
	sort.Strings(missing)
	if len(missing) > 0 {
		t.Fatalf("%d project routes have no organization permission; add each to routeActions:\n%s", len(missing), strings.Join(missing, "\n"))
	}
}
