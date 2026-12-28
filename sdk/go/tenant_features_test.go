package faas

import (
	"net/http"
	"net/http/httptest"
	"testing"
)

// ADR-20261221215854: the app asks whether the verified customer has a plan
// feature; anything Gregale did not say is a no.
func TestTenantHasFeature(t *testing.T) {
	for _, tt := range []struct {
		values  []string
		feature string
		want    bool
	}{
		{[]string{"exports,sso"}, "exports", true},
		{[]string{"exports, sso"}, "sso", true},
		{[]string{"exports,sso"}, "export", false},
		{[]string{"*"}, "exports", true},
		{[]string{"-"}, "exports", false},
		{[]string{"-"}, "-", false},
		{[]string{"*"}, "*", false},
		{[]string{"*,exports"}, "sso", false},
		{[]string{""}, "exports", false},
		{[]string{"exports", "sso"}, "exports", false},
		{nil, "exports", false},
	} {
		r := httptest.NewRequest(http.MethodGet, "/", nil)
		for _, v := range tt.values {
			r.Header.Add(GregalePlatformTenantFeaturesHeader, v)
		}
		if got := TenantHasFeature(r, tt.feature); got != tt.want {
			t.Errorf("%q has %q = %t, want %t", tt.values, tt.feature, got, tt.want)
		}
	}
}
