// adr: 20261130214124
package deployreadiness

import (
	"testing"

	"github.com/onebox-faas/faas/pkg/state"
)

// Keys of groups linked to the project environment or to the app and scope
// count as available, and a rotation changes the readiness identity.
func TestReadinessIncludesLinkedSecretGroupKeys(t *testing.T) {
	store := state.NewMemStore()
	account, project, app := seedReadiness(t, store)
	kid := "age1qyqszqgpqyqszqgpqyqszqgpqyqszqgpqyqszqgpqyqszqgpqyqs3290gq"
	set := func(name, key, hash string) {
		t.Helper()
		_, err := store.SetSecretGroupValue(t.Context(), name, state.SecretGroupValue{AccountID: account.ID, Key: key, Ciphertext: []byte("sealed"), Kid: kid, ValueHash: hash}, 10)
		must(t, err)
	}
	link := func(name, key string, target state.SecretGroupLinkTarget) {
		t.Helper()
		_, err := store.CreateSecretGroup(t.Context(), state.SecretGroup{AccountID: account.ID, Name: name}, 10)
		must(t, err)
		set(name, key, "aa")
		_, _, err = store.LinkSecretGroup(t.Context(), name, state.SecretGroupLink{AccountID: account.ID, Target: target}, 10)
		must(t, err)
	}
	link("shared", "GROUP_KEY", state.SecretGroupLinkTarget{Kind: state.SecretGroupTargetEnvironment, ProjectID: project.ID, EnvironmentSlug: "production"})
	link("own", "APP_KEY", state.SecretGroupLinkTarget{Kind: state.SecretGroupTargetApp, AppID: app.ID, Scope: "production"})
	request := readinessRequest()
	request.Workloads[0].Workload.EnvKeys = []string{"GROUP_KEY", "APP_KEY"}
	ready := Check(t.Context(), store, account, project.Slug, request, Config{})
	if ready.Status != "ready" {
		t.Fatalf("linked group keys reported missing: %+v", ready)
	}
	set("shared", "GROUP_KEY", "bb")
	request.ExpectedStateHash = ready.StateHash
	if changed := Check(t.Context(), store, account, project.Slug, request, Config{}); countCode(changed, "deployment_inputs_changed") != 1 {
		t.Fatalf("group rotation did not change readiness identity: %+v", changed)
	}
}
