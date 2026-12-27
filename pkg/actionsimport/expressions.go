package actionsimport

import (
	"fmt"
	"regexp"
	"strings"

	"github.com/onebox-faas/faas/pkg/safetext"
)

var (
	expression = regexp.MustCompile(`\$\{\{\s*(.*?)\s*\}\}`)
	secretName = regexp.MustCompile(`secrets(?:\.|\[')([A-Za-z0-9_]+)|github\.token`)
	hashFiles  = regexp.MustCompile(`^hashFiles\(\s*(?:'([^']+)'|"([^"]+)")\s*\)$`)
)

// resolve returns the shell variable that holds a GitHub expression's value,
// or its fixed text.
func (c *converter) resolve(expr string) (name, text string, err error) {
	if m := secretName.FindStringSubmatch(expr); m != nil {
		secret := m[1]
		if secret == "" {
			secret = "GITHUB_TOKEN"
		}
		return "", "", fmt.Errorf("it needs the secret %s, and jobs that GitHub starts have no secrets", secret)
	}
	switch expr {
	case "runner.os":
		return "", "Linux", nil
	case "runner.arch":
		return "", "X64", nil
	}
	if name := githubVariables[expr]; name != "" {
		return name, "", nil
	}
	if m := outputReference.FindStringSubmatch(expr); m != nil && m[0] == expr {
		if !c.outputs[m[1]] {
			return "", "", fmt.Errorf("it uses an output of the step %s, which is not converted", m[1])
		}
		return outputVariable(m[1], m[2]), "", nil
	}
	if key, ok := strings.CutPrefix(expr, "matrix."); ok && c.matrix[key] != "" {
		return c.matrix[key], "", nil
	}
	if key, ok := strings.CutPrefix(expr, "env."); ok {
		if _, own := c.own[key]; own {
			return key, "", nil
		}
		if lost := c.lost[key]; lost != nil {
			return "", "", fmt.Errorf("it uses %s: %w", key, lost)
		}
		if _, ok := c.envValue(key); ok {
			return key, "", nil
		}
		if c.envFile && validVariable(key) {
			if c.loose == nil {
				c.loose = map[string]bool{}
			}
			c.loose[key] = true
			return key, "", nil
		}
	}
	return "", "", fmt.Errorf("it uses the expression ${{ %s }}, which has no value in a sandbox", expr)
}

func (c *converter) envValue(name string) (string, bool) {
	for _, v := range c.env {
		if v.name == name {
			return v.value, true
		}
	}
	return "", false
}

// quote writes a value as one shell word. It copies the values of env in: a
// step's own variables may already have replaced them when the shell reads it.
func (c *converter) quote(value string) (string, error) {
	var out strings.Builder
	last := 0
	for _, m := range expression.FindAllStringSubmatchIndex(value, -1) {
		name, text, err := c.resolve(value[m[2]:m[3]])
		if err != nil {
			return "", err
		}
		if literal := value[last:m[0]] + text; literal != "" {
			out.WriteString(singleQuote(literal))
		}
		if value, ok := c.envValue(name); ok && !c.envFile && c.own == nil {
			out.WriteString(value)
		} else if name != "" {
			out.WriteString(`"${` + name + `}"`)
		}
		last = m[1]
	}
	if last < len(value) || last == 0 {
		out.WriteString(singleQuote(value[last:]))
	}
	return out.String(), nil
}

var plainWord = regexp.MustCompile(`^[A-Za-z0-9_./:@%+=,-]+$`)

func singleQuote(text string) string {
	if plainWord.MatchString(text) {
		return text
	}
	return safetext.ShellSingleQuote(text)
}

// script replaces the expressions in a shell script. GitHub pastes values into
// the text; a sandbox has them in variables, which single quotes would hide.
func (c *converter) script(script string) (string, error) {
	matches := expression.FindAllStringSubmatchIndex(script, -1)
	if len(matches) == 0 {
		return script, nil
	}
	if strings.Contains(script, "<<") {
		return "", fmt.Errorf("it uses a GitHub expression in a script with a here-document")
	}
	var out strings.Builder
	quote := quoteState{}
	last := 0
	for _, m := range matches {
		name, text, err := c.resolve(script[m[2]:m[3]])
		if err != nil {
			return "", err
		}
		quote.read(script[last:m[0]])
		out.WriteString(script[last:m[0]])
		switch {
		case name == "":
			out.WriteString(text)
		case quote.top() == '\'':
			out.WriteString(`'"${` + name + `}"'`)
		default:
			out.WriteString("${" + name + "}")
		}
		last = m[1]
	}
	out.WriteString(script[last:])
	return out.String(), nil
}

// quoteState follows quotes, comments and command substitutions through a
// script. Quotes start afresh inside "$(...)".
type quoteState struct {
	open    []byte // ', ", ` and ( as they are open, and # for a comment
	word    bool   // the last byte belongs to a word
	escaped bool
}

func (q *quoteState) top() byte {
	if len(q.open) == 0 {
		return 0
	}
	return q.open[len(q.open)-1]
}

func (q *quoteState) push(b byte) { q.open, q.word = append(q.open, b), false }

func (q *quoteState) pop() { q.open, q.word = q.open[:len(q.open)-1], true }

func (q *quoteState) read(text string) {
	for i := range len(text) {
		b, top := text[i], q.top()
		switch {
		case q.escaped:
			q.escaped, q.word = false, true
		case top == '#':
			if b == '\n' {
				q.pop()
				q.word = false
			}
		case top == '\'':
			if b == '\'' {
				q.pop()
			}
		case b == '\\':
			q.escaped = true
		case b == '`' && top == '`', b == '"' && top == '"', b == ')' && top == '(':
			q.pop()
		case b == '`', b == '(' && (top != '"' || i > 0 && text[i-1] == '$'):
			q.push(b)
		case top == '"':
		case b == '\'' || b == '"':
			q.push(b)
		case b == '#' && !q.word:
			q.push(b)
		default:
			q.word = !strings.ContainsRune(" \t\n;&|()", rune(b))
		}
	}
	// The expression that follows is part of a word.
	q.word = true
}

// cacheKey converts a key. Each matrix combination has its own cache, so its
// values do not have to be in the key.
func (c *converter) cacheKey(key string) (string, error) {
	var err error
	out := expression.ReplaceAllStringFunc(key, func(raw string) string {
		expr := expression.FindStringSubmatch(raw)[1]
		if m := hashFiles.FindStringSubmatch(expr); m != nil {
			return "${hashFiles(" + m[1] + m[2] + ")}"
		}
		if strings.HasPrefix(expr, "matrix.") {
			return "matrix"
		}
		_, text, resolveErr := c.resolve(expr)
		if resolveErr != nil || text == "" {
			err = fmt.Errorf("its key uses ${{ %s }}", expr)
		}
		return text
	})
	return out, err
}
