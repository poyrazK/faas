package gateway

import (
	"testing"

	"github.com/onebox-faas/faas/pkg/apidgrpc"
)

func TestOAuthEmailVerifiedOnlyWhenIssuerSaysSo(t *testing.T) {
	for _, tc := range []struct {
		custom map[string]string
		want   apidgrpc.OAuthEmail
	}{
		{map[string]string{"email": "a@x.example", "email_verified": "true"}, apidgrpc.OAuthEmail{Address: "a@x.example", Verified: true}},
		{map[string]string{"email": "a@x.example", "email_verified": "false"}, apidgrpc.OAuthEmail{Address: "a@x.example"}},
		{map[string]string{"email": "a@x.example"}, apidgrpc.OAuthEmail{Address: "a@x.example"}},
		{map[string]string{"email_verified": "TRUE"}, apidgrpc.OAuthEmail{}},
	} {
		if got := oauthEmail(&JWTClaims{Custom: tc.custom}); got != tc.want {
			t.Errorf("oauthEmail(%v) = %+v, want %+v", tc.custom, got, tc.want)
		}
	}
}
