package apidserver_test

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"testing"
	"time"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/apid/apidserver"
	authmw "github.com/onebox-faas/faas/pkg/auth/middleware"
	"github.com/onebox-faas/faas/pkg/authz"
	"github.com/onebox-faas/faas/pkg/state"
)

type protectedChangeServer interface {
	ProtectedChangeProblemForTest(*http.Request, string, state.App) *api.Problem
	ProtectedChangeRunForTest(*http.Request, string, state.App, int) *api.Problem
}

// A developer's or plain key's configuration, scaling or routing change in
// a protected production waits for approval (ADR-20261205155648 slices 3–4,
// amendment 6); owners, admins and their login keys make it, pausing stays
// open, other environments keep their own rules, and with the flag off
// nothing changes.
func TestProtectedEnvironmentHoldsDevelopersRequests(t *testing.T) {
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
			if p != nil && (p.Code != api.CodeEnvironmentChangeApprovalRequired || p.EnvironmentChange == nil ||
				p.EnvironmentChange.State != api.EnvironmentChangePending || p.EnvironmentChangePath == "") {
				t.Fatalf("problem = %+v, want a held change", p)
			}
		})
	}
	staging := req(http.MethodPut, `{"value":"1"}`, f.developer, nil, f.asDevMem)
	staging.URL.RawQuery = "scope=staging"
	if p := srv.ProtectedChangeProblemForTest(staging, "PUT /v1/apps/{slug}/env/{key}", f.app); p != nil {
		t.Fatalf("staging write: %+v, want the handler's own rules", p)
	}
	// The guard reads the parameter each handler reads, so one the handler
	// ignores cannot steer it away from production.
	for _, tc := range []struct{ pattern, method, body, query string }{
		{"PUT /v1/apps/{slug}/env/{key}", http.MethodPut, `{"value":"2"}`, "environment=staging"},
		{"PATCH /v1/apps/{slug}", http.MethodPatch, `{"ram_mb":1024}`, "scope=staging"},
	} {
		r := req(tc.method, tc.body, f.developer, nil, f.asDevMem)
		r.URL.RawQuery = tc.query
		if p := srv.ProtectedChangeProblemForTest(r, tc.pattern, f.app); p == nil || p.EnvironmentChange == nil {
			t.Fatalf("%s?%s = %+v, want held: the handler writes production", tc.pattern, tc.query, p)
		}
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

// A held request applies when its requester repeats it once approved, once:
// a pending one is shown again rather than asked twice, a different body is
// a different request, and a used approval does not apply again.
func TestHeldRequestAppliesWhenRepeatedOnceApproved(t *testing.T) {
	f, _ := newHeldEnvironmentFixture(t, true)
	srv := f.srv.(protectedChangeServer)
	run := func(body string, status int) *api.Problem {
		r := httptest.NewRequest(http.MethodPut, "/v1/apps/held-shop-api/env/API_URL", strings.NewReader(body))
		r.SetPathValue("key", "API_URL")
		ctx := authmw.WithPrincipal(r.Context(), f.developer, nil, &f.asDevMem)
		r = r.WithContext(ctx)
		r = r.WithContext(authz.WithRequestOnContext(ctx, r))
		return srv.ProtectedChangeRunForTest(r, "PUT /v1/apps/{slug}/env/{key}", f.app, status)
	}
	put := func(body string) *api.Problem { return run(body, http.StatusOK) }
	first := put(`{"value":"https://a.example"}`)
	if first == nil || first.EnvironmentChange == nil {
		t.Fatalf("first request = %+v, want held", first)
	}
	change := first.EnvironmentChange
	var summary struct {
		Keys   []string `json:"keys"`
		Fields []string `json:"fields"`
	}
	if err := json.Unmarshal(change.Summary, &summary); err != nil || len(summary.Keys) != 1 || summary.Keys[0] != "API_URL" ||
		strings.Contains(string(change.Summary), "a.example") {
		t.Fatalf("summary = %s (%v): want the key and never the value", change.Summary, err)
	}
	if again := put(`{"value":"https://a.example"}`); again == nil || again.EnvironmentChange.ID != change.ID {
		t.Fatalf("repeat while pending = %+v, want the same change", again)
	}
	if other := put(`{"value":"https://b.example"}`); other == nil || other.EnvironmentChange.ID == change.ID {
		t.Fatalf("a different value = %+v, want a new change", other)
	}
	if _, err := f.store.DecideEnvironmentChange(t.Context(), state.EnvironmentChangeDecision{ID: change.ID, Approve: true,
		DecidedByAccountID: f.admin.ID, DecidedByPrincipal: "admin", Now: time.Now()}); err != nil {
		t.Fatal(err)
	}
	if p := run(`{"value":"https://a.example"}`, http.StatusInternalServerError); p != nil {
		t.Fatalf("approved repeat that fails = %+v, want it let through", p)
	}
	if p := put(`{"value":"https://a.example"}`); p != nil {
		t.Fatalf("approved repeat after a failed one = %+v, want it to apply: a failure gives the approval back", p)
	}
	if p := put(`{"value":"https://a.example"}`); p == nil || p.EnvironmentChange.ID == change.ID {
		t.Fatalf("second repeat = %+v, want a new held change", p)
	}
}
