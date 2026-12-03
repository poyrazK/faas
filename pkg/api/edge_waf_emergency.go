package api

// WAF emergency rules (ADR-20261202210153): platform-managed SecLang rules,
// one per exploit, that operators push as hot config and every gateway
// checks in-path for every app. This file is the rule set's shape and the
// checks that need no rule engine; pkg/edgewaf compiles and frames the
// SecLang itself.

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"regexp"
	"strconv"
	"strings"
	"sync"

	"github.com/google/uuid"
)

// EdgeWAFEmergencyRulesKey is the hot runtime config key holding the rule
// set; every gatewayd-internal applies it.
const EdgeWAFEmergencyRulesKey = "edge_waf_emergency_rules"

// Emergency rule modes. Observe records matches and refuses nothing; block
// answers 403; off keeps the rule in the set without running it (the kill
// switch).
const (
	EdgeWAFEmergencyModeObserve = "observe"
	EdgeWAFEmergencyModeBlock   = "block"
	EdgeWAFEmergencyModeOff     = "off"
)

// EdgeWAFEmergencySecLangIDBase is added to a rule's GM- number to give its
// SecLang id: ModSecurity reserves 1–99,999 for local rules, and CRS uses
// 900,000–999,999, so GM-0001..GM-9999 are 10001..19999.
const EdgeWAFEmergencySecLangIDBase = 10000

// edgeWAFEmergencyNamespace derives each rule's stable UUID, the rule_id its
// matches are recorded under (edge_rule_events.rule_id is a uuid).
var edgeWAFEmergencyNamespace = uuid.MustParse("6f1d3c2a-8b4e-5c7d-9e0f-1a2b3c4d5e6f")

var edgeWAFEmergencyIDPattern = regexp.MustCompile(`^GM-([0-9]{4})$`)

// EdgeWAFEmergencyRule is one emergency rule: Rule is a single SecLang
// SecRule (a chain counts as one) whose id is the rule's SecLang id.
type EdgeWAFEmergencyRule struct {
	ID        string `json:"id"`
	Title     string `json:"title"`
	Reference string `json:"reference"`
	Mode      string `json:"mode"`
	Rule      string `json:"rule"`
}

// EdgeWAFEmergencyRuleSet is the value of the edge_waf_emergency_rules
// runtime config key.
type EdgeWAFEmergencyRuleSet struct {
	Rules []EdgeWAFEmergencyRule `json:"rules"`
}

// EdgeWAFEmergencyNumber returns the number of a GM-NNNN id (1..9999).
func EdgeWAFEmergencyNumber(id string) (int, bool) {
	m := edgeWAFEmergencyIDPattern.FindStringSubmatch(id)
	if m == nil {
		return 0, false
	}
	n, _ := strconv.Atoi(m[1])
	return n, n > 0
}

// SecLangID is the rule's SecLang id, or 0 for a malformed GM id.
func (r EdgeWAFEmergencyRule) SecLangID() int {
	n, ok := EdgeWAFEmergencyNumber(r.ID)
	if !ok {
		return 0
	}
	return EdgeWAFEmergencySecLangIDBase + n
}

// EdgeWAFEmergencyRuleUUID is the stable UUID an emergency rule's matches are
// recorded under.
func EdgeWAFEmergencyRuleUUID(id string) string {
	return uuid.NewSHA1(edgeWAFEmergencyNamespace, []byte(id)).String()
}

var edgeWAFEmergencyUUIDs = sync.OnceValue(func() map[string]string {
	out := make(map[string]string, 9999)
	for n := 1; n <= 9999; n++ {
		id := fmt.Sprintf("GM-%04d", n)
		out[EdgeWAFEmergencyRuleUUID(id)] = id
	}
	return out
})

// EdgeWAFEmergencyRuleIDForUUID maps an event's rule_id back to the
// emergency rule's GM id, retired rules included.
func EdgeWAFEmergencyRuleIDForUUID(ruleUUID string) (string, bool) {
	id, ok := edgeWAFEmergencyUUIDs()[ruleUUID]
	return id, ok
}

// Active reports whether the rule runs (observe or block).
func (r EdgeWAFEmergencyRule) Active() bool {
	return r.Mode == EdgeWAFEmergencyModeObserve || r.Mode == EdgeWAFEmergencyModeBlock
}

// Validate checks the set's shape: ids, modes, titles, references and
// sizes. It does not parse the SecLang; pkg/edgewaf.CompileEmergency does.
func (s EdgeWAFEmergencyRuleSet) Validate() *Problem {
	if len(s.Rules) > EdgeWAFEmergencyRulesMax {
		return ErrValidation(fmt.Sprintf("at most %d WAF emergency rules (got %d)", EdgeWAFEmergencyRulesMax, len(s.Rules)))
	}
	seen := make(map[string]bool, len(s.Rules))
	for _, r := range s.Rules {
		if _, ok := EdgeWAFEmergencyNumber(r.ID); !ok {
			return ErrValidation(fmt.Sprintf("WAF emergency rule id %q must be GM-0001 to GM-9999", r.ID))
		}
		if seen[r.ID] {
			return ErrValidation("duplicate WAF emergency rule " + r.ID)
		}
		seen[r.ID] = true
		switch r.Mode {
		case EdgeWAFEmergencyModeObserve, EdgeWAFEmergencyModeBlock, EdgeWAFEmergencyModeOff:
		default:
			return ErrValidation(fmt.Sprintf("%s: mode must be observe, block or off (got %q)", r.ID, r.Mode))
		}
		if strings.TrimSpace(r.Title) == "" || len(r.Title) > EdgeWAFEmergencyTitleMaxBytes {
			return ErrValidation(fmt.Sprintf("%s: title is required, at most %d characters", r.ID, EdgeWAFEmergencyTitleMaxBytes))
		}
		if strings.TrimSpace(r.Reference) == "" || len(r.Reference) > EdgeWAFEmergencyReferenceMaxBytes {
			return ErrValidation(fmt.Sprintf("%s: reference (CVE or advisory) is required, at most %d characters", r.ID, EdgeWAFEmergencyReferenceMaxBytes))
		}
		if strings.TrimSpace(r.Rule) == "" {
			return ErrValidation(r.ID + ": rule is required")
		}
		if len(r.Rule) > EdgeWAFEmergencyRuleBytes {
			return ErrValidation(fmt.Sprintf("%s: rule is %d bytes, at most %d", r.ID, len(r.Rule), EdgeWAFEmergencyRuleBytes))
		}
		if _, err := EdgeWAFEmergencyRuleFrame(r); err != nil {
			return ErrValidation(fmt.Sprintf("%s: %v", r.ID, err))
		}
	}
	return nil
}

// ParseEdgeWAFEmergencyRuleSet decodes and validates a runtime config value.
// Unknown fields are refused, so a misspelt mode or rule is not dropped.
func ParseEdgeWAFEmergencyRuleSet(raw json.RawMessage) (EdgeWAFEmergencyRuleSet, error) {
	var set EdgeWAFEmergencyRuleSet
	dec := json.NewDecoder(bytes.NewReader(raw))
	dec.DisallowUnknownFields()
	if err := dec.Decode(&set); err != nil {
		return EdgeWAFEmergencyRuleSet{}, fmt.Errorf("%s: %w", EdgeWAFEmergencyRulesKey, err)
	}
	if dec.More() {
		return EdgeWAFEmergencyRuleSet{}, errors.New(EdgeWAFEmergencyRulesKey + ": trailing data after the rule set")
	}
	if prob := set.Validate(); prob != nil {
		return EdgeWAFEmergencyRuleSet{}, errors.New(prob.Detail)
	}
	return set, nil
}

// edgeWAFEmergencyRunningPrefix starts a gateway's failed apply receipt for
// edge_waf_emergency_rules: "[running v7] <error>" says which version the
// gateway runs instead (v0: none). A gateway keeps one receipt per key, so
// without it apid could not tell (ADR-20261202210153 decision 4).
const edgeWAFEmergencyRunningPrefix = "[running v"

// EdgeWAFEmergencyReceiptError is a failed apply's receipt error text,
// naming the version the gateway runs.
func EdgeWAFEmergencyReceiptError(running int64, err error) string {
	return fmt.Sprintf("%s%d] %v", edgeWAFEmergencyRunningPrefix, running, err)
}

// EdgeWAFEmergencyReceiptRunning reads the version a failed receipt says
// the gateway runs; ok is false for a receipt without it (an older gateway).
func EdgeWAFEmergencyReceiptRunning(errText string) (int64, bool) {
	rest, ok := strings.CutPrefix(errText, edgeWAFEmergencyRunningPrefix)
	if !ok {
		return 0, false
	}
	num, _, ok := strings.Cut(rest, "]")
	if !ok {
		return 0, false
	}
	v, err := strconv.ParseInt(num, 10, 64)
	if err != nil || v < 0 {
		return 0, false
	}
	return v, true
}
