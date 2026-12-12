package main

import (
	"io"
	"net/http"
	"testing"

	"github.com/onebox-faas/faas/pkg/internalmail"
)

// adr: 20261209094951

func TestTenantCommands(t *testing.T) {
	ns := "t-0123456789abcdef0123456789abcdef"
	audit := []string{"--request-id", "11111111-1111-4111-8111-111111111111", "--actor", "operator.test", "--reason", "abuse_reviewed", "--evidence", "ticket:123"}
	for _, tc := range []struct {
		args          []string
		method, route string
	}{
		{[]string{"tenants", "list", "--limit", "5"}, http.MethodGet, internalmail.TenantStandingPath + "?limit=5"},
		{[]string{"tenants", "standing", "--namespace", ns}, http.MethodGet, internalmail.TenantStandingPath + "/" + ns + "/standing"},
		{append([]string{"tenants", "suspend", "--namespace", ns}, audit...), http.MethodPost, internalmail.TenantStandingPath + "/" + ns + "/suspend"},
		{append([]string{"tenants", "resume", "--namespace", ns, "--expected-revision", "2", "--confirmed-reviewed"}, audit...), http.MethodPost, internalmail.TenantStandingPath + "/" + ns + "/resume"},
	} {
		cmd, err := parseCommand(tc.args, io.Discard)
		if err != nil || cmd.method != tc.method || cmd.route != tc.route {
			t.Fatal(tc.args, cmd, err)
		}
	}
	for _, args := range [][]string{
		{"tenants", "standing", "--namespace", "t-short"},
		{"tenants", "suspend", "--namespace", ns},
		append([]string{"tenants", "resume", "--namespace", ns, "--expected-revision", "2"}, audit...),
		append([]string{"tenants", "resume", "--namespace", ns, "--confirmed-reviewed"}, audit...),
		{"tenants", "delete", "--namespace", ns},
	} {
		if _, err := parseCommand(args, io.Discard); err == nil {
			t.Fatal("accepted", args)
		}
	}
}
