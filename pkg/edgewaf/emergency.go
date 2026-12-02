package edgewaf

// WAF emergency rules (ADR-20261202210153): operator SecLang rules checked
// in-path for every app. CompileEmergency checks each rule's frame (one
// SecRule, its GM id, request phases, no actions or operators that act
// beyond matching) and compiles the active rules into one engine; Check runs
// a request through it. The engine runs DetectionOnly: a match never
// disrupts here, the gateway decides from the rule's mode.

import (
	"errors"
	"fmt"
	"slices"
	"strconv"
	"strings"

	coreruleset "github.com/corazawaf/coraza-coreruleset/v4"
	"github.com/corazawaf/coraza/v3"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/gateway"
)

// emergencyActions are the actions an emergency rule may carry: metadata,
// transformations and chaining. Disruptive, flow and variable-setting
// actions (deny, block, allow, redirect, skip, ctl, exec, setvar, ...) are
// Gregale's to decide, and nolog would hide a match from the check.
var emergencyActions = map[string]bool{
	"id": true, "phase": true, "t": true, "msg": true, "logdata": true, "tag": true,
	"severity": true, "chain": true, "capture": true, "multimatch": true, "ver": true,
	"rev": true, "maturity": true, "accuracy": true, "log": true, "auditlog": true, "pass": true,
}

// emergencyOperators are the operators an emergency rule may use: none
// reads a file or runs a program.
var emergencyOperators = map[string]bool{
	"rx": true, "pm": true, "streq": true, "contains": true, "containsword": true,
	"beginswith": true, "endswith": true, "within": true, "strmatch": true,
	"eq": true, "ge": true, "gt": true, "le": true, "lt": true,
	"detectsqli": true, "detectxss": true, "ipmatch": true,
	"validatebyterange": true, "validateurlencoding": true, "validateutf8encoding": true,
}

// EmergencyMatch is one active emergency rule a request matched.
type EmergencyMatch struct {
	Rule api.EdgeWAFEmergencyRule
	// UUID is the rule_id its event is recorded under.
	UUID string
}

// EmergencyEngine is a compiled emergency rule set. The zero value and nil
// match nothing.
type EmergencyEngine struct {
	waf    coraza.WAF
	byID   map[int]api.EdgeWAFEmergencyRule
	active int
}

// Active is the number of rules in observe or block.
func (e *EmergencyEngine) Active() int {
	if e == nil {
		return 0
	}
	return e.active
}

// CompileEmergency validates set and compiles its active rules. A rule that
// is off is still framed, so a rule can be switched on without recompiling
// errors; an error names the rule.
func CompileEmergency(set api.EdgeWAFEmergencyRuleSet) (*EmergencyEngine, error) {
	if prob := set.Validate(); prob != nil {
		return nil, errors.New(prob.Detail)
	}
	e := &EmergencyEngine{byID: map[int]api.EdgeWAFEmergencyRule{}}
	var rules []string
	for _, r := range set.Rules {
		if err := checkEmergencyFrame(r); err != nil {
			return nil, fmt.Errorf("%s: %w", r.ID, err)
		}
		if !r.Active() {
			continue
		}
		e.byID[r.SecLangID()] = r
		e.active++
		rules = append(rules, r.Rule)
	}
	if e.active == 0 {
		return e, nil
	}
	directives := fmt.Sprintf(`Include @coraza.conf-recommended
SecRuleEngine DetectionOnly
SecAuditEngine Off
SecResponseBodyAccess Off
SecRequestBodyLimit %d
SecRequestBodyInMemoryLimit %d
SecRequestBodyLimitAction ProcessPartial
%s`, api.EdgeWAFMaxInlineBodyBytes, api.EdgeWAFMaxInlineBodyBytes, strings.Join(rules, "\n"))
	waf, err := coraza.NewWAF(coraza.NewWAFConfig().WithRootFS(coreruleset.FS).WithDirectives(directives))
	if err != nil {
		return nil, fmt.Errorf("compile WAF emergency rules: %w", err)
	}
	e.waf = waf
	return e, nil
}

// Check returns the active rules s matches, leaving out the GM ids in
// exclude (the app's exclusions).
func (e *EmergencyEngine) Check(s gateway.WAFSample, exclude []string) ([]EmergencyMatch, error) {
	if e == nil || e.waf == nil {
		return nil, nil
	}
	tx := e.waf.NewTransactionWithID(rxTransactionID(s.AppID, txSeq.Add(1)))
	defer func() { _ = tx.Close() }()
	if err := processRequest(tx, s); err != nil {
		return nil, err
	}
	var out []EmergencyMatch
	seen := map[int]bool{}
	for _, m := range tx.MatchedRules() {
		id := m.Rule().ID()
		r, ok := e.byID[id]
		if !ok || seen[id] || slices.Contains(exclude, r.ID) {
			continue
		}
		seen[id] = true
		out = append(out, EmergencyMatch{Rule: r, UUID: api.EdgeWAFEmergencyRuleUUID(r.ID)})
	}
	return out, nil
}

// checkEmergencyFrame checks that r.Rule is one SecRule (with its chain)
// whose first link carries id r.SecLangID() and phase 1 or 2, and that
// every link uses only emergencyActions and emergencyOperators.
func checkEmergencyFrame(r api.EdgeWAFEmergencyRule) error {
	directives, err := seclangDirectives(r.Rule)
	if err != nil {
		return err
	}
	if len(directives) == 0 {
		return errors.New("rule has no SecRule")
	}
	chained := false
	for i, d := range directives {
		if i > 0 && !chained {
			return errors.New("one SecRule per emergency rule: a second rule must be chained to the first")
		}
		args, err := seclangArgs(d)
		if err != nil {
			return err
		}
		if len(args) == 0 || !strings.EqualFold(args[0], "SecRule") {
			return fmt.Errorf("only SecRule is allowed, not %q", firstWord(d))
		}
		if len(args) < 3 || len(args) > 4 {
			return errors.New("SecRule takes variables, an operator and actions")
		}
		if err := checkEmergencyOperator(args[2]); err != nil {
			return err
		}
		actions := map[string]string{}
		if len(args) == 4 {
			if actions, err = seclangActions(args[3]); err != nil {
				return err
			}
		}
		for name := range actions {
			if !emergencyActions[name] {
				return fmt.Errorf("action %q is not allowed: the rule's mode decides what a match does", name)
			}
		}
		_, chained = actions["chain"]
		if i == 0 {
			if got, want := actions["id"], strconv.Itoa(r.SecLangID()); got != want {
				return fmt.Errorf("the SecRule's id must be %s for %s (got %q)", want, r.ID, got)
			}
			if p := strings.Trim(actions["phase"], "'"); p != "1" && p != "2" {
				return fmt.Errorf("phase must be 1 or 2 (request headers or body), got %q", actions["phase"])
			}
			continue
		}
		if _, ok := actions["id"]; ok {
			return errors.New("a chained rule carries no id")
		}
		if _, ok := actions["phase"]; ok {
			return errors.New("a chained rule carries no phase")
		}
	}
	if chained {
		return errors.New("the last rule of the chain still says chain")
	}
	return nil
}

func checkEmergencyOperator(op string) error {
	op = strings.TrimPrefix(strings.TrimSpace(op), "!")
	if !strings.HasPrefix(op, "@") {
		return nil // an implicit @rx
	}
	name := strings.ToLower(strings.Fields(op[1:] + " ")[0])
	if !emergencyOperators[name] {
		return fmt.Errorf("operator @%s is not allowed", name)
	}
	return nil
}

// seclangDirectives splits SecLang text into directives: backslash-newline
// continues a line, and blank and comment lines are dropped.
func seclangDirectives(text string) ([]string, error) {
	var out []string
	var cur strings.Builder
	for _, line := range strings.Split(strings.ReplaceAll(text, "\r\n", "\n"), "\n") {
		trimmed := strings.TrimSpace(line)
		if cur.Len() == 0 && (trimmed == "" || strings.HasPrefix(trimmed, "#")) {
			continue
		}
		if strings.HasSuffix(trimmed, `\`) {
			cur.WriteString(strings.TrimSuffix(trimmed, `\`))
			cur.WriteByte(' ')
			continue
		}
		cur.WriteString(trimmed)
		out = append(out, cur.String())
		cur.Reset()
	}
	if cur.Len() > 0 {
		return nil, errors.New("the rule ends inside a line continuation")
	}
	return out, nil
}

// seclangArgs splits a directive into its arguments: whitespace separates
// them, double quotes group them, and a backslash escapes the next byte
// inside quotes.
func seclangArgs(d string) ([]string, error) {
	var out []string
	var cur strings.Builder
	inQuote, inArg := false, false
	for i := 0; i < len(d); i++ {
		c := d[i]
		switch {
		case inQuote && c == '\\' && i+1 < len(d):
			cur.WriteByte(c)
			cur.WriteByte(d[i+1])
			i++
		case c == '"':
			inQuote, inArg = !inQuote, true
		case !inQuote && (c == ' ' || c == '\t'):
			if inArg {
				out = append(out, cur.String())
				cur.Reset()
				inArg = false
			}
		default:
			cur.WriteByte(c)
			inArg = true
		}
	}
	if inQuote {
		return nil, errors.New("unterminated quote")
	}
	if inArg {
		out = append(out, cur.String())
	}
	return out, nil
}

// seclangActions parses a SecRule's action list into lowercased names and
// raw values; commas inside single quotes do not separate actions.
func seclangActions(s string) (map[string]string, error) {
	out := map[string]string{}
	var cur strings.Builder
	inQuote := false
	flush := func() error {
		a := strings.TrimSpace(cur.String())
		cur.Reset()
		if a == "" {
			return nil
		}
		name, value, _ := strings.Cut(a, ":")
		name = strings.ToLower(strings.TrimSpace(name))
		if name == "" {
			return errors.New("empty action name")
		}
		if name != "t" && name != "tag" {
			if _, dup := out[name]; dup {
				return fmt.Errorf("action %q given twice", name)
			}
		}
		out[name] = strings.TrimSpace(value)
		return nil
	}
	for i := 0; i < len(s); i++ {
		c := s[i]
		switch {
		case c == '\\' && i+1 < len(s):
			cur.WriteByte(c)
			cur.WriteByte(s[i+1])
			i++
		case c == '\'':
			inQuote = !inQuote
			cur.WriteByte(c)
		case c == ',' && !inQuote:
			if err := flush(); err != nil {
				return nil, err
			}
		default:
			cur.WriteByte(c)
		}
	}
	if inQuote {
		return nil, errors.New("unterminated single quote in actions")
	}
	if err := flush(); err != nil {
		return nil, err
	}
	return out, nil
}

func firstWord(s string) string {
	if f := strings.Fields(s); len(f) > 0 {
		return f[0]
	}
	return ""
}
