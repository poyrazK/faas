// adr: 20261128195037
package envvars_test

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/apid/envvars"
	"github.com/onebox-faas/faas/pkg/state"
)

// purgeVersions records the purge it was asked for and reports n versions.
type purgeVersions struct {
	n   int64
	got []string
}

func (f *purgeVersions) ListAppSecretVersions(context.Context, string, string, string, string) ([]state.SecretVersion, error) {
	return nil, nil
}

func (f *purgeVersions) PurgeAppSecretVersions(_ context.Context, accountID, appID, scope, key string) (int64, error) {
	f.got = []string{accountID, appID, scope, key}
	return f.n, nil
}

func (f *purgeVersions) SweepSecretVersions(context.Context, time.Time) (int64, error) { return 0, nil }

// projectSecrets answers one environment's shared keys.
type projectSecrets struct {
	environment string
	keys        []string
	err         error
	asked       string
}

func (f *projectSecrets) ListProjectEnvironmentSecrets(_ context.Context, _, _, environment string) ([]state.ProjectEnvironmentSecret, error) {
	f.asked = environment
	if f.err != nil {
		return nil, f.err
	}
	if environment != f.environment {
		return nil, nil
	}
	out := make([]state.ProjectEnvironmentSecret, 0, len(f.keys))
	for _, key := range f.keys {
		out = append(out, state.ProjectEnvironmentSecret{Key: key})
	}
	return out, nil
}

// A purge names the project environment that also shares the key, looked up
// by the environment the caller named (default is production); previews and
// apps outside a project inherit nothing, and a failed lookup still purges.
func TestPurgeHistoryNamesASharingProjectEnvironment(t *testing.T) {
	projectApp := state.App{ID: "app", AccountID: "org", ProjectID: "proj"}
	tests := []struct {
		name                 string
		app                  state.App
		requested, scope     string
		projects             *projectSecrets
		wantEnv, wantAskedOf string
	}{
		{"shared in production", projectApp, "production", "default", &projectSecrets{environment: "production", keys: []string{"STRIPE_KEY"}}, "production", "production"},
		{"default scope is production", projectApp, "", "", &projectSecrets{environment: "production", keys: []string{"STRIPE_KEY"}}, "production", "production"},
		{"staging does not share it", projectApp, "staging", "staging", &projectSecrets{environment: "production", keys: []string{"STRIPE_KEY"}}, "", "staging"},
		{"other key shared", projectApp, "production", "default", &projectSecrets{environment: "production", keys: []string{"OTHER"}}, "", "production"},
		{"lookup fails", projectApp, "production", "default", &projectSecrets{err: errors.New("down")}, "", "production"},
		{"no project", state.App{ID: "app", AccountID: "org"}, "production", "production", &projectSecrets{environment: "production", keys: []string{"STRIPE_KEY"}}, "", ""},
		{"preview", state.App{ID: "app", AccountID: "org", ProjectID: "proj", PreviewOfSlug: "api"}, "pr-1", "pr-1", &projectSecrets{environment: "pr-1", keys: []string{"STRIPE_KEY"}}, "", ""},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			versions := &purgeVersions{n: 3}
			out, err := envvars.PurgeHistory(context.Background(), versions, tt.projects, "member", tt.app, tt.requested, tt.scope, "STRIPE_KEY")
			if err != nil {
				t.Fatal(err)
			}
			want := api.SecretHistoryPurgeResponse{Key: "STRIPE_KEY", Scope: tt.scope, Purged: 3, ProjectEnvironment: tt.wantEnv}
			if out != want {
				t.Fatalf("out = %+v, want %+v", out, want)
			}
			if versions.got[0] != "member" || versions.got[2] != tt.scope {
				t.Fatalf("purged %v, want account member and scope %q", versions.got, tt.scope)
			}
			if tt.projects.asked != tt.wantAskedOf {
				t.Fatalf("looked up environment %q, want %q", tt.projects.asked, tt.wantAskedOf)
			}
		})
	}
}
