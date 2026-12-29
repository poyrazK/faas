package agenttools

import (
	"bytes"
	"encoding/json"
	"fmt"
	"io"
	"math/big"
	"slices"
	"strconv"
	"strings"
	"unicode/utf8"

	"github.com/onebox-faas/faas/pkg/api"
)

// Rules on a call's arguments (ADR-20261228090000). The arguments are text a
// model wrote, and the tool that runs the call reads them with a decoder of
// its own. So whatever two decoders may read differently (a key given twice,
// or in another case) counts as unreadable, and a rule that cannot be checked
// asks a person.

// truth is a condition's outcome.
type truth int

const (
	no truth = iota
	unknown
	yes
)

const (
	argumentsDepthMax = 64
	// A number longer than this, or with a larger exponent, is not compared:
	// its exact value could take any amount of memory.
	numberMaxBytes    = 64
	numberExponentMax = 64
	// sumDecimals is the precision sums are kept in.
	sumDecimals = 9
)

// ruleDecision is what the policy's rules say about a call; matched is false
// when none applies.
type ruleDecision struct {
	mode    string
	detail  string
	matched bool
}

// decideRules applies the policy's rules for the tool: the strictest that
// matches. One that cannot be checked counts as approve.
func decideRules(policy *api.AgentCapabilityPolicy, tool string, raw json.RawMessage) ruleDecision {
	rules := policy.ToolRules(tool)
	if len(rules) == 0 {
		return ruleDecision{}
	}
	args, readable := parseArguments(raw)
	var out ruleDecision
	for _, r := range rules {
		result, what := unknown, "its arguments cannot be read"
		if readable {
			result, what = checkRule(r, args)
		}
		found := ruleDecision{matched: true}
		switch result {
		case no:
			continue
		case unknown:
			found.mode, found.detail = api.AgentCapabilityApprove, "a rule could not be checked: "+what
		case yes:
			found.mode, found.detail = r.Mode, r.Reason
			if found.detail == "" {
				found.detail = what
			}
		}
		found.detail = shortDetail(found.detail)
		if !out.matched || strictness(found.mode) > strictness(out.mode) {
			out = found
		}
	}
	return out
}

func strictness(mode string) int {
	switch mode {
	case api.AgentCapabilityAllow:
		return 0
	case api.AgentCapabilityApprove:
		return 1
	}
	return 2
}

// checkRule reports whether every condition holds, and says in words what
// decided it.
func checkRule(r api.AgentToolRule, args any) (truth, string) {
	result, unread := yes, ""
	var held []string
	for _, c := range r.When {
		switch checkCondition(c, args, r.Mode == api.AgentCapabilityAllow) {
		case no:
			return no, ""
		case unknown:
			result = unknown
			if unread == "" {
				unread = c.Argument + " is missing or not of the kind the rule compares"
			}
		case yes:
			held = append(held, DescribeCondition(c))
		}
	}
	if result == unknown {
		return unknown, unread
	}
	return yes, strings.Join(held, " and ")
}

// DescribeCondition says a condition in words.
func DescribeCondition(c api.AgentToolCondition) string {
	if c.Op == api.AgentToolOpPresent {
		if string(bytes.TrimSpace(c.Value)) == "false" {
			return c.Argument + " is missing"
		}
		return c.Argument + " is present"
	}
	words := strings.ReplaceAll(c.Op, "_", " ")
	switch c.Op {
	case api.AgentToolOpIn, api.AgentToolOpNotIn, api.AgentToolOpLessThan, api.AgentToolOpAtMost, api.AgentToolOpMoreThan, api.AgentToolOpAtLeast:
		words = "is " + words
	case api.AgentToolOpNotEquals:
		words = "is not"
	}
	return c.Argument + " " + words + " " + string(c.Value)
}

// checkCondition compares the argument. For a list, every entry must meet the
// condition, or with every unset one of them.
func checkCondition(c api.AgentToolCondition, args any, every bool) truth {
	path := strings.Split(c.Argument, ".")
	if c.Op == api.AgentToolOpPresent {
		want := string(bytes.TrimSpace(c.Value)) == "true"
		return combine(resolve(args, path), every, func(v value) truth {
			switch {
			case v.unreadable:
				return unknown
			case (!v.missing && v.v != nil) == want:
				return yes
			}
			return no
		})
	}
	var values []value
	for _, v := range resolve(args, path) {
		list, ok := v.v.([]any)
		if !ok {
			values = append(values, v)
			continue
		}
		for _, entry := range list {
			values = append(values, value{v: entry})
		}
	}
	return combine(values, every, func(v value) truth {
		if v.missing || v.unreadable {
			return unknown
		}
		return compare(c, v.v)
	})
}

func combine(values []value, every bool, check func(value) truth) truth {
	if len(values) == 0 {
		return unknown // an empty list
	}
	decisive, out := yes, no
	if every {
		decisive, out = no, yes
	}
	for _, v := range values {
		switch got := check(v); got {
		case decisive:
			return decisive
		case unknown:
			out = unknown
		}
	}
	return out
}

func compare(c api.AgentToolCondition, got any) truth {
	want, err := decodeStrict(c.Value)
	if err != nil {
		return unknown
	}
	switch c.Op {
	case api.AgentToolOpEquals:
		return equal(got, want)
	case api.AgentToolOpNotEquals:
		return negate(equal(got, want))
	case api.AgentToolOpIn:
		return oneOf(got, want)
	case api.AgentToolOpNotIn:
		return negate(oneOf(got, want))
	case api.AgentToolOpStartsWith, api.AgentToolOpEndsWith, api.AgentToolOpContains:
		a, okA := got.(string)
		b, okB := want.(string)
		if !okA || !okB {
			return unknown
		}
		match := map[string]func(string, string) bool{api.AgentToolOpStartsWith: strings.HasPrefix,
			api.AgentToolOpEndsWith: strings.HasSuffix, api.AgentToolOpContains: strings.Contains}[c.Op]
		return truthOf(match(a, b))
	}
	a, okA := number(got)
	b, okB := number(want)
	if !okA || !okB {
		return unknown
	}
	order := a.Cmp(b)
	switch c.Op {
	case api.AgentToolOpLessThan:
		return truthOf(order < 0)
	case api.AgentToolOpAtMost:
		return truthOf(order <= 0)
	case api.AgentToolOpMoreThan:
		return truthOf(order > 0)
	case api.AgentToolOpAtLeast:
		return truthOf(order >= 0)
	}
	return unknown
}

func truthOf(b bool) truth {
	if b {
		return yes
	}
	return no
}

func negate(t truth) truth { return yes - t }

// equal compares two scalars; values of different kinds are not comparable.
func equal(got, want any) truth {
	switch w := want.(type) {
	case string:
		if g, ok := got.(string); ok {
			return truthOf(g == w)
		}
	case bool:
		if g, ok := got.(bool); ok {
			return truthOf(g == w)
		}
	case json.Number:
		a, okA := number(got)
		b, okB := number(w)
		if okA && okB {
			return truthOf(a.Cmp(b) == 0)
		}
	}
	return unknown
}

func oneOf(got, want any) truth {
	list, ok := want.([]any)
	if !ok || len(list) == 0 {
		return unknown
	}
	out := no
	for _, w := range list {
		switch equal(got, w) {
		case yes:
			return yes
		case unknown:
			out = unknown
		}
	}
	return out
}

// number is v's exact value.
func number(v any) (*big.Rat, bool) {
	n, ok := v.(json.Number)
	if !ok || len(n) > numberMaxBytes {
		return nil, false
	}
	if i := strings.IndexAny(string(n), "eE"); i >= 0 {
		exp, err := strconv.Atoi(string(n[i+1:]))
		if err != nil || exp > numberExponentMax || exp < -numberExponentMax {
			return nil, false
		}
	}
	return new(big.Rat).SetString(string(n))
}

// value is what a path leads to.
type value struct {
	v any
	// missing: no such key. unreadable: another decoder may find a different
	// value, or the path crosses something that is not an object.
	missing, unreadable bool
}

// resolve follows path into v, into each entry of a list on the way.
func resolve(v any, path []string) []value {
	if len(path) == 0 {
		return []value{{v: v}}
	}
	switch v := v.(type) {
	case []any:
		var out []value
		for _, entry := range v {
			out = append(out, resolve(entry, path)...)
		}
		return out
	case *object:
		next, ok, clear := v.get(path[0])
		switch {
		case !clear:
			return []value{{unreadable: true}}
		case !ok:
			return []value{{missing: true}}
		}
		return resolve(next, path[1:])
	}
	return []value{{unreadable: true}}
}

// object keeps every key it was written with, repeated ones too.
type object struct {
	keys   []string
	values []any
}

// get finds a key. clear is false when a decoder that ignores case, or that
// takes the first of two equal keys, could read another value.
func (o *object) get(name string) (v any, ok, clear bool) {
	found := 0
	for i, key := range o.keys {
		if strings.EqualFold(key, name) {
			found++
			if key == name {
				v, ok = o.values[i], true
			}
		}
	}
	return v, ok, found == 0 || found == 1 && ok
}

// parseArguments reads a call's arguments; none is an empty object.
func parseArguments(raw json.RawMessage) (any, bool) {
	raw = bytes.TrimSpace(raw)
	if len(raw) == 0 || string(raw) == "null" {
		return &object{}, true
	}
	v, err := decodeStrict(raw)
	if err != nil {
		return nil, false
	}
	o, ok := v.(*object)
	return o, ok
}

// decodeStrict decodes one JSON value, keeping numbers as written and objects
// as *object.
func decodeStrict(raw []byte) (any, error) {
	if !utf8.Valid(raw) || !json.Valid(raw) {
		return nil, fmt.Errorf("not JSON in UTF-8")
	}
	dec := json.NewDecoder(bytes.NewReader(raw))
	dec.UseNumber()
	v, err := decodeValue(dec, 0)
	if err != nil {
		return nil, err
	}
	if _, err := dec.Token(); err != io.EOF {
		return nil, fmt.Errorf("more than one JSON value")
	}
	return v, nil
}

func decodeValue(dec *json.Decoder, depth int) (any, error) {
	if depth > argumentsDepthMax {
		return nil, fmt.Errorf("nested too deeply")
	}
	token, err := dec.Token()
	if err != nil {
		return nil, err
	}
	switch token {
	case json.Delim('{'):
		o := &object{}
		for dec.More() {
			key, err := dec.Token()
			if err != nil {
				return nil, err
			}
			v, err := decodeValue(dec, depth+1)
			if err != nil {
				return nil, err
			}
			name, _ := key.(string)
			o.keys, o.values = append(o.keys, name), append(o.values, v)
		}
		_, err := dec.Token()
		return o, err
	case json.Delim('['):
		list := []any{}
		for dec.More() {
			v, err := decodeValue(dec, depth+1)
			if err != nil {
				return nil, err
			}
			list = append(list, v)
		}
		_, err := dec.Token()
		return list, err
	}
	return token, nil
}

// LimitAmount is what the call adds to the sum of the tool's limit, as a
// decimal. ok is false when the argument is not a number that can be added: a
// negative one would make room for more.
func LimitAmount(limit api.AgentToolLimit, raw json.RawMessage) (amount string, ok bool) {
	if limit.Sum == nil {
		return "0", true
	}
	args, readable := parseArguments(raw)
	if !readable {
		return "0", false
	}
	found := resolve(args, strings.Split(limit.Sum.Argument, "."))
	if len(found) != 1 || found[0].missing || found[0].unreadable {
		return "0", false
	}
	n, isNumber := found[0].v.(json.Number)
	if !isNumber {
		return "0", false
	}
	return SumAmount(n)
}

// SumAmount writes n as a decimal that a sum keeps exactly.
func SumAmount(n json.Number) (string, bool) {
	v, ok := number(n)
	if !ok || v.Sign() < 0 || v.Cmp(new(big.Rat).SetInt64(api.AgentToolSumMax)) > 0 {
		return "0", false
	}
	text := v.FloatString(sumDecimals)
	if back, _ := new(big.Rat).SetString(text); back == nil || back.Cmp(v) != 0 {
		return "0", false
	}
	return text, true
}

// OverLimit reports whether a call that adds amount passes the limit after
// calls calls that added up to total.
func OverLimit(limit api.AgentToolLimit, calls int, total, amount string) bool {
	if limit.Calls > 0 && calls >= limit.Calls {
		return true
	}
	if limit.Sum == nil {
		return false
	}
	sum, okA := new(big.Rat).SetString(total)
	add, okB := new(big.Rat).SetString(amount)
	most, okC := number(limit.Sum.Max)
	return !okA || !okB || !okC || sum.Add(sum, add).Cmp(most) > 0
}

// ApplyLimit is the decision about a call once its tool's limit is counted:
// over says that the call passes it, and readable that the argument the
// limit adds up could be read.
func ApplyLimit(policy *api.AgentCapabilityPolicy, limit api.AgentToolLimit, d CallDecision, over, readable bool) CallDecision {
	if d.Mode == api.AgentCapabilityDeny || !over && readable {
		return d
	}
	mode, detail := limit.EffectiveOver(), DescribeLimit(limit)
	if !over {
		mode = api.AgentCapabilityApprove
		detail = limit.Sum.Argument + " cannot be added up, so the limit could not be checked: " + detail
	}
	if mode == api.AgentCapabilityApprove && policy.Unattended {
		mode = api.AgentCapabilityDeny
	}
	if mode == api.AgentCapabilityApprove && d.Mode == api.AgentCapabilityApprove {
		// One approval answers for both, so it names both.
		d.Detail = shortDetail(strings.TrimPrefix(d.Detail+"; the call also needs approval for a limit: "+detail, "; "))
		return d
	}
	return CallDecision{Mode: mode, Reason: api.AgentRunApprovalReasonLimit, Detail: shortDetail(detail)}
}

// shortDetail bounds a detail: a rule's list of values can be long, and a
// timeline event holds only a few kilobytes.
func shortDetail(s string) string {
	if len(s) <= api.AgentToolRuleDetailMaxBytes {
		return s
	}
	end := api.AgentToolRuleDetailMaxBytes - len("…")
	for end > 0 && !utf8.RuneStart(s[end]) {
		end--
	}
	return s[:end] + "…"
}

// DescribeLimit says a limit in words.
func DescribeLimit(limit api.AgentToolLimit) string {
	if limit.Reason != "" {
		return limit.Reason
	}
	var parts []string
	if limit.Calls > 0 {
		parts = append(parts, fmt.Sprintf("%d calls", limit.Calls))
	}
	if limit.Sum != nil {
		parts = append(parts, fmt.Sprintf("a total %s of %s", limit.Sum.Argument, limit.Sum.Max))
	}
	return "one run may make at most " + strings.Join(parts, " and ")
}

// ruleMayHold reports whether a rule or a limit can make a call to the tool
// wait for a person: by saying so, or because its arguments cannot be read.
func ruleMayHold(policy *api.AgentCapabilityPolicy, tool string) bool {
	if policy == nil || policy.Unattended {
		return false
	}
	limit, limited := policy.ToolLimit(tool)
	return limited && (limit.Sum != nil || limit.EffectiveOver() == api.AgentCapabilityApprove) ||
		slices.ContainsFunc(policy.Rules, func(r api.AgentToolRule) bool { return r.Tool == tool })
}
