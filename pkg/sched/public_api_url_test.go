// adr: 20261018101500 — amendment 2026-10-31: workloads learn the installation's API URL.
package sched_test

import (
	"testing"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/fcvm"
	"github.com/onebox-faas/faas/pkg/sched"
	"github.com/onebox-faas/faas/pkg/state"
)

func TestEngineHandsWorkloadsThePublicAPIURL(t *testing.T) {
	base := []fcvm.APIEnvEntry{{Key: api.PlatformAppIDEnv, Value: "app"}}
	urlEntry := func(v string) fcvm.APIEnvEntry { return fcvm.APIEnvEntry{Key: api.PublicAPIURLEnv, Value: v} }
	manifestApp := state.App{}
	manifestApp.Manifest.Env = map[string]string{api.PublicAPIURLEnv: "https://manifest.example"}
	configured := new(sched.Engine).WithPublicAPIURL(" https://api.example.test/ ")
	for _, tc := range []struct {
		name   string
		engine *sched.Engine
		app    state.App
		env    []fcvm.APIEnvEntry
		want   []fcvm.APIEnvEntry
	}{
		// cmd/schedd derives the URL (hostidentity.PublicAPIURL); an
		// installation without one hands none rather than another's API.
		{"unconfigured adds nothing", new(sched.Engine), state.App{}, base, base},
		{"configured URL, trimmed", configured, state.App{}, base, append(base, urlEntry("https://api.example.test"))},
		{"app variable kept", configured, state.App{}, append(base, urlEntry("https://mine.example")), append(base, urlEntry("https://mine.example"))},
		// api_env outranks manifest env in the guest, so the platform
		// value must not be added over a manifest one.
		{"manifest value kept", configured, manifestApp, base, base},
	} {
		t.Run(tc.name, func(t *testing.T) {
			env := append([]fcvm.APIEnvEntry(nil), tc.env...)
			got := tc.engine.XWithPublicAPIURL(tc.app, env)
			if len(got) != len(tc.want) {
				t.Fatalf("env = %v, want %v", got, tc.want)
			}
			for i := range got {
				if got[i] != tc.want[i] {
					t.Fatalf("env = %v, want %v", got, tc.want)
				}
			}
		})
	}
}
