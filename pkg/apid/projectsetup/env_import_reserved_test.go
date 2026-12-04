package projectsetup

import (
	"context"
	"maps"
	"slices"
	"testing"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/reposcan"
	"github.com/onebox-faas/faas/pkg/state"
)

// configuredKeys is an EnvKeyReader holding the app's own variables.
type configuredKeys []string

func (c configuredKeys) ListAppEnvInScope(context.Context, string, string, string) ([]state.AppEnv, error) {
	out := make([]state.AppEnv, 0, len(c))
	for _, key := range c {
		out = append(out, state.AppEnv{Key: key})
	}
	return out, nil
}

func (configuredKeys) ListAppSecretsInScope(context.Context, string, string, string) ([]state.AppSecret, error) {
	return nil, nil
}

// GREGALE_API_URL is the one platform key a workload's environment may set:
// it is planned and written like a plain value, through UnsetEnvKeys and
// SplitEnvImport as the deploy plan and the import apply run them. The other
// keys Gregale sets are named in a plan note instead of vanishing; PORT stays
// quiet because Compose files repeat it.
func TestPlanEnvImportPlatformKeys(t *testing.T) {
	value := func(s string) *string { return &s }
	limits := api.MustLimitsFor(api.PlanPro)
	app := &state.App{ID: "app"}
	for _, tc := range []struct {
		name       string
		env        map[string]*string
		optIn      bool
		kubernetes bool
		configured configuredKeys
		wantImport []string
		wantUnset  map[string]string // key -> reason
		wantNotes  []string
	}{
		{
			name:  "opted in imports GREGALE_API_URL and notes the rest",
			env:   map[string]*string{"GREGALE_API_URL": value("https://api.example.test"), "GREGALE_TRACE": value("1"), "FAAS_APP_ID": value("x"), "PORT": value("8080"), "LOG_LEVEL": value("info")},
			optIn: true, wantImport: []string{"GREGALE_API_URL", "LOG_LEVEL"}, wantUnset: map[string]string{},
			wantNotes: []string{"web: FAAS_APP_ID, GREGALE_TRACE in environment: are set by Gregale; the Compose values are not used"},
		},
		{
			name:      "without the opt-in GREGALE_API_URL is reported with the line that imports it",
			env:       map[string]*string{"GREGALE_API_URL": value("https://api.example.test")},
			wantUnset: map[string]string{"GREGALE_API_URL": EnvSkipNotOptedIn},
		},
		{
			name:  "a value already set on the app is kept",
			env:   map[string]*string{"GREGALE_API_URL": value("https://api.example.test")},
			optIn: true, configured: configuredKeys{"GREGALE_API_URL"}, wantUnset: map[string]string{},
		},
		{
			name:      "a key with no value is reported, not imported",
			env:       map[string]*string{"GREGALE_API_URL": nil},
			optIn:     true,
			wantUnset: map[string]string{"GREGALE_API_URL": EnvSkipHostValue},
		},
		{
			name:  "one reserved key, Kubernetes wording",
			env:   map[string]*string{"GREGALE_TRACE": value("1")},
			optIn: true, kubernetes: true, wantUnset: map[string]string{},
			wantNotes: []string{"web: GREGALE_TRACE in env: is set by Gregale; the manifest value is not used"},
		},
		{
			name:      "PORT alone is not noted",
			env:       map[string]*string{"PORT": value("1")},
			wantUnset: map[string]string{},
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			env := reposcan.ComposeEnv{Import: tc.optIn, Services: map[string]map[string]*string{"web": tc.env}}
			if tc.kubernetes {
				env.Kubernetes = map[string]bool{"web": true}
				env.ImportServices = map[string]bool{"web": tc.optIn}
			}
			plan := PlanEnvImport(env, "web", []string{"web"}, limits, true)
			keys := slices.Collect(maps.Keys(tc.env))
			unset, err := UnsetEnvKeys(context.Background(), tc.configured, "acct", "", app, keys)
			if err != nil {
				t.Fatal(err)
			}
			stillUnset, imported, reasons := SplitEnvImport(unset, plan)
			if !slices.Equal(imported, tc.wantImport) {
				t.Fatalf("imported %v, want %v", imported, tc.wantImport)
			}
			gotUnset := map[string]string{}
			for _, key := range stillUnset {
				gotUnset[key] = reasons[key]
			}
			want := tc.wantUnset
			if want == nil {
				want = map[string]string{}
			}
			if !maps.Equal(gotUnset, want) {
				t.Fatalf("unset %v, want %v", gotUnset, want)
			}
			if notes := ReservedEnvNotes("web", plan, tc.kubernetes); !slices.Equal(notes, tc.wantNotes) {
				t.Fatalf("notes %q, want %q", notes, tc.wantNotes)
			}
		})
	}
}
