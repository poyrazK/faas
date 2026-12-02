package api

import (
	"slices"
	"testing"
)

func TestMatchEdgeRulePath(t *testing.T) {
	for _, tc := range []struct {
		glob, path string
		want       bool
	}{
		{"", "/anything", true},
		{"*", "/anything/deep", true},
		{"/api/*", "/api/v1", true},
		{"/api/*", "/api/v1/users", true},
		{"/api/*", "/api/v1/users/7/", true},
		{"/api/*", "/api/", true},
		{"/api/*", "/api", false},
		{"/api/*", "/apix/v1", false},
		{"/api/*", "/v2/api/x", false},
		{"/admin", "/admin", true},
		{"/admin", "/admin/x", false},
		{"/tenants/*/admin/*", "/tenants/acme/admin/users/7", true},
		{"/tenants/*/admin/*", "/tenants/acme/public/users/7", false},
		{"/*.json", "/data.json", true},
		{"/*.json", "/nested/data.json", false},
		{"/**", "/", true},
		{"/**", "/mcp", true},
		{"/**", "/mcp/messages/7", true},
		{"/api/**", "/api", true},
		{"/api/**", "/api/v1/users/7", true},
		{"/api/**", "/apix/v1", false},
		{"/api/**", "/v2/api/x", false},
		{"/tenants/*/admin/**", "/tenants/acme/admin", true},
		{"/tenants/*/admin/**", "/tenants/acme/admin/users/7", true},
		{"/tenants/*/admin/**", "/tenants/acme/public/users/7", false},
	} {
		got, err := MatchEdgeRulePath(tc.glob, tc.path)
		if err != nil || got != tc.want {
			t.Errorf("MatchEdgeRulePath(%q, %q) = %v, %v; want %v", tc.glob, tc.path, got, err, tc.want)
		}
	}
}

func TestOpenAPIPathGlob(t *testing.T) {
	for template, want := range map[string]string{
		"/users":                 "/users",
		"/users/{id}":            "/users/?*",
		"/orders/{id}/items/{n}": "/orders/?*/items/?*",
		"/files/{name}.json":     "/files/?*.json",
		"/literal/*star?":        `/literal/\*star\?`,
	} {
		if got, ok := OpenAPIPathGlob(template); !ok || got != want {
			t.Errorf("OpenAPIPathGlob(%q) = %q, %v; want %q", template, got, ok, want)
		}
	}
	for _, bad := range []string{"/users/{id", "/users/}", "/a/{}", "/a/{b/c}", "users"} {
		if got, ok := OpenAPIPathGlob(bad); ok {
			t.Errorf("OpenAPIPathGlob(%q) = %q, accepted", bad, got)
		}
	}
}

// A trailing parameter must match exactly one non-empty segment: "/*" would
// take MatchEdgeRulePath's subtree branch and cover nested routes too.
func TestOpenAPIPathGlobMatchesOneSegment(t *testing.T) {
	glob, _ := OpenAPIPathGlob("/users/{id}")
	for requestPath, want := range map[string]bool{
		"/users/7": true, "/users/abc": true, "/users/": false, "/users/7/avatar": false, "/users": false,
	} {
		if got, err := MatchEdgeRulePath(glob, requestPath); err != nil || got != want {
			t.Errorf("MatchEdgeRulePath(%q, %q) = %v, %v; want %v", glob, requestPath, got, err, want)
		}
	}
}

func TestEdgeRuleTemplatedPath(t *testing.T) {
	for matchPath, want := range map[string]string{
		"/users/{id}":        "/users/?*",
		"/api/*/users/{id}":  "/api/*/users/?*", // existing glob syntax kept
		"/orders/{id}/items": "/orders/?*/items",
	} {
		if got, ok := EdgeRuleTemplatedPath(matchPath); !ok || got != want {
			t.Errorf("EdgeRuleTemplatedPath(%q) = %q, %v; want %q", matchPath, got, ok, want)
		}
	}
	for _, plain := range []string{"/users", "/api/*", "/a/{", "/a/{}", ""} {
		if got, ok := EdgeRuleTemplatedPath(plain); ok {
			t.Errorf("EdgeRuleTemplatedPath(%q) = %q, want not templated", plain, got)
		}
	}
}

func TestEdgeRuleHostMatchesAndKindPath(t *testing.T) {
	for _, tc := range []struct {
		pattern, host string
		want          bool
	}{
		{"*", "anything.example.com", true},
		{"API.example.com", "api.EXAMPLE.com", true},
		{"*.example.com", "a.example.com", true},
		{"*.example.com", "example.com", false},
		{"api.example.com", "api.example.net", false},
		{"", "a.example.com", false},
	} {
		if got := EdgeRuleHostMatches(tc.pattern, tc.host); got != tc.want {
			t.Errorf("EdgeRuleHostMatches(%q, %q) = %v, want %v", tc.pattern, tc.host, got, tc.want)
		}
	}
	if ok, _ := MatchEdgeRuleKindPath("maintenance", "/admin/*", "/ADMIN/x"); !ok {
		t.Error("protective kind did not match a case variant")
	}
	if ok, _ := MatchEdgeRuleKindPath("headers", "/admin/*", "/ADMIN/x"); ok {
		t.Error("non-protective kind widened to a case variant")
	}
}

// adr: 091 — amendment 2026-11-02 (later): servlet containers and Spring
// drop a segment's ";" parameters before routing, so a protective rule must
// cover the path they route.
// Prod hunt r87: an ip deny on /admin let /admin%00, /admin%20, /admin. and
// /admin#x through to an app that served them as /admin.
func TestMatchProtectiveEdgeRulePathTrimsIgnoredSuffixes(t *testing.T) {
	for _, tc := range []struct {
		glob, path string
		want       bool
	}{
		{"/admin", "/admin\x00", true},
		{"/admin", "/admin ", true},
		{"/admin", "/admin.", true},
		{"/admin", "/admin#x", true},
		{"/admin/**", "/admin./users", true},
		{"/admin/**", "/ADMIN%20/users", false}, // still encoded: the gateway matches decoded paths
		{"/admin/**", "/ADMIN /users", true},
		{"/admin", "/administrator", false},
		{"/admin", "/public/admin.", false},
	} {
		if got, _ := MatchProtectiveEdgeRulePath(tc.glob, tc.path); got != tc.want {
			t.Errorf("MatchProtectiveEdgeRulePath(%q, %q) = %v, want %v", tc.glob, tc.path, got, tc.want)
		}
		if got := slices.ContainsFunc(ProtectiveEdgeRulePaths(tc.path), func(p string) bool { ok, _ := MatchEdgeRulePath(tc.glob, p); return ok }); got != tc.want {
			t.Errorf("ProtectiveEdgeRulePaths(%q) match %q = %v, want %v", tc.path, tc.glob, got, tc.want)
		}
	}
}

func TestMatchProtectiveEdgeRulePathDropsPathParameters(t *testing.T) {
	for _, tc := range []struct {
		glob, path string
		want       bool
	}{
		{"/admin/**", "/admin;x/users", true},
		{"/admin/**", "/admin;jsessionid=ABC/users;v=2", true},
		{"/admin/*", "/ADMIN;x/users", true},
		{"/admin", "/admin;", true},
		{"/admin/**", "/public;admin/users", false},
	} {
		if got, _ := MatchProtectiveEdgeRulePath(tc.glob, tc.path); got != tc.want {
			t.Errorf("MatchProtectiveEdgeRulePath(%q, %q) = %v, want %v", tc.glob, tc.path, got, tc.want)
		}
	}
	if ok, _ := MatchEdgeRuleKindPath("headers", "/admin/**", "/admin;x/users"); ok {
		t.Error("non-protective kind widened to a path with parameters")
	}
}
