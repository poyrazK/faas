package main_test

import (
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/onebox-faas/faas/cmd/gregale"
	"github.com/onebox-faas/faas/pkg/api"
)

// startOrgRound2Sink serves the member list and seat usage of a Free
// organization "acme".
func startOrgRound2Sink(t *testing.T) {
	t.Helper()
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/v1/orgs/acme/members":
			main.WriteJSONTest(w, api.ListMembersResponse{Members: []api.OrgMemberResponse{{AccountID: "a-1", Email: "owner@acme.test", Role: "owner"}}})
		case "/v1/orgs/acme/seat_usage":
			main.WriteJSONTest(w, api.SeatUsageResponse{Used: 1, Limit: 0, Plan: "free"})
		default:
			w.WriteHeader(http.StatusNotFound)
		}
	}))
	t.Cleanup(srv.Close)
	t.Setenv("FAAS_API", srv.URL)
	t.Setenv("FAAS_TOKEN", "fp_live_x")
	main.ResetJSONOut(t)
}

// TestOrgMembersListTakesOrgFlag pins ADR-20261128120000: `org members list`
// takes --org like the other member commands, and the slug argument still
// works.
func TestOrgMembersListTakesOrgFlag(t *testing.T) {
	for _, args := range [][]string{
		{"org", "members", "list", "--org", "acme"},
		{"org", "members", "list", "acme"},
	} {
		startOrgRound2Sink(t)
		stdout, restore := main.CaptureStdout(t)
		_, restoreErr := main.CaptureStderr(t)
		code := main.Run(args)
		restoreErr()
		restore()
		if code != 0 || !strings.Contains(stdout.String(), "owner@acme.test") {
			t.Fatalf("%v = %d, stdout %q", args, code, stdout.String())
		}
	}
}

// TestOrgSeatUsageOnFreeNamesTheUpgrade: Free shows the owner's seat and the
// upgrade, not "1 used of 0".
func TestOrgSeatUsageOnFreeNamesTheUpgrade(t *testing.T) {
	startOrgRound2Sink(t)
	stdout, restore := main.CaptureStdout(t)
	defer restore()
	_, restoreErr := main.CaptureStderr(t)
	defer restoreErr()
	if code := main.Run([]string{"org", "usage", "--org", "acme"}); code != 0 {
		t.Fatalf("org usage = %d", code)
	}
	out := stdout.String()
	if strings.Contains(out, "1 used of 0") || !strings.Contains(out, "billing plan hobby") {
		t.Fatalf("stdout = %q, want the owner-only line and the upgrade", out)
	}
}
