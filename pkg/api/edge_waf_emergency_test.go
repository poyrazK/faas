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
