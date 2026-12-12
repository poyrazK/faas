package gateway

import (
	"context"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/onebox-faas/faas/pkg/api"
)

type fakeTenantRefs map[string]PlatformTenantJWTIdentity

func (f fakeTenantRefs) ResolvePlatformTenantExternalRef(_ context.Context, _, ref string) (PlatformTenantJWTIdentity, bool, error) {
	id, ok := f[ref]
	return id, ok, nil
}

// adr: 20261209093623 — in pass mode (`--customers auth-orgs`) a verified
// token whose organization has no tenant yet, or that acts in none, passes
// unattributed; a suspended tenant is refused in either mode.
func TestPlatformTenantJWTUnresolved(t *testing.T) {
	h := &Handler{platformTenantExternalRefResolver: fakeTenantRefs{
		"org-live":      {TenantID: "tenant-live", Active: true},
		"org-suspended": {TenantID: "tenant-suspended", Active: false},
	}}
	tests := []struct {
		name       string
		unresolved string
		claim      string
		wantStatus int // 0: passes
		wantTenant string
	}{
		{name: "linked", unresolved: api.EdgeRuleTenantUnresolvedPass, claim: "org-live", wantTenant: "tenant-live"},
		{name: "pending passes", unresolved: api.EdgeRuleTenantUnresolvedPass, claim: "org-new"},
		{name: "no organization passes", unresolved: api.EdgeRuleTenantUnresolvedPass},
		{name: "suspended refused in pass mode", unresolved: api.EdgeRuleTenantUnresolvedPass, claim: "org-suspended", wantStatus: http.StatusForbidden},
		{name: "pending refused by default", claim: "org-new", wantStatus: http.StatusForbidden},
		{name: "missing claim refused by default", wantStatus: http.StatusForbidden},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			rule := &EdgeRuleJWTResolved{ID: "rule-1", AccountID: "acct", PlatformTenantExternalRefClaim: "org_id", PlatformTenantUnresolved: tt.unresolved}
			claims := &JWTClaims{Subject: "user-1", Custom: map[string]string{}}
			if tt.claim != "" {
				claims.Custom["org_id"] = tt.claim
			}
			var authed Authenticated
			w := httptest.NewRecorder()
			r := httptest.NewRequest(http.MethodGet, "https://shop.example/", nil)
			wrote := h.applyPlatformTenantJWTClaim(w, r, App{AccountID: "acct"}, rule, claims, &authed)
			// Slice 3: the sub leaves only as its SHA-256, and only with a
			// resolved tenant.
			wantHash := ""
			if tt.wantTenant != "" {
				wantHash = api.SubjectHash("user-1")
			}
			if authed.SubjectHash != wantHash {
				t.Fatalf("subject hash = %q, want %q", authed.SubjectHash, wantHash)
			}
			if tt.wantStatus == 0 {
				if wrote || authed.PlatformTenantID != tt.wantTenant {
					t.Fatalf("wrote=%v tenant=%q", wrote, authed.PlatformTenantID)
				}
				return
			}
			if !wrote || w.Code != tt.wantStatus || authed.PlatformTenantID != "" {
				t.Fatalf("wrote=%v code=%d tenant=%q", wrote, w.Code, authed.PlatformTenantID)
			}
		})
	}
}
