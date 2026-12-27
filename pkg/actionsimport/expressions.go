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

// variable returns the shell variable that holds a GitHub expression's value,
// or its fixed text.
func (c *converter) resolve(expr string) (name, text string, err error) {
	if m := secretName.FindStringSubmatch(expr); m != nil {
		secret := m[1]
		if secret == "" {
			secret = "GITHUB_TOKEN"
		}
		return "", "", fmt.Errorf("it needs the secret %s, and jobs that GitHub starts have no secrets", secret)
	}
	if expr == "runner.os" {
		return "", "Linux", nil
	}
	if key, ok := strings.CutPrefix(expr, "matrix."); ok && c.matrix[key] != "" {
		return c.matrix[key], "", nil
	}
	if key, ok := strings.CutPrefix(expr, "env."); ok {
		for _, v := range c.env {
			if v.name == key {
				return key, "", nil
			}
		}
	}
	return "", "", fmt.Errorf("it uses the expression ${{ %s }}, which has no value in a sandbox", expr)
}

// quote writes a value as one shell word.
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
		if name != "" {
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
	var quote quoteState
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
		case quote.in == '\'':
			out.WriteString(`'"${` + name + `}"'`)
		default:
			out.WriteString("${" + name + "}")
		}
		last = m[1]
	}
	out.WriteString(script[last:])
	return out.String(), nil
}

// quoteState follows shell quotes and comments through a script.
type quoteState struct {
	in      byte // ', " or # while inside a comment
	word    bool // the last byte belongs to a word
	escaped bool
}

func (q *quoteState) read(text string) {
	for i := range len(text) {
		b := text[i]
		switch {
		case q.escaped:
			q.escaped, q.word = false, true
		case q.in == '#':
			if b == '\n' {
				q.in, q.word = 0, false
			}
		case q.in == '\'':
			if b == '\'' {
				q.in = 0
			}
		case b == '\\':
			q.escaped = true
		case q.in == '"':
			if b == '"' {
				q.in = 0
			}
		case b == '\'' || b == '"':
			q.in, q.word = b, true
		case b == '#' && !q.word:
			q.in = '#'
		default:
			q.word = !strings.ContainsRune(" \t\n;&|()", rune(b))
		}
	}
	// The expression that follows is part of a word.
	if q.in == 0 {
		q.word = true
	}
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
