package productcontrol

import (
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/onebox-faas/faas/pkg/api"
)

func TestKeyCredentialRoundTrip(t *testing.T) {
	token, prefix, hash, err := NewKey()
	if err != nil {
		t.Fatal(err)
	}
	got, ok := ParseKey(token)
	if !ok || got != prefix || !ValidKeyPrefix(prefix) || hash != KeyHash(token) || strings.Contains(hash, token) {
		t.Fatalf("token %q prefix %q hash %q", token, prefix, hash)
	}
	for _, bad := range []string{"", prefix, prefix + "_short", "gpk_ABCDEF01_" + strings.Repeat("a", 43), token + "x", "fp_tenant_00000000_" + strings.Repeat("a", 43)} {
		if _, ok := ParseKey(bad); ok {
			t.Errorf("ParseKey(%q) accepted", bad)
		}
	}
}

func TestKeyExpiry(t *testing.T) {
	now := time.Date(2026, 12, 16, 10, 0, 0, 0, time.UTC)
	for _, tc := range []struct {
		days int
		want time.Duration
		ok   bool
	}{{0, 90 * 24 * time.Hour, true}, {1, 24 * time.Hour, true}, {365, 365 * 24 * time.Hour, true}, {366, 0, false}, {-1, 0, false}} {
		got, err := KeyExpiry(tc.days, now)
		if (err == nil) != tc.ok || tc.ok && got.Sub(now) != tc.want {
			t.Errorf("KeyExpiry(%d) = %v, %v", tc.days, got, err)
		}
	}
}

func TestValidateKeyCreate(t *testing.T) {
	admin := api.ProductPermissions{ViewWork: true, RunWork: true, ViewBilling: true, ManageKeys: true}
	member := api.ProductPermissions{ViewWork: true}
	features := map[string]api.ProductFeature{"export": {Label: "Export"}}
	one, huge := int64(1), api.ProductControlMaxMonthlyStarts+1
	for _, tc := range []struct {
		name    string
		req     api.ProductCustomerKeyCreate
		creator api.ProductPermissions
		want    []api.ProductPermission
	}{
		{"run implies read", api.ProductCustomerKeyCreate{Name: "ci", Permissions: []api.ProductPermission{api.ProductPermissionRunWork}}, admin, []api.ProductPermission{api.ProductPermissionViewWork, api.ProductPermissionRunWork}},
		{"billing read", api.ProductCustomerKeyCreate{Name: "books", Permissions: []api.ProductPermission{api.ProductPermissionViewBilling}}, admin, []api.ProductPermission{api.ProductPermissionViewBilling}},
		{"features and caps", api.ProductCustomerKeyCreate{Name: "ci", Permissions: []api.ProductPermission{api.ProductPermissionRunWork}, Features: []string{"export"}, MonthlyStarts: &one}, admin, []api.ProductPermission{api.ProductPermissionViewWork, api.ProductPermissionRunWork}},
		{"above role", api.ProductCustomerKeyCreate{Name: "ci", Permissions: []api.ProductPermission{api.ProductPermissionRunWork}}, member, nil},
		{"non-key permission", api.ProductCustomerKeyCreate{Name: "ci", Permissions: []api.ProductPermission{api.ProductPermissionManageKeys}}, admin, nil},
		{"no permissions", api.ProductCustomerKeyCreate{Name: "ci"}, admin, nil},
		{"blank name", api.ProductCustomerKeyCreate{Name: " ci", Permissions: []api.ProductPermission{api.ProductPermissionViewWork}}, admin, nil},
		{"long name", api.ProductCustomerKeyCreate{Name: strings.Repeat("n", 65), Permissions: []api.ProductPermission{api.ProductPermissionViewWork}}, admin, nil},
		{"unknown feature", api.ProductCustomerKeyCreate{Name: "ci", Permissions: []api.ProductPermission{api.ProductPermissionRunWork}, Features: []string{"other"}}, admin, nil},
		{"repeated feature", api.ProductCustomerKeyCreate{Name: "ci", Permissions: []api.ProductPermission{api.ProductPermissionRunWork}, Features: []string{"export", "export"}}, admin, nil},
		{"features without run", api.ProductCustomerKeyCreate{Name: "ci", Permissions: []api.ProductPermission{api.ProductPermissionViewWork}, Features: []string{"export"}}, admin, nil},
		{"caps without run", api.ProductCustomerKeyCreate{Name: "ci", Permissions: []api.ProductPermission{api.ProductPermissionViewWork}, MonthlyStarts: &one}, admin, nil},
		{"cap too large", api.ProductCustomerKeyCreate{Name: "ci", Permissions: []api.ProductPermission{api.ProductPermissionRunWork}, MonthlyStarts: &huge}, admin, nil},
	} {
		t.Run(tc.name, func(t *testing.T) {
			got, err := ValidateKeyCreate(tc.req, tc.creator, features)
			if (err == nil) != (tc.want != nil) || !slices.Equal(got, tc.want) {
				t.Fatalf("got %v, %v; want %v", got, err, tc.want)
			}
		})
	}
}

func TestKeyAccessFollowsCreatorRole(t *testing.T) {
	key := []api.ProductPermission{api.ProductPermissionViewWork, api.ProductPermissionRunWork, api.ProductPermissionViewBilling}
	if got := KeyAccess(nil, "admin", key); got != (api.ProductPermissions{ViewWork: true, RunWork: true, ViewBilling: true}) {
		t.Fatalf("default admin: %+v", got)
	}
	narrowed := api.ProductAccessPolicy{Roles: map[string][]api.ProductPermission{"admin": {api.ProductPermissionViewWork}}}
	if got := KeyAccess(&narrowed, "admin", key); got != (api.ProductPermissions{ViewWork: true}) {
		t.Fatalf("narrowed admin: %+v", got)
	}
	if got := KeyAccess(nil, "gone", key); got != (api.ProductPermissions{}) {
		t.Fatalf("removed role: %+v", got)
	}
	if !KeyAllowsFeature(nil, "x") || KeyAllowsFeature([]string{"a"}, "x") || !KeyAllowsFeature([]string{"a"}, "a") {
		t.Fatal("feature list")
	}
}
