package api

import (
	"strings"
	"testing"
)

// adr: 20261202210153 — apid parses the runtime config value with
// ParseEdgeWAFEmergencyRuleSet, so a rule outside the frame (a disruptive
// action, the wrong id, a response phase) is refused before it is stored,
// not only when the gateways compile it.
func TestParseEdgeWAFEmergencyRuleSetChecksFrame(t *testing.T) {
	const ok = `{"rules":[{"id":"GM-0001","title":"t","reference":"CVE-2021-44228","mode":"block","rule":"SecRule REQUEST_HEADERS \"@contains ${jndi:\" \"id:10001,phase:1\""}]}`
	if _, err := ParseEdgeWAFEmergencyRuleSet([]byte(ok)); err != nil {
		t.Fatalf("framed rule refused: %v", err)
	}
	for name, rule := range map[string]string{
		"deny":           `SecRule ARGS \"@rx x\" \"id:10001,phase:1,deny\"`,
		"wrong id":       `SecRule ARGS \"@rx x\" \"id:10002,phase:1\"`,
		"response phase": `SecRule ARGS \"@rx x\" \"id:10001,phase:4\"`,
		"SecAction":      `SecAction \"id:10001,phase:1,pass\"`,
	} {
		raw := strings.Replace(ok, `SecRule REQUEST_HEADERS \"@contains ${jndi:\" \"id:10001,phase:1\"`, rule, 1)
		if _, err := ParseEdgeWAFEmergencyRuleSet([]byte(raw)); err == nil || !strings.Contains(err.Error(), "GM-0001") {
			t.Errorf("%s: err = %v, want a refusal naming GM-0001", name, err)
		}
	}
}

// adr: 20261202210153 — the frame check splits lines as Coraza does: blank
// and comment lines inside a line continuation are skipped and the lines
// joined with no space, so a "second rule" after a trailing backslash is
// read as the first rule's actions, ctl included, and refused.
func TestEdgeWAFEmergencyRuleFrameContinuations(t *testing.T) {
	for name, tc := range map[string]struct {
		rule string
		ok   bool
	}{
		"continued rule":                   {"SecRule ARGS \"@rx x\" \\\n  \"id:10001,phase:1,t:none\"", true},
		"comment between rules of a chain": {"SecRule ARGS \"@rx x\" \"id:10001,phase:1,chain\"\n# second\nSecRule ARGS \"@rx y\" \"t:none\"", true},
		"empty operator":                   {`SecRule ARGS "@" "id:10001,phase:1"`, false},
		"empty negated operator":           {`SecRule ARGS "!@" "id:10001,phase:1"`, false},
		"continuation over a blank line":   {`SecRule ARGS "@rx x" "id:10001,phase:1,chain,tag:x"\` + "\n\n" + `SecRule ARGS "@rx ,ctl:ruleRemoveById=10002,tag:" "t:none"`, false},
		"continuation over a comment line": {`SecRule ARGS "@rx x" "id:10001,phase:1,chain,tag:x"\` + "\n# note\n" + `SecRule ARGS "@rx ,ctl:ruleRemoveById=10002,tag:" "t:none"`, false},
		"backticks":                        {"SecRule ARGS \"@rx x\" `\n\"id:10001,phase:1\"\n`", false},
	} {
		_, err := EdgeWAFEmergencyRuleFrame(EdgeWAFEmergencyRule{ID: "GM-0001", Mode: EdgeWAFEmergencyModeObserve, Rule: tc.rule})
		if (err == nil) != tc.ok {
			t.Errorf("%s: err = %v, want ok=%v", name, err, tc.ok)
		}
	}
}
