package main_test

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"

	"github.com/onebox-faas/faas/cmd/gregale"
)

// TestOrgOwnerActionsOpenTheBrowser pins ADR-20261128150000: `org owner set`
// and `org delete` hand off to the dashboard's confirm page instead of
// sending the CLI's key, which the API always refuses for these actions.
func TestOrgOwnerActionsOpenTheBrowser(t *testing.T) {
	for _, tc := range []struct {
		args []string
		want string
	}{
		{args: []string{"--json", "org", "owner", "set", "--org", "acme", "--to", "6f1c2a8e-1d2b-4c3d-9e8f-0a1b2c3d4e5f"}, want: "/dashboard/orgs/acme/transfer?to=6f1c2a8e-1d2b-4c3d-9e8f-0a1b2c3d4e5f"},
		{args: []string{"--json", "org", "delete", "acme", "--yes"}, want: "/dashboard/orgs/acme/delete"},
		{args: []string{"--json", "org", "convert", "--org", "acme"}, want: "/dashboard/orgs/acme/convert"},
		// ADR-20261129140000: moving a project or app into an organization.
		{args: []string{"--json", "project", "move", "shop", "--to-org", "acme"}, want: "/dashboard/orgs/acme/move?kind=project&name=shop"},
		{args: []string{"--json", "app", "move", "api", "--to-org", "acme", "--from-org", "labs"}, want: "/dashboard/orgs/acme/move?from=labs&kind=app&name=api"},
		// ADR-20261201201442: adding and removing an owner hand off too.
		{args: []string{"--json", "org", "owner", "grant", "--org", "acme", "--member", "6f1c2a8e-1d2b-4c3d-9e8f-0a1b2c3d4e5f"}, want: "/dashboard/orgs/acme/owners/add?member=6f1c2a8e-1d2b-4c3d-9e8f-0a1b2c3d4e5f"},
		{args: []string{"--json", "org", "owner", "revoke", "--org", "acme", "--member", "6f1c2a8e-1d2b-4c3d-9e8f-0a1b2c3d4e5f"}, want: "/dashboard/orgs/acme/owners/remove?member=6f1c2a8e-1d2b-4c3d-9e8f-0a1b2c3d4e5f"},
	} {
		var calls atomic.Int32
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
			calls.Add(1)
			w.WriteHeader(http.StatusForbidden)
		}))
		t.Setenv("FAAS_API", srv.URL)
		t.Setenv("FAAS_TOKEN", "fp_live_x")
		main.ResetJSONOut(t)
		stdout, restore := main.CaptureStdout(t)
		_, restoreErr := main.CaptureStderr(t)
		code := main.Run(tc.args)
		restoreErr()
		restore()
		srv.Close()
		var out struct {
			URL             string `json:"url"`
			RequiresBrowser bool   `json:"requires_browser"`
		}
		if err := json.Unmarshal(stdout.Bytes(), &out); err != nil {
			t.Fatalf("%v: decode %q: %v", tc.args, stdout.String(), err)
		}
		if code != 0 || !out.RequiresBrowser || !strings.HasSuffix(out.URL, tc.want) {
			t.Fatalf("%v = %d %+v, want a browser hand-off to %s", tc.args, code, out, tc.want)
		}
		if calls.Load() != 0 {
			t.Fatalf("%v sent %d API request(s); want none", tc.args, calls.Load())
		}
	}
}
