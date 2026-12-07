package main_test

import (
	"bytes"
	"io"
	"net/http"
	"strings"
	"testing"

	"github.com/onebox-faas/faas/cmd/gregale"
)

// adr: 20261202210153 — `edge rule emergency list` shows the active rules
// and the app's exclusions; exclude and include PUT and DELETE one rule and
// refuse a malformed id before any request.
func TestEdgeRulesWAFEmergencyCommands(t *testing.T) {
	main.ResetJSONOut(t)
	var out bytes.Buffer
	oldOut := (*main.OsStdout)
	(*main.OsStdout) = &out
	t.Cleanup(func() { (*main.OsStdout) = oldOut })

	view := `{"app_id":"a1","rules":[{"id":"GM-0001","title":"Log4Shell JNDI lookup","reference":"CVE-2021-44228","mode":"block","excluded":true,"observed":0,"blocked":17}],
		"exclusions":["GM-0001","GM-0009"],"max_exclusions":50,"window":"7d","matches":"observed"}`
	f := main.AuthedFakeAPI(t, view, http.StatusOK)
	if code := main.CmdEdgeRules([]string{"waf-emergency", "--app", "demo", "--window", "7d"}); code != 0 {
		t.Fatalf("list exit = %d", code)
	}
	if (*f.SawMethod()) != http.MethodGet || (*f.SawPath()) != "/v1/apps/demo/edge-rules/waf-emergency" || (*f.SawQuery()) != "window=7d" {
		t.Fatalf("list request = %s %s?%s", (*f.SawMethod()), (*f.SawPath()), (*f.SawQuery()))
	}
	for _, want := range []string{"GM-0001", "block", "excluded", "CVE-2021-44228", "Log4Shell JNDI lookup", "no longer active): GM-0009",
		"BLOCKED", " 17 ", "over the last 7d", "gregale edge rule waf review --app demo --rule GM-0001"} {
		if !strings.Contains(out.String(), want) {
			t.Errorf("list output lacks %q:\n%s", want, out.String())
		}
	}

	// Counts the server could not read print as "-" with a note.
	out.Reset()
	main.AuthedFakeAPI(t, strings.Replace(view, `"matches":"observed"`, `"matches":"unavailable"`, 1), http.StatusOK)
	if code := main.CmdEdgeRules([]string{"waf-emergency", "--app", "demo"}); code != 0 {
		t.Fatalf("list exit = %d", code)
	}
	if !strings.Contains(out.String(), "unavailable right now") || strings.Contains(out.String(), " 17 ") {
		t.Errorf("unavailable output:\n%s", out.String())
	}

	for _, tc := range []struct {
		verb, method, want string
	}{
		{"waf-emergency-exclude", http.MethodPut, "no longer checks demo"},
		{"waf-emergency-include", http.MethodDelete, "checks demo's requests again"},
	} {
		out.Reset()
		f = main.AuthedFakeAPI(t, view, http.StatusOK)
		if code := main.CmdEdgeRules([]string{tc.verb, "gm-0001", "--app", "demo"}); code != 0 {
			t.Fatalf("%s exit = %d", tc.verb, code)
		}
		if (*f.SawMethod()) != tc.method || (*f.SawPath()) != "/v1/apps/demo/edge-rules/waf-emergency/GM-0001/exclusion" {
			t.Fatalf("%s request = %s %s", tc.verb, (*f.SawMethod()), (*f.SawPath()))
		}
		if !strings.Contains(out.String(), tc.want) {
			t.Errorf("%s output = %q", tc.verb, out.String())
		}
	}

	(*main.OsStdout) = io.Discard
	for name, args := range map[string][]string{
		"no rule":  {"waf-emergency-exclude", "--app", "demo"},
		"CRS id":   {"waf-emergency-exclude", "942100", "--app", "demo"},
		"two ids":  {"waf-emergency-include", "GM-0001", "GM-0002", "--app", "demo"},
		"list arg": {"waf-emergency", "GM-0001", "--app", "demo"},
		"window":   {"waf-emergency", "--app", "demo", "--window", "2d"},
	} {
		f = main.AuthedFakeAPI(t, `{}`, http.StatusOK)
		if code := main.CmdEdgeRules(args); code == 0 || (*f.SawMethod()) != "" {
			t.Errorf("%s: exit %d, request %q; want failure before any request", name, code, (*f.SawMethod()))
		}
	}
}
