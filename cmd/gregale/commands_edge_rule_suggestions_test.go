package main_test

import (
	"bytes"
	"net/http"
	"strings"
	"testing"

	"github.com/onebox-faas/faas/cmd/gregale"
)

// adr: 20261020105000 — `edge-rules suggest` reads the suggestions route and prints
// each with a recipe command that adds it, quoting glob paths and leaving a
// placeholder for required parameters the suggestion cannot fill.
func TestEdgeRulesSuggestCommand(t *testing.T) {
	main.ResetJSONOut(t)
	var buf bytes.Buffer
	oldOut := (*main.OsStdout)
	(*main.OsStdout) = &buf
	t.Cleanup(func() { (*main.OsStdout) = oldOut })

	f := main.AuthedFakeAPI(t, `{"window":"7d","since":"2026-10-07T00:00:00Z","suggestions":[
		{"recipe":"rate-limit-path","title":"Rate-limit a path","reason":"POST /login received 900 requests in the last 7 days.","params":{"path":"/login","methods":"POST"},
		 "alternative":{"recipe":"challenge-path","title":"Challenge visitors on a path","params":{"path":"/login"}}},
		{"recipe":"allow-ips-only","title":"Allow only my IPs","reason":"/admin received 30 requests.","params":{"path":"/admin/**"}}
	]}`, http.StatusOK)
	if code := main.CmdEdgeRules([]string{"suggest", "--app", "demo"}); code != 0 {
		t.Fatalf("exit = %d", code)
	}
	if (*f.SawMethod()) != http.MethodGet || (*f.SawPath()) != "/v1/apps/demo/edge-rules/suggestions" {
		t.Fatalf("request = %s %s", (*f.SawMethod()), (*f.SawPath()))
	}
	out := buf.String()
	for _, want := range []string{
		"POST /login received 900 requests",
		"gregale edge rule recipe apply rate-limit-path --app demo --set methods=POST --set path=/login",
		"Or challenge visitors on a path: gregale edge rule recipe apply challenge-path --app demo --set path=/login",
		"gregale edge rule recipe apply allow-ips-only --app demo --set 'path=/admin/**' --set cidrs=<cidrs>",
	} {
		if !strings.Contains(out, want) {
			t.Errorf("output missing %q:\n%s", want, out)
		}
	}

	buf.Reset()
	main.AuthedFakeAPI(t, `{"window":"7d","since":"2026-10-07T00:00:00Z","suggestions":[]}`, http.StatusOK)
	if code := main.CmdEdgeRules([]string{"suggest", "--app", "demo"}); code != 0 || !strings.Contains(buf.String(), "No suggested protections for demo") {
		t.Fatalf("empty: exit %d, output %q", code, buf.String())
	}

	f = main.AuthedFakeAPI(t, `{}`, http.StatusOK)
	if code := main.CmdEdgeRules([]string{"suggest", "--app", "demo", "extra"}); code == 0 || (*f.SawMethod()) != "" {
		t.Fatalf("extra positional: exit %d, request %q; want failure before any request", code, (*f.SawMethod()))
	}
}

// adr: 20261020105000 amendment 2 — the WAF recipe is added in observe mode,
// and a WAF rule whose review is clean gets the update that switches it to
// block, with paranoia level 1 and enforce mode when it needs them.
func TestEdgeRulesSuggestWAFAdoption(t *testing.T) {
	main.ResetJSONOut(t)
	var buf bytes.Buffer
	oldOut := (*main.OsStdout)
	(*main.OsStdout) = &buf
	t.Cleanup(func() { (*main.OsStdout) = oldOut })

	main.AuthedFakeAPI(t, `{"window":"7d","since":"2026-11-24T00:00:00Z","suggestions":[
		{"recipe":"inspect-attacks","title":"Inspect requests for attacks (WAF)","reason":"The app received 210 POST, PUT, PATCH or DELETE requests in the last 7 days, and no WAF inspects them."}
	],"waf_promotions":[
		{"rule_id":"r1","rule_name":"api waf","mode":"observe","rule_mode":"enforce","paranoia_level":1,"reason":"No detections in the last 7 days."},
		{"rule_id":"r2","mode":"warn","rule_mode":"log","paranoia_level":2,"reason":"8 sampled detections in the last 7 days."}
	]}`, http.StatusOK)
	if code := main.CmdEdgeRules([]string{"suggest", "--app", "demo"}); code != 0 {
		t.Fatalf("exit = %d", code)
	}
	out := buf.String()
	for _, want := range []string{
		"Add in observe mode: gregale edge rule recipe apply inspect-attacks --app demo",
		"WAF rules ready to block:",
		"api waf (r1) — observe mode",
		"Switch to block: gregale edge rule update r1 --app demo --kind waf --waf-mode block\n",
		"Review: gregale edge rule waf-review --app demo",
		"Switch to block: gregale edge rule update r2 --app demo --kind waf --waf-mode block --waf-paranoia-level 1 --mode enforce",
	} {
		if !strings.Contains(out, want) {
			t.Errorf("output missing %q:\n%s", want, out)
		}
	}
}
