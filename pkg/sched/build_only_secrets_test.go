// adr: 20261209114649 — build-only secrets never reach a woken workload.
package sched_test

import (
	"slices"
	"testing"

	"github.com/onebox-faas/faas/pkg/sched"
	"github.com/onebox-faas/faas/pkg/state"
)

func TestWakeWithholdsBuildOnlySecrets(t *testing.T) {
	row := func(key, class string) state.AppSecret {
		return state.AppSecret{AccountID: "acct", AppID: "app", Scope: "default", Key: key,
			Ciphertext: []byte("sealed-" + key), SecretClass: class}
	}
	rows := []state.AppSecret{row("API_KEY", state.SecretClassPersistent), row("NPM_TOKEN", state.SecretClassBuild)}
	for _, tc := range []struct {
		name   string
		grants map[string]string
		want   []string
	}{
		{name: "every secret", want: []string{"API_KEY"}},
		// A grant that names a secret later flagged build-only withholds it
		// instead of failing the wake.
		{name: "explicit grant", grants: map[string]string{"API_KEY": "secret:API_KEY", "NPM_TOKEN": "secret:NPM_TOKEN"}, want: []string{"API_KEY"}},
		{name: "grant of only the build secret", grants: map[string]string{"TOKEN": "secret:NPM_TOKEN"}, want: []string{}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			got, err := sched.SealedEnvKeysFromRows(rows, "acct", "app", "default", tc.grants)
			if err != nil {
				t.Fatalf("wake selection failed: %v", err)
			}
			if !slices.Equal(got, tc.want) {
				t.Fatalf("delivered %v; want %v", got, tc.want)
			}
		})
	}
}
