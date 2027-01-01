package agenttools

import (
	"encoding/json"
	"errors"
	"fmt"
	"math/big"
	"slices"
	"strings"
	"unicode/utf8"

	"github.com/onebox-faas/faas/pkg/api"
)

// CheckRules refuses rules and limits that could not work
// (ADR-20261228090000). Usable reports whether the policy allows the tool or
// asks about it.
func CheckRules(rules []api.AgentToolRule, limits []api.AgentToolLimit, usable func(tool string) bool) error {
	if n := len(rules) + len(limits); n > api.AgentPolicyToolRulesMax {
		return fmt.Errorf("%d tool rules and limits exceed the limit of %d per agent version (AgentPolicyToolRulesMax)", n, api.AgentPolicyToolRulesMax)
	}
	for i, r := range rules {
		if err := checkRuleShape(r, usable); err != nil {
			return fmt.Errorf("rule %d: %w", i+1, err)
		}
	}
	var limited []string
	for i, l := range limits {
		err := checkLimitShape(l, usable)
		if err == nil && slices.Contains(limited, l.Tool) {
			err = fmt.Errorf("%s has a limit already", l.Tool)
		}
		if err != nil {
			return fmt.Errorf("limit %d: %w", i+1, err)
		}
		limited = append(limited, l.Tool)
	}
	return nil
}

func checkTool(tool string, usable func(string) bool) error {
	if tool == "" {
		return errors.New("tool is required")
	}
	if !usable(tool) {
		return fmt.Errorf("%s must be a tool the policy allows or approves; a denied tool is never offered", tool)
	}
	return nil
}

func checkRuleShape(r api.AgentToolRule, usable func(string) bool) error {
	if err := checkTool(r.Tool, usable); err != nil {
		return err
	}
	switch {
	case r.Mode != api.AgentCapabilityAllow && r.Mode != api.AgentCapabilityApprove && r.Mode != api.AgentCapabilityDeny:
		return fmt.Errorf("mode must be %s, %s or %s", api.AgentCapabilityAllow, api.AgentCapabilityApprove, api.AgentCapabilityDeny)
	case len(r.When) == 0:
		return errors.New("when needs a condition; set the tool's own mode for every call")
	case len(r.When) > api.AgentToolRuleConditionsMax:
		return fmt.Errorf("when has %d conditions; at most %d are allowed", len(r.When), api.AgentToolRuleConditionsMax)
	}
	for _, c := range r.When {
		if err := checkConditionShape(c); err != nil {
			return err
		}
	}
	return checkText("reason", r.Reason)
}

func checkConditionShape(c api.AgentToolCondition) error {
	if err := checkArgument(c.Argument); err != nil {
		return err
	}
	if !slices.Contains(api.AgentToolOps, c.Op) {
		return fmt.Errorf("%s: op must be one of %s", c.Argument, strings.Join(api.AgentToolOps, ", "))
	}
	v, err := decodeStrict(c.Value)
	if err != nil {
		return fmt.Errorf("%s: value is required", c.Argument)
	}
	text, isText := v.(string)
	_, isBool := v.(bool)
	_, isNumber := number(v)
	want, ok := "text, a number, true or false", isText || isBool || isNumber
	switch c.Op {
	case api.AgentToolOpIn, api.AgentToolOpNotIn:
		return checkValues(c.Argument, v)
	case api.AgentToolOpPresent:
		want, ok = "true or false", isBool
	case api.AgentToolOpStartsWith, api.AgentToolOpEndsWith, api.AgentToolOpContains:
		want, ok = "text that is not empty", isText && text != ""
	case api.AgentToolOpLessThan, api.AgentToolOpAtMost, api.AgentToolOpMoreThan, api.AgentToolOpAtLeast:
		want, ok = "a number", isNumber
	}
	if !ok {
		return fmt.Errorf("%s: the value of %s must be %s", c.Argument, c.Op, want)
	}
	return checkText(c.Argument+": value", text)
}

// checkValues checks the list of in and not_in. One list holds one kind of
// value: a call's argument is compared with all of them.
func checkValues(argument string, v any) error {
	list, ok := v.([]any)
	if !ok || len(list) == 0 || len(list) > api.AgentToolRuleValuesMax {
		return fmt.Errorf("%s: value must be a list of 1 to %d values", argument, api.AgentToolRuleValuesMax)
	}
	kinds := map[string]bool{}
	for _, entry := range list {
		switch e := entry.(type) {
		case string:
			kinds["text"] = true
			if err := checkText(argument+": value", e); err != nil {
				return err
			}
		case json.Number:
			if _, ok := number(e); !ok {
				return fmt.Errorf("%s: %s cannot be compared exactly", argument, e)
			}
			kinds["number"] = true
		default:
			return fmt.Errorf("%s: the list may hold text or numbers", argument)
		}
	}
	if len(kinds) > 1 {
		return fmt.Errorf("%s: the list must hold only text or only numbers", argument)
	}
	return nil
}

func checkArgument(argument string) error {
	if slices.Contains(strings.Split(argument, "."), "") {
		return errors.New("argument must name one of the tool's arguments, such as amount or customer.country")
	}
	return checkText("argument", argument)
}

func checkText(field, s string) error {
	if len(s) > api.AgentToolRuleTextMaxBytes || !utf8.ValidString(s) || strings.ContainsFunc(s, func(r rune) bool { return r < ' ' || r == 0x7f }) {
		return fmt.Errorf("%s must be one line of at most %d bytes", field, api.AgentToolRuleTextMaxBytes)
	}
	return nil
}

func checkLimitShape(l api.AgentToolLimit, usable func(string) bool) error {
	if err := checkTool(l.Tool, usable); err != nil {
		return err
	}
	switch {
	case l.Calls < 0:
		return errors.New("calls must be positive")
	case l.Calls == 0 && l.Sum == nil:
		return errors.New("set calls, sum, or both")
	case l.Over != "" && l.Over != api.AgentCapabilityApprove && l.Over != api.AgentCapabilityDeny:
		return fmt.Errorf("over must be %s (the default) or %s", api.AgentCapabilityDeny, api.AgentCapabilityApprove)
	}
	if l.Sum != nil {
		if err := checkArgument(l.Sum.Argument); err != nil {
			return fmt.Errorf("sum: %w", err)
		}
		most, ok := number(l.Sum.Max)
		if _, exact := SumAmount(l.Sum.Max); !ok || !exact || most.Cmp(new(big.Rat)) == 0 {
			return fmt.Errorf("sum.max must be a number above 0, at most %d, with at most %d decimals", int64(api.AgentToolSumMax), sumDecimals)
		}
	}
	return checkText("reason", l.Reason)
}
