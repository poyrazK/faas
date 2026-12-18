package gateway

import (
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/google/uuid"

	"github.com/onebox-faas/faas/pkg/api"
)

// adr: 20261209093623 — the usage event carries the subject hash only with a
// tenant and only in its hashed form.
func TestUsageAttributionSubjectHash(t *testing.T) {
	tenant, rule := uuid.NewString(), uuid.NewString()
	hash := api.SubjectHash("user-1")
	for _, tc := range []struct {
		name string
		auth Authenticated
		want string
	}{
		{"tenant with hash", Authenticated{PlatformTenantID: tenant, PlatformTenantJWTAuthorizationRuleID: rule, SubjectHash: hash}, hash},
		{"no tenant", Authenticated{SubjectHash: hash}, ""},
		{"malformed hash", Authenticated{PlatformTenantID: tenant, PlatformTenantJWTAuthorizationRuleID: rule, SubjectHash: "user-1"}, ""},
	} {
		t.Run(tc.name, func(t *testing.T) {
			r := httptest.NewRequest(http.MethodGet, "https://shop.example/", nil)
			r = r.WithContext(withAuthenticated(r.Context(), tc.auth))
			if got := requestUsageAttribution(r).SubjectHash; got != tc.want {
				t.Fatalf("subject hash = %q, want %q", got, tc.want)
			}
		})
	}
}

// adr: 20261209184216 — the usage event names the consumer's team member
// only with a consumer, and only a well-formed one.
func TestUsageAttributionMember(t *testing.T) {
	consumer, member := uuid.NewString(), uuid.NewString()
	for _, tc := range []struct {
		name string
		auth Authenticated
		want string
	}{
		{"consumer with member", Authenticated{ConsumerID: consumer, ConsumerMemberID: member}, member},
		{"no consumer", Authenticated{ConsumerMemberID: member}, ""},
		{"stage consumer", Authenticated{ConsumerID: consumer, ConsumerMemberID: member, StageConsumer: true}, ""},
		{"malformed member", Authenticated{ConsumerID: consumer, ConsumerMemberID: "owner"}, ""},
	} {
		t.Run(tc.name, func(t *testing.T) {
			r := httptest.NewRequest(http.MethodGet, "https://shop.example/", nil)
			r = r.WithContext(withAuthenticated(r.Context(), tc.auth))
			if got := requestUsageAttribution(r).MemberID; got != tc.want {
				t.Fatalf("member = %q, want %q", got, tc.want)
			}
		})
	}
}
