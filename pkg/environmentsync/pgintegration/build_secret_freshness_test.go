// adr: 20261209114649 — a wake never delivers a build-only secret, so runtime
// freshness must not expect one. Counting it discarded every snapshot of the
// app and its deploy never finished.
package pgintegration_test

import (
	"fmt"
	"maps"
	"testing"
	"time"

	"github.com/onebox-faas/faas/pkg/state"
)

func TestRuntimeFreshnessLeavesOutBuildOnlySecrets(t *testing.T) {
	// Every case's app starts with the persistent secrets DATABASE_A and
	// DATABASE_B and the reference DATABASE_URL=secret:DATABASE_A.
	cases := []struct {
		name    string
		classes map[string]string
		ref     map[string]string // environment references added or replaced
		empty   bool              // without the two secrets and the reference
		inputs  state.RuntimeConfigInputs
		want    bool
	}{
		{
			name:    "only a build-only secret",
			classes: map[string]string{"NPM_TOKEN": state.SecretClassBuild},
			empty:   true,
			inputs:  state.RuntimeConfigInputs{AllSecrets: true},
			want:    true,
		},
		{
			name:    "a missing ordinary secret is still drift",
			classes: map[string]string{"NPM_TOKEN": state.SecretClassPersistent},
			empty:   true,
			inputs:  state.RuntimeConfigInputs{AllSecrets: true},
		},
		{
			name:    "a missing ephemeral secret is still drift",
			classes: map[string]string{"NPM_TOKEN": state.SecretClassEphemeral},
			empty:   true,
			inputs:  state.RuntimeConfigInputs{AllSecrets: true},
		},
		{
			name:    "every ordinary secret beside a build-only one",
			classes: map[string]string{"NPM_TOKEN": state.SecretClassBuild},
			inputs: state.RuntimeConfigInputs{AllSecrets: true,
				SecretVersions: map[string]int64{"production/DATABASE_A": 1, "production/DATABASE_B": 1},
				SecretRefs:     map[string]string{"DATABASE_A": "secret:DATABASE_A", "DATABASE_B": "secret:DATABASE_B", "DATABASE_URL": "secret:DATABASE_A"}},
			want: true,
		},
		{
			name:    "an environment reference to a build-only secret is withheld",
			classes: map[string]string{"NPM_TOKEN": state.SecretClassBuild},
			ref:     map[string]string{"REGISTRY_TOKEN": "secret:NPM_TOKEN"},
			inputs: state.RuntimeConfigInputs{
				SecretVersions: map[string]int64{"production/DATABASE_A": 1},
				SecretRefs:     map[string]string{"DATABASE_URL": "secret:DATABASE_A"}},
			want: true,
		},
		{
			name:    "an environment reference to an ordinary secret is required",
			classes: map[string]string{"NPM_TOKEN": state.SecretClassPersistent},
			ref:     map[string]string{"REGISTRY_TOKEN": "secret:NPM_TOKEN"},
			inputs: state.RuntimeConfigInputs{
				SecretVersions: map[string]int64{"production/DATABASE_A": 1},
				SecretRefs:     map[string]string{"DATABASE_URL": "secret:DATABASE_A"}},
		},
		{
			// The reference replaces the ordinary DATABASE_B under its own
			// key, and the wake then leaves that key unset.
			name:    "a withheld reference replaces an ordinary secret",
			classes: map[string]string{"NPM_TOKEN": state.SecretClassBuild},
			ref:     map[string]string{"DATABASE_B": "secret:NPM_TOKEN"},
			inputs: state.RuntimeConfigInputs{AllSecrets: true,
				SecretVersions: map[string]int64{"production/DATABASE_A": 1},
				SecretRefs:     map[string]string{"DATABASE_A": "secret:DATABASE_A", "DATABASE_URL": "secret:DATABASE_A"}},
			want: true,
		},
		{
			name:    "a workload that still holds the replaced secret is stale",
			classes: map[string]string{"NPM_TOKEN": state.SecretClassBuild},
			ref:     map[string]string{"DATABASE_B": "secret:NPM_TOKEN"},
			inputs: state.RuntimeConfigInputs{AllSecrets: true,
				SecretVersions: map[string]int64{"production/DATABASE_A": 1, "production/DATABASE_B": 1},
				SecretRefs:     map[string]string{"DATABASE_A": "secret:DATABASE_A", "DATABASE_B": "secret:DATABASE_B", "DATABASE_URL": "secret:DATABASE_A"}},
		},
		{
			name:    "a workload that holds a build-only secret is stale",
			classes: map[string]string{"NPM_TOKEN": state.SecretClassBuild},
			empty:   true,
			inputs: state.RuntimeConfigInputs{AllSecrets: true,
				SecretVersions: map[string]int64{"production/NPM_TOKEN": 1},
				SecretRefs:     map[string]string{"NPM_TOKEN": "secret:NPM_TOKEN"}},
		},
	}
	stores(t, func(t *testing.T, basic gitOpsTestStore) {
		store := basic.(secretRefTestStore)
		source, _ := seedMode(t, basic, "report")
		for i, tc := range cases {
			t.Run(tc.name, func(t *testing.T) {
				ctx, account := t.Context(), source.AccountID
				slug := fmt.Sprintf("freshness-%d", i)
				app, err := store.CreateApp(ctx, state.App{AccountID: account, ProjectID: source.ProjectID, Slug: slug, WorkloadName: slug, Type: state.AppTypeApp, RAMMB: 512, MaxConcurrency: 1, Status: state.AppActive})
				if err != nil {
					t.Fatal(err)
				}
				secrets := map[string]string{"DATABASE_A": state.SecretClassPersistent, "DATABASE_B": state.SecretClassPersistent}
				refs := map[string]string{"DATABASE_URL": "secret:DATABASE_A"}
				if tc.empty {
					clear(secrets)
					clear(refs)
				}
				maps.Copy(secrets, tc.classes)
				maps.Copy(refs, tc.ref)
				for key, class := range secrets {
					if err := store.UpsertAppSecretWithClassInScope(ctx, account, app.ID, "production", key, "age1key", "aa", class, []byte("sealed-"+key)); err != nil {
						t.Fatal(err)
					}
				}
				for key, ref := range refs {
					if err := store.PutAppEnvironmentSecretReference(ctx, account, app.ID, "production", key, ref); err != nil {
						t.Fatal(err)
					}
				}
				inputs := tc.inputs
				inputs.Scope, inputs.Boundary, inputs.Variables = "production", time.Now().Add(time.Minute), map[string]string{}
				if inputs.SecretVersions == nil {
					inputs.SecretVersions, inputs.SecretRefs = map[string]int64{}, map[string]string{}
				}
				if fresh, err := store.RuntimeConfigInputsFresh(ctx, app.ID, inputs); err != nil || fresh != tc.want {
					t.Fatalf("fresh = %v, %v; want %v", fresh, err, tc.want)
				}
			})
		}
	})
}
