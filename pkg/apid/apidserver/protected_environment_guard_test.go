package apidserver_test

import (
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"testing"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/apid/apidserver"
	authmw "github.com/onebox-faas/faas/pkg/auth/middleware"
	"github.com/onebox-faas/faas/pkg/authz"
	"github.com/onebox-faas/faas/pkg/state"
)

type protectedChangeServer interface {
	ProtectedChangeProblemForTest(*http.Request, string, state.App) *api.Problem
}

// Until configuration, scaling and routing changes can wait for approval
// (ADR-20261205155648 slices 3–4), a protected environment refuses them to a
// developer or plain key; owners, admins and their login keys make them,
// pausing stays open, and with the flag off nothing changes.
func TestProtectedEnvironmentRefusesUnheldChangesToDevelopers(t *testing.T) {
	f, _ := newHeldEnvironmentFixture(t, true)
	srv := f.srv.(protectedChangeServer)
	adminKey := &state.APIKey{ID: "k-admin", AccountID: f.admin.ID, OrgID: f.org.ID, OrgRole: state.OrgRoleAdmin, Scopes: []string{api.ScopeDeployWrite}}
	req := func(method, body string, acct state.Account, key *state.APIKey, mem state.OrgMembership) *http.Request {
		r := httptest.NewRequest(method, "/v1/apps/held-shop-api", strings.NewReader(body))
		ctx := authmw.WithPrincipal(r.Context(), acct, key, &mem)
		r = r.WithContext(ctx)
		return r.WithContext(authz.WithRequestOnContext(ctx, r))
	}
	for _, tc := range []struct {
		name, pattern, method, body string
		acct                        state.Account
		key                         *state.APIKey
		mem                         state.OrgMembership
		refused                     bool
	}{
		{"developer sets a variable", "PUT /v1/apps/{slug}/env/{key}", http.MethodPut, `{"value":"1"}`, f.developer, nil, f.asDevMem, true},
		{"developer sets a secret", "PUT /v1/apps/{slug}/secrets/{key}", http.MethodPut, `{"value":"x"}`, f.developer, nil, f.asDevMem, true},
		{"developer scales", "POST /v1/apps/{slug}/scaling", http.MethodPost, `{}`, f.developer, nil, f.asDevMem, true},
		{"developer changes RAM", "PATCH /v1/apps/{slug}", http.MethodPatch, `{"ram_mb":512}`, f.developer, nil, f.asDevMem, true},
		{"developer pauses", "PATCH /v1/apps/{slug}", http.MethodPatch, `{"pause":true}`, f.developer, nil, f.asDevMem, false},
		{"admin key without the direct scope", "PUT /v1/apps/{slug}/env/{key}", http.MethodPut, `{}`, f.admin, adminKey, f.asAdmin, true},
		{"admin sets a variable", "PUT /v1/apps/{slug}/env/{key}", http.MethodPut, `{}`, f.admin, nil, f.asAdmin, false},
		{"admin changes RAM", "PATCH /v1/apps/{slug}", http.MethodPatch, `{"ram_mb":512}`, f.admin, nil, f.asAdmin, false},
		{"developer runs with the variables", "POST /v1/apps/{slug}/env/exec", http.MethodPost, `{}`, f.developer, nil, f.asDevMem, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			p := srv.ProtectedChangeProblemForTest(req(tc.method, tc.body, tc.acct, tc.key, tc.mem), tc.pattern, f.app)
			if (p != nil) != tc.refused {
				t.Fatalf("problem = %+v, want refused=%v", p, tc.refused)
			}
			if p != nil && p.Code != api.CodeProjectEnvironmentApprovalRequired {
				t.Fatalf("code = %s, want %s", p.Code, api.CodeProjectEnvironmentApprovalRequired)
			}
		})
	}
	off, _ := newHeldEnvironmentFixture(t, false)
	offSrv := off.srv.(protectedChangeServer)
	if p := offSrv.ProtectedChangeProblemForTest(req(http.MethodPut, `{}`, off.developer, nil, off.asDevMem), "PUT /v1/apps/{slug}/env/{key}", off.app); p != nil {
		t.Fatalf("flag off: %+v, want the handler's own rules", p)
	}
}

// Every write route in a family decision 5 holds is either guarded or
// exempt with a reason, and every listed route exists.
func TestProtectedChangeRoutesCoverHeldFamilies(t *testing.T) {
	held, exempt := apidserver.ProtectedChangeTablesForTest()
	files, err := filepath.Glob("*.go")
	if err != nil {
		t.Fatal(err)
	}
	route := regexp.MustCompile(`mux\.HandleFunc\("((?:POST|PUT|PATCH|DELETE) /v1/(?:apps/\{slug\}|projects/\{slug\}|orgs/\{organization\}/projects/\{slug\})[^"]*)"`)
	family := regexp.MustCompile(`^\S+ /v1/(?:apps/\{slug\}|projects/\{slug\}/environments/\{environment\})(?:$|/(?:env|secrets|config|flags|scaling|rollback|rollbacks|routes|workloads/\{workload\}/routes)(?:/|$))|^\S+ /v1/projects/\{slug\}/(?:rollbacks)(?:/|$)|^\S+ /v1/projects/\{slug\}/environments/\{environment\}/(?:promote|promotions|release-sets/rollback)`)
	registered := map[string]bool{}
	for _, file := range files {
		if strings.HasSuffix(file, "_test.go") {
			continue
		}
		src, err := os.ReadFile(file)
		if err != nil {
			t.Fatal(err)
		}
		for _, m := range route.FindAllStringSubmatch(string(src), -1) {
			pattern := strings.Replace(m[1], "/v1/orgs/{organization}/projects/", "/v1/projects/", 1)
			registered[pattern] = true
		}
	}
	for pattern := range registered {
		if !family.MatchString(pattern) {
			continue
		}
		if strings.HasPrefix(pattern, "PATCH /v1/apps/{slug}") && pattern != "PATCH /v1/apps/{slug}" {
			continue
		}
		if _, ok := held[pattern]; ok {
			continue
		}
		if reason := exempt[pattern]; reason == "" {
			t.Errorf("%s changes what a protected environment holds: add it to protectedChangeRoutes or protectedChangeExempt", pattern)
		}
	}
	for pattern := range held {
		if !registered[pattern] {
			t.Errorf("protectedChangeRoutes lists %s, which no handler registers", pattern)
		}
	}
	for pattern := range exempt {
		if !registered[pattern] {
			t.Errorf("protectedChangeExempt lists %s, which no handler registers", pattern)
		}
	}
}
