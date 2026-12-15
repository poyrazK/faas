package api_test

import (
	"testing"

	"github.com/onebox-faas/faas/pkg/api"
)

func TestEdgeRuleJWTPlatformTenantUnresolved(t *testing.T) {
	base := func(claim, unresolved string) *api.EdgeRuleJWTAction {
		return &api.EdgeRuleJWTAction{Issuer: "https://auth.example/auth/v1", JWKSURL: "https://auth.example/auth/v1/.well-known/jwks.json",
			Algorithms: []string{"ES256"}, PlatformTenantExternalRefClaim: claim, PlatformTenantUnresolved: unresolved}
	}
	for _, tt := range []struct {
		claim, unresolved string
		ok                bool
	}{
		{"org_id", "", true},
		{"org_id", "reject", true},
		{"org_id", "pass", true},
		{"", "pass", false},
		{"org_id", "allow", false},
	} {
		if err := base(tt.claim, tt.unresolved).Validate(); (err == nil) != tt.ok {
			t.Errorf("claim %q unresolved %q: err = %v", tt.claim, tt.unresolved, err)
		}
	}
}
