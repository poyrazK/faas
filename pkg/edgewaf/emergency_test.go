package edgewaf

import (
	"net/http"
	"strings"
	"testing"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/gateway"
)

func emergencyRule(id, mode, rule string) api.EdgeWAFEmergencyRule {
	return api.EdgeWAFEmergencyRule{ID: id, Title: "test " + id, Reference: "CVE-2026-0001", Mode: mode, Rule: rule}
}

const jndiRule = `SecRule REQUEST_HEADERS "@contains ${jndi:" "id:10001,phase:1,t:none,t:lowercase,msg:'JNDI lookup in a header'"`

func emergencySample(header map[string]string, uri string, body string) gateway.WAFSample {
	h := http.Header{}
	for k, v := range header {
		h.Set(k, v)
	}
	s := gateway.WAFSample{AppID: "app-1", Method: "GET", Host: "shop.example.com", URI: uri, Proto: "HTTP/1.1", Header: h, ClientIP: "203.0.113.7"}
	if body != "" {
		s.Method, s.Body = "POST", []byte(body)
		s.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	}
	return s
}

// adr: 20261202210153 — an active emergency rule matches in-path for any
// app; an app's exclusion and the off mode stop it.
func TestEmergencyEngineMatches(t *testing.T) {
	chain := `SecRule REQUEST_URI "@beginsWith /api/upload" "id:10002,phase:2,chain,msg:'path traversal in upload'"
  SecRule ARGS_POST:name "@contains ../" "t:urlDecodeUni"`
	e, err := CompileEmergency(api.EdgeWAFEmergencyRuleSet{Rules: []api.EdgeWAFEmergencyRule{
		emergencyRule("GM-0001", api.EdgeWAFEmergencyModeBlock, jndiRule),
		emergencyRule("GM-0002", api.EdgeWAFEmergencyModeObserve, chain),
		emergencyRule("GM-0003", api.EdgeWAFEmergencyModeOff, `SecRule REQUEST_URI "@contains /" "id:10003,phase:1"`),
	}})
	if err != nil {
		t.Fatal(err)
	}
	if e.Active() != 2 {
		t.Fatalf("active = %d, want 2", e.Active())
	}
	ids := func(ms []EmergencyMatch) string {
		var out []string
		for _, m := range ms {
			out = append(out, m.Rule.ID+"/"+m.Rule.Mode)
		}
		return strings.Join(out, ",")
	}
	for name, tc := range map[string]struct {
		s       gateway.WAFSample
		exclude []string
		want    string
	}{
		"jndi header":         {emergencySample(map[string]string{"User-Agent": "${JNDI:ldap://x/a}"}, "/", ""), nil, "GM-0001/block"},
		"excluded":            {emergencySample(map[string]string{"User-Agent": "${jndi:ldap://x/a}"}, "/", ""), []string{"GM-0001"}, ""},
		"clean":               {emergencySample(map[string]string{"User-Agent": "curl/8"}, "/", ""), nil, ""},
		"chain in body":       {emergencySample(nil, "/api/upload", "name=..%2F..%2Fetc%2Fpasswd"), nil, "GM-0002/observe"},
		"chain, other path":   {emergencySample(nil, "/api/other", "name=../x"), nil, ""},
		"off rule never runs": {emergencySample(nil, "/anything", ""), nil, ""},
	} {
		got, err := e.Check(tc.s, tc.exclude)
		if err != nil {
			t.Fatalf("%s: %v", name, err)
		}
		if ids(got) != tc.want {
			t.Errorf("%s: matches = %q, want %q", name, ids(got), tc.want)
		}
		for _, m := range got {
			if m.UUID != api.EdgeWAFEmergencyRuleUUID(m.Rule.ID) {
				t.Errorf("%s: uuid %s", name, m.UUID)
			}
		}
	}

	var none *EmergencyEngine
	if got, err := none.Check(emergencySample(nil, "/", ""), nil); err != nil || got != nil || none.Active() != 0 {
		t.Fatalf("nil engine: %v %v", got, err)
	}
	empty, err := CompileEmergency(api.EdgeWAFEmergencyRuleSet{})
	if err != nil || empty.Active() != 0 {
		t.Fatalf("empty set: %v", err)
	}
}

// adr: 20261202210153 — the frame: one SecRule with the GM id, request
// phases, and no action or operator that acts beyond matching.
func TestEmergencyFrameRefusals(t *testing.T) {
	for name, rule := range map[string]string{
		"wrong id":          `SecRule ARGS "@rx x" "id:10009,phase:1"`,
		"no id":             `SecRule ARGS "@rx x" "phase:1"`,
		"response phase":    `SecRule ARGS "@rx x" "id:10001,phase:3"`,
		"no phase":          `SecRule ARGS "@rx x" "id:10001"`,
		"deny":              `SecRule ARGS "@rx x" "id:10001,phase:1,deny,status:403"`,
		"ctl":               `SecRule ARGS "@rx x" "id:10001,phase:1,ctl:ruleEngine=Off"`,
		"setvar":            `SecRule ARGS "@rx x" "id:10001,phase:1,setvar:tx.anomaly_score=+5"`,
		"nolog":             `SecRule ARGS "@rx x" "id:10001,phase:1,nolog"`,
		"SecAction":         `SecAction "id:10001,phase:1,pass"`,
		"engine directive":  "SecRuleEngine Off\n" + `SecRule ARGS "@rx x" "id:10001,phase:1"`,
		"two rules":         `SecRule ARGS "@rx x" "id:10001,phase:1"` + "\n" + `SecRule ARGS "@rx y" "id:10001,phase:1"`,
		"chained id":        `SecRule ARGS "@rx x" "id:10001,phase:1,chain"` + "\n" + `SecRule ARGS "@rx y" "id:10002"`,
		"dangling chain":    `SecRule ARGS "@rx x" "id:10001,phase:1,chain"`,
		"inspectFile":       `SecRule FILES_TMPNAMES "@inspectFile /bin/sh" "id:10001,phase:2"`,
		"pmFromFile":        `SecRule ARGS "@pmFromFile words.txt" "id:10001,phase:2"`,
		"unterminated":      `SecRule ARGS "@rx x "id:10001,phase:1"`,
		"compile failure":   `SecRule ARGS "@rx (" "id:10001,phase:1"`,
		"unknown transform": `SecRule ARGS "@rx x" "id:10001,phase:1,t:nope"`,
	} {
		if _, err := CompileEmergency(api.EdgeWAFEmergencyRuleSet{Rules: []api.EdgeWAFEmergencyRule{
			emergencyRule("GM-0001", api.EdgeWAFEmergencyModeObserve, rule),
		}}); err == nil {
			t.Errorf("%s: compiled, want a refusal", name)
		}
	}
	// A rule that is off is framed too, so switching it on cannot fail on
	// its frame.
	if _, err := CompileEmergency(api.EdgeWAFEmergencyRuleSet{Rules: []api.EdgeWAFEmergencyRule{
		emergencyRule("GM-0001", api.EdgeWAFEmergencyModeOff, `SecRule ARGS "@rx x" "id:10001,phase:1,deny"`),
	}}); err == nil {
		t.Error("an off rule with deny compiled")
	}
}

// adr: 20261202210153 — the set's shape.
func TestEmergencyRuleSetValidate(t *testing.T) {
	ok := emergencyRule("GM-0001", api.EdgeWAFEmergencyModeObserve, jndiRule)
	for name, set := range map[string][]api.EdgeWAFEmergencyRule{
		"bad id":       {emergencyRule("GM-1", "observe", jndiRule)},
		"zero id":      {emergencyRule("GM-0000", "observe", jndiRule)},
		"duplicate":    {ok, ok},
		"bad mode":     {emergencyRule("GM-0001", "warn", jndiRule)},
		"no reference": {{ID: "GM-0001", Title: "t", Mode: "observe", Rule: jndiRule}},
		"too big":      {emergencyRule("GM-0001", "observe", strings.Repeat("x", api.EdgeWAFEmergencyRuleBytes+1))},
	} {
		if prob := (api.EdgeWAFEmergencyRuleSet{Rules: set}).Validate(); prob == nil {
			t.Errorf("%s: valid, want a problem", name)
		}
	}
	many := make([]api.EdgeWAFEmergencyRule, api.EdgeWAFEmergencyRulesMax+1)
	if prob := (api.EdgeWAFEmergencyRuleSet{Rules: many}).Validate(); prob == nil {
		t.Error("too many rules valid")
	}
	if a, b := api.EdgeWAFEmergencyRuleUUID("GM-0001"), api.EdgeWAFEmergencyRuleUUID("GM-0002"); a == b || a != api.EdgeWAFEmergencyRuleUUID("GM-0001") {
		t.Errorf("uuids not stable and distinct: %s %s", a, b)
	}
}
