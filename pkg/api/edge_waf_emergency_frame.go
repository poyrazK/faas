package api

import (
	"errors"
	"fmt"
	"strconv"
	"strings"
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

// EdgeWAFEmergencyRuleFrame checks that r.Rule is one SecRule (with its
// chain) whose first link carries id r.SecLangID() and phase 1 or 2, and
// that every link uses only emergencyActions and emergencyOperators
// (ADR-20261202210153 decision 2), and returns the phase. It parses SecLang
// without compiling it, so apid refuses a rule outside the frame without
// linking the WAF engine; the gateways and gregalectl also compile it.
func EdgeWAFEmergencyRuleFrame(r EdgeWAFEmergencyRule) (phase int, err error) {
	directives, err := seclangDirectives(r.Rule)
	if err != nil {
		return 0, err
	}
	if len(directives) == 0 {
		return 0, errors.New("rule has no SecRule")
	}
	chained := false
	for i, d := range directives {
		if i > 0 && !chained {
			return 0, errors.New("one SecRule per emergency rule: a second rule must be chained to the first")
		}
		// Split the directive exactly as Coraza does (seclang
		// evaluateLine and parseActionOperator), so the actions checked
		// here are the actions Coraza runs.
		name, opts, _ := strings.Cut(d, " ")
		if !strings.EqualFold(name, "SecRule") {
			return 0, fmt.Errorf("only SecRule is allowed, not %q", firstWord(d))
		}
		op, rawActions, err := seclangRuleParts(opts)
		if err != nil {
			return 0, err
		}
		if err := checkEmergencyOperator(op); err != nil {
			return 0, err
		}
		actions, err := seclangActions(rawActions)
		if err != nil {
			return 0, err
		}
		for name := range actions {
			if !emergencyActions[name] {
				return 0, fmt.Errorf("action %q is not allowed: the rule's mode decides what a match does", name)
			}
		}
		_, chained = actions["chain"]
		if i == 0 {
			if got, want := strings.Trim(actions["id"], "'"), strconv.Itoa(r.SecLangID()); got != want {
				return 0, fmt.Errorf("the SecRule's id must be %s for %s (got %q)", want, r.ID, got)
			}
			switch strings.Trim(actions["phase"], "'") {
			case "1":
				phase = 1
			case "2":
				phase = 2
			default:
				return 0, fmt.Errorf("phase must be 1 or 2 (request headers or body), got %q", actions["phase"])
			}
			continue
		}
		if _, ok := actions["id"]; ok {
			return 0, errors.New("a chained rule carries no id")
		}
		if _, ok := actions["phase"]; ok {
			return 0, errors.New("a chained rule carries no phase")
		}
	}
	if chained {
		return 0, errors.New("the last rule of the chain still says chain")
	}
	return phase, nil
}

func checkEmergencyOperator(op string) error {
	op = strings.TrimPrefix(strings.TrimSpace(op), "!")
	if !strings.HasPrefix(op, "@") {
		return nil // an implicit @rx
	}
	fields := strings.Fields(op[1:])
	if len(fields) == 0 {
		return errors.New("the operator name after @ is missing")
	}
	name := strings.ToLower(fields[0])
	if !emergencyOperators[name] {
		return fmt.Errorf("operator @%s is not allowed", name)
	}
	return nil
}

// seclangDirectives splits SecLang text into directives: backslash-newline
// continues a line, and blank and comment lines are dropped.
func seclangDirectives(text string) ([]string, error) {
	// This is Coraza's parseString line for line: blank and comment lines
	// are skipped everywhere, inside a continuation too, and a continued
	// line is joined with no separator. Backtick blocks are refused.
	var out []string
	var cur strings.Builder
	for _, line := range strings.Split(text, "\n") {
		trimmed := strings.TrimSpace(line)
		if trimmed == "" || trimmed[0] == '#' {
			continue
		}
		if strings.ContainsRune(trimmed, '`') {
			return nil, errors.New("backticks are not allowed in an emergency rule")
		}
		if strings.HasSuffix(trimmed, `\`) {
			cur.WriteString(strings.TrimSuffix(trimmed, `\`))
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

// seclangRuleParts splits a SecRule's options (the text after "SecRule ")
// into its operator and action list the way Coraza's parseActionOperator
// does. Anything Coraza would read differently from a plain
// `VARS "operator" "actions"` is refused rather than interpreted: quoted
// variables (Coraza strips every leading and trailing quote of such a
// line), text after the action list, and backslashes or a leading quote in
// the action list, where Coraza's escape rules decide which commas separate
// actions.
func seclangRuleParts(opts string) (op, actions string, err error) {
	data := strings.Trim(opts, " ")
	if strings.HasPrefix(data, `"`) {
		return "", "", errors.New("SecRule variables must not be quoted")
	}
	vars, rest, ok := strings.Cut(data, " ")
	if !ok || vars == "" {
		return "", "", errors.New("SecRule takes variables, an operator and actions")
	}
	rest = strings.TrimLeft(rest, " ")
	if !strings.HasPrefix(rest, `"`) {
		return "", "", errors.New("the SecRule operator must be in double quotes")
	}
	quoted, rest, err := seclangCutQuoted(rest)
	if err != nil {
		return "", "", err
	}
	op = quoted[1 : len(quoted)-1]
	rest = strings.TrimLeft(rest, " ")
	if rest == "" {
		return op, "", nil
	}
	if len(rest) < 2 || rest[0] != '"' || rest[len(rest)-1] != '"' {
		return "", "", errors.New("the SecRule actions must be one double-quoted list")
	}
	actions = rest[1 : len(rest)-1]
	if strings.ContainsAny(actions, "\\\"") {
		return "", "", errors.New("the SecRule action list must not contain a backslash or a double quote")
	}
	if strings.HasPrefix(strings.TrimSpace(actions), "'") {
		return "", "", errors.New("the SecRule action list must start with an action name")
	}
	return op, actions, nil
}

// seclangCutQuoted is Coraza's cutQuotedString: s starts with a double
// quote, and the string ends at the first double quote not escaped by an
// odd run of backslashes.
func seclangCutQuoted(s string) (quoted, rest string, err error) {
	backslashes := 0
	for i := 1; i < len(s); i++ {
		if s[i] != '"' {
			if s[i] == '\\' {
				backslashes++
			} else {
				backslashes = 0
			}
			continue
		}
		if backslashes%2 == 1 {
			backslashes = 0
			continue
		}
		return s[:i+1], s[i+1:], nil
	}
	return "", "", errors.New("unterminated quote")
}

// seclangActions parses a SecRule's action list into lowercased names and
// raw values; commas inside single quotes do not separate actions. The list
// holds no backslash (seclangRuleParts), so this agrees with Coraza's
// parseActions.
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
