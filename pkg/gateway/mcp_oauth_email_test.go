package gateway

import (
	"testing"

	"github.com/onebox-faas/faas/pkg/apidgrpc"
)

// adr: 20261209184217 §5 — Gregale mails only addresses a trusted provider
// verified: email_verified counts only when the token's issuer is a known
// provider AND the rule verifies it with that provider's own keys. A seller
// controls its rule's issuer and JWKS, so its own tokens never count.
func TestOAuthEmailVerifiedOnlyFromTrustedProviders(t *testing.T) {
	google := &EdgeRuleJWTResolved{Issuer: "https://accounts.google.com", JWKSURL: "https://www.googleapis.com/oauth2/v3/certs"}
	seller := &EdgeRuleJWTResolved{Issuer: "https://login.seller.example", JWKSURL: "https://login.seller.example/jwks"}
	spoof := &EdgeRuleJWTResolved{Issuer: "https://accounts.google.com", JWKSURL: "https://login.seller.example/jwks"}
	verified := map[string]string{"email": "a@x.example", "email_verified": "true"}
	for _, tc := range []struct {
		name   string
		rule   *EdgeRuleJWTResolved
		claims JWTClaims
		want   apidgrpc.OAuthEmail
	}{
		{"google verified", google, JWTClaims{Issuer: "https://accounts.google.com", Custom: verified},
			apidgrpc.OAuthEmail{Address: "a@x.example", Verified: true}},
		{"google bare issuer", google, JWTClaims{Issuer: "accounts.google.com", Custom: verified},
			apidgrpc.OAuthEmail{Address: "a@x.example", Verified: true}},
		{"google unverified", google, JWTClaims{Issuer: "https://accounts.google.com",
			Custom: map[string]string{"email": "a@x.example", "email_verified": "false"}}, apidgrpc.OAuthEmail{Address: "a@x.example"}},
		{"google no claim", google, JWTClaims{Issuer: "https://accounts.google.com", Custom: map[string]string{"email": "a@x.example"}},
			apidgrpc.OAuthEmail{Address: "a@x.example"}},
		{"google upper TRUE", google, JWTClaims{Issuer: "https://accounts.google.com", Custom: map[string]string{"email_verified": "TRUE"}},
			apidgrpc.OAuthEmail{}},
		{"seller issuer", seller, JWTClaims{Issuer: "https://login.seller.example", Custom: verified},
			apidgrpc.OAuthEmail{Address: "a@x.example"}},
		{"google issuer with seller keys", spoof, JWTClaims{Issuer: "https://accounts.google.com", Custom: verified},
			apidgrpc.OAuthEmail{Address: "a@x.example"}},
		{"issuer from rule", google, JWTClaims{Custom: verified}, apidgrpc.OAuthEmail{Address: "a@x.example", Verified: true}},
	} {
		if got := oauthEmail(tc.rule, &tc.claims); got != tc.want {
			t.Errorf("%s: oauthEmail = %+v, want %+v", tc.name, got, tc.want)
		}
	}
}
