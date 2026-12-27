package actionsimport

import (
	"fmt"
	"regexp"
	"slices"
	"strings"

	"github.com/onebox-faas/faas/pkg/api"
)

// node is one part of a GitHub condition. kind is an operator, "call", "ref",
// or the type of a fixed value: "str", "num" or "bool".
type node struct {
	kind, text string
	args       []node
	// types lists the YAML types of a matrix key's values.
	types map[string]bool
}

var conditionToken = regexp.MustCompile(`^\s*(?:('(?:[^']|'')*')|(&&|\|\||==|!=|!|\(|\)|,)|([A-Za-z_][A-Za-z0-9_.\-]*)|(-?[0-9]+(?:\.[0-9]+)?))`)

type conditionParser struct {
	tokens []string
}

// parseCondition reads the part of GitHub's expression language that a shell
// can test.
func parseCondition(text string) (node, error) {
	text = strings.TrimSpace(text)
	if inner, ok := strings.CutPrefix(text, "${{"); ok {
		text = strings.TrimSpace(strings.TrimSuffix(inner, "}}"))
	}
	refused := fmt.Errorf("its condition %q is not supported", strings.Join(strings.Fields(text), " "))
	var p conditionParser
	for rest := text; strings.TrimSpace(rest) != ""; {
		m := conditionToken.FindString(rest)
		if m == "" {
			return node{}, refused
		}
		p.tokens = append(p.tokens, strings.TrimSpace(m))
		rest = rest[len(m):]
	}
	n, ok := p.binary(0)
	if !ok || len(p.tokens) > 0 {
		return node{}, refused
	}
	return n, nil
}

func (p *conditionParser) next(want ...string) (string, bool) {
	if len(p.tokens) == 0 || len(want) > 0 && !slices.Contains(want, p.tokens[0]) {
		return "", false
	}
	token := p.tokens[0]
	p.tokens = p.tokens[1:]
	return token, true
}

// precedence lists the binary operators, the loosest first.
var precedence = [][]string{{"||"}, {"&&"}, {"==", "!="}}

func (p *conditionParser) binary(level int) (node, bool) {
	if level == len(precedence) {
		return p.unary()
	}
	left, ok := p.binary(level + 1)
	for ok {
		op, more := p.next(precedence[level]...)
		if !more {
			break
		}
		var right node
		right, ok = p.binary(level + 1)
		left = node{kind: op, args: []node{left, right}}
	}
	return left, ok
}

func (p *conditionParser) unary() (node, bool) {
	if _, not := p.next("!"); not {
		inner, ok := p.unary()
		return node{kind: "!", args: []node{inner}}, ok
	}
	if _, open := p.next("("); open {
		inner, ok := p.binary(0)
		_, closed := p.next(")")
		return inner, ok && closed
	}
	token, ok := p.next()
	switch {
	case !ok:
		return node{}, false
	case token[0] == '\'':
		return node{kind: "str", text: strings.ReplaceAll(token[1:len(token)-1], "''", "'")}, true
	case token == "true" || token == "false":
		return node{kind: "bool", text: token}, true
	case token[0] == '-' || token[0] >= '0' && token[0] <= '9':
		return node{kind: "num", text: token}, true
	case !variablePattern.MatchString(token[:1]):
		return node{}, false
	}
	if _, call := p.next("("); call {
		return p.call(strings.ToLower(token))
	}
	return node{kind: "ref", text: token}, true
}

func (p *conditionParser) call(name string) (node, bool) {
	out := node{kind: "call", text: name}
	if _, empty := p.next(")"); empty {
		return out, true
	}
	for {
		arg, ok := p.binary(0)
		if !ok {
			return out, false
		}
		out.args = append(out.args, arg)
		if _, more := p.next(","); more {
			continue
		}
		_, closed := p.next(")")
		return out, closed
	}
}

// status returns the step condition that a status check stands for.
func (n node) status() (string, bool) {
	is := func(n node, name string) bool { return n.kind == "call" && n.text == name && len(n.args) == 0 }
	switch {
	case is(n, "success"):
		return api.SandboxJobIfSuccess, true
	case is(n, "failure"):
		return api.SandboxJobIfFailure, true
	case is(n, "always"), n.kind == "!" && is(n.args[0], "cancelled"),
		n.kind == "||" && (is(n.args[0], "success") && is(n.args[1], "failure") || is(n.args[0], "failure") && is(n.args[1], "success")):
		return api.SandboxJobIfAlways, true
	}
	return "", false
}

// splitStatus takes the status checks out of "status && rest". A status check
// anywhere else stays in the rest, where it is refused.
func (n node) splitStatus() (status string, rest []node, err error) {
	if n.kind == "&&" {
		left, leftRest, err := n.args[0].splitStatus()
		if err != nil {
			return "", nil, err
		}
		right, rightRest, err := n.args[1].splitStatus()
		if err != nil {
			return "", nil, err
		}
		if left != "" && right != "" && left != right {
			return "", nil, fmt.Errorf("its condition joins two status checks")
		}
		return left + strings.TrimPrefix(right, left), append(leftRest, rightRest...), nil
	}
	if status, ok := n.status(); ok {
		return status, nil, nil
	}
	return "", []node{n}, nil
}

// test is a condition in the shell. A fixed one is known without running it.
type test struct {
	known, value bool
	shell        string
}

func fixed(value bool) test { return test{known: true, value: value} }

// and joins tests that must all pass.
func and(tests ...test) test {
	out := fixed(true)
	for _, t := range tests {
		switch {
		case t.known && !t.value:
			return t
		case t.known:
		case out.known:
			out = t
		default:
			out = test{shell: "{ " + out.shell + "; } && { " + t.shell + "; }"}
		}
	}
	return out
}

func or(a, b test) test {
	switch {
	case a.known && a.value, b.known && !b.value:
		return a
	case a.known, b.known:
		return b
	}
	return test{shell: "{ " + a.shell + "; } || { " + b.shell + "; }"}
}

func (t test) not() test {
	if t.known {
		return fixed(!t.value)
	}
	return test{shell: "! { " + t.shell + "; }"}
}

// condition splits a step's condition into the job's own "if" and a test.
func (c *converter) condition(text string) (string, test, error) {
	if strings.TrimSpace(text) == "" {
		return "", fixed(true), nil
	}
	n, err := parseCondition(text)
	if err != nil {
		return "", test{}, err
	}
	status, rest, err := n.splitStatus()
	if err != nil {
		return "", test{}, err
	}
	if status == api.SandboxJobIfSuccess {
		status = ""
	}
	out := fixed(true)
	for _, n := range rest {
		t, err := c.compile(n)
		if err != nil {
			return "", test{}, fmt.Errorf("its condition %q is not supported: %w", strings.Join(strings.Fields(text), " "), err)
		}
		out = and(out, t)
	}
	return status, out, nil
}

func (c *converter) compile(n node) (test, error) {
	switch n.kind {
	case "&&", "||":
		left, err := c.compile(n.args[0])
		if err != nil {
			return test{}, err
		}
		right, err := c.compile(n.args[1])
		if err != nil {
			return test{}, err
		}
		if n.kind == "&&" {
			return and(left, right), nil
		}
		return or(left, right), nil
	case "!":
		inner, err := c.compile(n.args[0])
		return inner.not(), err
	case "==", "!=":
		equal, err := c.equal(n.args[0], n.args[1])
		if n.kind == "!=" {
			equal = equal.not()
		}
		return equal, err
	case "call":
		return c.call(n)
	}
	value, err := c.operand(n)
	switch {
	case err != nil:
		return test{}, err
	case value.kind == "bool":
		return fixed(value.text == "true"), nil
	case value.kind == "str":
		return fixed(value.text != ""), nil
	case value.kind == "num":
		return test{}, fmt.Errorf("it tests a number")
	}
	if value.types["!!bool"] || value.types["!!int"] || value.types["!!float"] {
		if value.types["!!str"] {
			return test{}, fmt.Errorf("%s has values of different types", n.text)
		}
		return test{shell: "case " + lower(value) + " in false|0|0.0) false ;; *) true ;; esac"}, nil
	}
	return test{shell: "[ -n " + value.text + " ]"}, nil
}

// operand resolves a reference to a fixed value or to a "word" of the shell.
func (c *converter) operand(n node) (node, error) {
	switch n.kind {
	case "str", "num", "bool":
		return n, nil
	case "ref":
	default:
		return node{}, fmt.Errorf("it compares the result of a test")
	}
	// Drafts start no job, and other events have no pull request.
	if n.text == "github.event.pull_request.draft" {
		return node{kind: "bool", text: "false"}, nil
	}
	if key, ok := strings.CutPrefix(n.text, "env."); ok {
		for _, v := range c.stepOwn { // Exported after the test, so its value goes in here.
			if v.name == key {
				return node{kind: "word", text: v.value}, nil
			}
		}
	}
	name, text, err := c.resolve(n.text)
	if err != nil {
		return node{}, err
	}
	if name == "" {
		return node{kind: "str", text: text}, nil
	}
	word, err := c.quote("${{ " + n.text + " }}")
	return node{kind: "word", text: word, types: c.matrixTypes[strings.TrimPrefix(n.text, "matrix.")]}, err
}

// lowerASCII does what "tr A-Z a-z" does to the other side.
func lowerASCII(text string) string {
	return strings.Map(func(r rune) rune {
		if r >= 'A' && r <= 'Z' {
			return r - 'A' + 'a'
		}
		return r
	}, text)
}

// lower writes a value in lower case, because GitHub compares without case.
func lower(n node) string {
	if n.kind == "word" {
		return `"$(lower ` + n.text + `)"`
	}
	return `'` + strings.ReplaceAll(lowerASCII(n.text), `'`, `'\''`) + `'`
}

func (c *converter) operands(args []node) (a, b node, err error) {
	if a, err = c.operand(args[0]); err != nil {
		return a, b, err
	}
	b, err = c.operand(args[1])
	return a, b, err
}

func (c *converter) equal(left, right node) (test, error) {
	a, b, err := c.operands([]node{left, right})
	if err != nil {
		return test{}, err
	}
	if a.kind != "word" && b.kind != "word" {
		if a.kind != b.kind {
			return test{}, fmt.Errorf("it compares values of two types")
		}
		return fixed(strings.EqualFold(a.text, b.text)), nil
	}
	if a.kind == "bool" {
		a, b = b, a
	}
	if a.types["!!bool"] {
		if len(a.types) > 1 || b.kind != "bool" {
			return test{}, fmt.Errorf("it compares %s with another type", left.text+right.text)
		}
		return test{shell: "[ " + lower(a) + " = " + b.text + " ]"}, nil
	}
	for _, n := range []node{a, b} {
		// GitHub makes numbers of both sides then, and 3.10 is 3.1.
		if n.kind == "bool" || n.kind == "num" && strings.Contains(n.text, ".") {
			return test{}, fmt.Errorf("it compares a text with %s", n.text)
		}
	}
	return test{shell: "[ " + lower(a) + " = " + lower(b) + " ]"}, nil
}

func (c *converter) call(n node) (test, error) {
	pattern, ok := map[string]string{"startswith": "%s*", "endswith": "*%s", "contains": "*%s*"}[n.text]
	if !ok || len(n.args) != 2 {
		return test{}, fmt.Errorf("it calls %s", n.text)
	}
	a, b, err := c.operands(n.args)
	if err != nil {
		return test{}, err
	}
	return test{shell: "case " + lower(a) + " in " + fmt.Sprintf(pattern, lower(b)) + ") true ;; *) false ;; esac"}, nil
}
