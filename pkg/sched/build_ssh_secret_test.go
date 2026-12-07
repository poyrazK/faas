// adr: 20261207173000
package sched_test

import (
	"testing"

	"github.com/onebox-faas/faas/pkg/sched"
	"github.com/onebox-faas/faas/pkg/state"
)

// Compose build.ssh keys are app secrets named BUILD_SSH_KEY*. The build
// resolves them, but the wake must not put a deploy key into the serving
// process's environment unless the app asks for it by name.
func TestBuildSSHKeysStayOutOfRuntimeEnv(t *testing.T) {
	const account, app, scope = "acct", "app", "default"
	row := func(key string) state.AppSecret {
		return state.AppSecret{AccountID: account, AppID: app, Scope: scope, Key: key, Ciphertext: []byte("sealed-" + key)}
	}
	snapshot := state.RuntimeAppValuesSnapshot{
		Secrets:          []state.AppSecret{row("API_TOKEN"), row("BUILD_SSH_KEY"), row("BUILD_SSH_KEY_GITHUB")},
		InheritedSecrets: []state.ProjectEnvironmentSecret{{Key: "BUILD_SSH_KEY_SHARED", Ciphertext: []byte("sealed-shared")}},
	}
	snapshot.AccountID, snapshot.AppID, snapshot.Scope = account, app, scope

	entries, err := sched.RuntimeMainSecretEntries(snapshot, state.AppEnvironmentSecretIntent{})
	if err != nil {
		t.Fatal(err)
	}
	delivered := map[string]bool{}
	for _, entry := range entries {
		delivered[entry.Key] = true
	}
	if !delivered["API_TOKEN"] {
		t.Fatalf("API_TOKEN not delivered: %+v", entries)
	}
	for _, key := range []string{"BUILD_SSH_KEY", "BUILD_SSH_KEY_GITHUB", "BUILD_SSH_KEY_SHARED"} {
		if delivered[key] {
			t.Fatalf("%s reached the runtime env", key)
		}
		got, missing, err := state.ResolveRuntimeSecretSources(snapshot, state.AppEnvironmentSecretIntent{}, []string{key})
		if err != nil || len(missing) != 0 || len(got) != 1 {
			t.Fatalf("%s: build resolved %+v missing %v err %v", key, got, missing, err)
		}
	}

	// An explicit reference is the app asking for the key at runtime.
	intent := state.AppEnvironmentSecretIntent{References: map[string]string{"GIT_KEY": "secret:BUILD_SSH_KEY"}}
	entries, err = sched.RuntimeMainSecretEntries(snapshot, intent)
	if err != nil {
		t.Fatal(err)
	}
	for _, entry := range entries {
		if entry.Key == "GIT_KEY" {
			return
		}
	}
	t.Fatalf("explicit reference GIT_KEY not delivered: %+v", entries)
}
