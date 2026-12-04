package projectsetup

import (
	"maps"
	"slices"
	"testing"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/reposcan"
)

// A Compose service's GREGALE_API_URL imports like a plain value (an app may
// set its own), and the other keys Gregale sets are named in a plan note
// instead of vanishing. PORT stays quiet: Compose files repeat it.
func TestPlanEnvImportPlatformKeys(t *testing.T) {
	value := func(s string) *string { return &s }
	env := reposcan.ComposeEnv{Import: true, Services: map[string]map[string]*string{
		"web": {
			"GREGALE_API_URL": value("https://api.example.test"),
			"GREGALE_TRACE":   value("1"),
			"FAAS_APP_ID":     value("x"),
			"PORT":            value("8080"),
			"LOG_LEVEL":       value("info"),
		},
	}}
	got := PlanEnvImport(env, "web", []string{"web"}, api.MustLimitsFor(api.PlanPro), true)
	wantValues := map[string]string{"GREGALE_API_URL": "https://api.example.test", "LOG_LEVEL": "info"}
	if !maps.Equal(got.Values, wantValues) {
		t.Fatalf("imported %v, want %v", got.Values, wantValues)
	}
	if want := []string{"FAAS_APP_ID", "GREGALE_TRACE"}; !slices.Equal(got.Reserved, want) {
		t.Fatalf("reserved %v, want %v", got.Reserved, want)
	}
	notes := ReservedEnvNotes("web", got)
	if want := []string{"web: FAAS_APP_ID, GREGALE_TRACE in environment: are set by Gregale; the Compose values are not used"}; !slices.Equal(notes, want) {
		t.Fatalf("notes %q, want %q", notes, want)
	}

	// Without the opt-in GREGALE_API_URL is reported like any plain value,
	// so the plan shows the line that imports it.
	env.Import = false
	got = PlanEnvImport(env, "web", []string{"web"}, api.MustLimitsFor(api.PlanPro), true)
	if got.Skipped["GREGALE_API_URL"] != EnvSkipNotOptedIn || len(got.Values) != 0 {
		t.Fatalf("without the opt-in: values %v, skipped %v", got.Values, got.Skipped)
	}
	if notes := ReservedEnvNotes("web", PlanEnvImport(reposcan.ComposeEnv{Services: map[string]map[string]*string{"web": {"PORT": value("1")}}}, "web", nil, api.MustLimitsFor(api.PlanPro), true)); notes != nil {
		t.Fatalf("PORT alone noted: %q", notes)
	}
	one := ReservedEnvNotes("web", EnvImport{Reserved: []string{"GREGALE_TRACE"}})
	if want := "web: GREGALE_TRACE in environment: is set by Gregale; the Compose value is not used"; len(one) != 1 || one[0] != want {
		t.Fatalf("one key note %q, want %q", one, want)
	}
}
