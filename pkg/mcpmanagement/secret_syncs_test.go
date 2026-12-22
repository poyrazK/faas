// adr: 20261218082208

package mcpmanagement

import (
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"testing"

	"github.com/onebox-faas/faas/pkg/api"
)

// The sync tools act on the connection's owner: its organization's routes,
// or the personal ones. apid refuses the other family, so the fake serves
// only the expected one.
func TestSecretSyncToolsUseTheConnectionsOwner(t *testing.T) {
	for _, tc := range []struct{ name, org, base string }{
		{"personal", "", "/v1/secret-syncs"},
		{"organization", "acme", "/v1/orgs/acme/secret-syncs"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			sync := func(id, app string) api.SecretSync {
				return api.SecretSync{ID: id, Source: "doppler:shop/prd", Status: "active", Target: api.SecretSyncTarget{Kind: api.SecretSyncTargetApp, App: app}}
			}
			group := api.SecretSync{ID: "s-group", Target: api.SecretSyncTarget{Kind: api.SecretSyncTargetSecretGroup, Group: "alpha"}}
			var runs []string
			backend := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				w.Header().Set("Content-Type", "application/json")
				write := func(v any) { _ = json.NewEncoder(w).Encode(v) }
				switch r.Method + " " + r.URL.Path {
				case "GET " + tc.base:
					write(api.SecretSyncsResponse{Syncs: []api.SecretSync{sync("s-alpha", "alpha"), sync("s-beta", "beta"), group}})
				case "GET " + tc.base + "/s-alpha":
					s := sync("s-alpha", "alpha")
					write(api.SecretSyncResponse{Sync: &s})
				case "GET " + tc.base + "/s-beta":
					s := sync("s-beta", "beta")
					write(api.SecretSyncResponse{Sync: &s})
				case "GET " + tc.base + "/s-group":
					write(api.SecretSyncResponse{Sync: &group})
				case "POST " + tc.base + "/s-alpha/run", "POST " + tc.base + "/s-beta/run", "POST " + tc.base + "/s-group/run":
					body, _ := io.ReadAll(r.Body)
					runs = append(runs, strings.TrimPrefix(r.URL.Path, tc.base)+" "+strings.TrimSpace(string(body)))
					s := sync("s-alpha", "alpha")
					write(api.SecretSyncResponse{Sync: &s})
				default:
					t.Errorf("unexpected call %s %s", r.Method, r.URL.Path)
					api.WriteProblem(w, api.NewProblem(http.StatusNotFound, api.CodeNotFound, "Not found", ""))
				}
			}))
			defer backend.Close()
			m := &management{client: api.NewClient(backend.URL, "token"), opts: Options{Org: tc.org}}

			out, err := m.listSecretSyncs(t.Context(), secretSyncListArgs{App: "alpha"})
			if err != nil {
				t.Fatal(err)
			}
			syncs := out.(map[string]any)["syncs"].([]api.SecretSync)
			if len(syncs) != 1 || syncs[0].ID != "s-alpha" {
				t.Errorf("list for alpha = %+v; want only s-alpha", syncs)
			}
			if _, err := m.getSecretSync(t.Context(), secretSyncArgs{App: "alpha", SyncID: "s-alpha"}); err != nil {
				t.Errorf("get = %v", err)
			}
			if _, err := m.runSecretSync(t.Context(), secretSyncArgs{App: "alpha", SyncID: "s-alpha"}); err != nil {
				t.Errorf("run = %v", err)
			}
			// App consent covers only the named app's syncs.
			for _, id := range []string{"s-beta", "s-group", ""} {
				if _, err := m.getSecretSync(t.Context(), secretSyncArgs{App: "alpha", SyncID: id}); err == nil {
					t.Errorf("get accepted sync %q for alpha", id)
				}
				if _, err := m.runSecretSync(t.Context(), secretSyncArgs{App: "alpha", SyncID: id}); err == nil {
					t.Errorf("run accepted sync %q for alpha", id)
				}
			}
			// A run here never confirms a large removal.
			if want := []string{"/s-alpha/run {}"}; !slices.Equal(runs, want) {
				t.Errorf("runs = %q; want %q", runs, want)
			}
		})
	}
}
