package outcomecheck

import (
	"strconv"
	"strings"
)

// sqlParameters lists the $n a statement uses, leaving out what stands in a
// string, a quoted name, a comment or a dollar-quoted body.
func sqlParameters(query string) []int {
	var out []int
	for i := 0; i < len(query); {
		rest := query[i:]
		switch {
		case strings.HasPrefix(rest, "--"):
			i += until(rest, "\n")
		case strings.HasPrefix(rest, "/*"):
			i += blockComment(rest)
		case rest[0] == '\'':
			i += quoted(rest, '\'', escapeString(query, i))
		case rest[0] == '"':
			i += quoted(rest, '"', false)
		case identifier(rest[0]):
			for i < len(query) && (identifier(query[i]) || query[i] == '$') {
				i++
			}
		case rest[0] == '$':
			n := 1
			for n < len(rest) && digit(rest[n]) {
				n++
			}
			if n > 1 {
				// A number too long to parse is no parameter anybody has.
				number, err := strconv.Atoi(rest[1:n])
				if err != nil {
					number = -1
				}
				out = append(out, number)
				i += n
				continue
			}
			i += dollarQuoted(rest)
		default:
			i++
		}
	}
	return out
}

func digit(c byte) bool { return c >= '0' && c <= '9' }

// identifier reports whether c can be part of a name or number. A $ inside a
// name belongs to it.
func identifier(c byte) bool {
	return c == '_' || digit(c) || c >= 'a' && c <= 'z' || c >= 'A' && c <= 'Z' || c >= 0x80
}

// until is the length of s up to and including end, or all of s.
func until(s, end string) int {
	if i := strings.Index(s, end); i >= 0 {
		return i + len(end)
	}
	return len(s)
}

// blockComment is the length of the comment s starts with; comments nest.
func blockComment(s string) int {
	depth := 0
	for i := 0; i < len(s); {
		switch {
		case strings.HasPrefix(s[i:], "/*"):
			depth, i = depth+1, i+2
		case strings.HasPrefix(s[i:], "*/"):
			depth, i = depth-1, i+2
			if depth == 0 {
				return i
			}
		default:
			i++
		}
	}
	return len(s)
}

// escapeString reports whether the quote at i opens an E'...' string, where
// a backslash escapes the next character.
func escapeString(query string, i int) bool {
	return i > 0 && (query[i-1] == 'E' || query[i-1] == 'e') && (i == 1 || !identifier(query[i-2]) && query[i-2] != '$')
}

// quoted is the length of the quoted text s starts with. A doubled quote ends
// one text and opens the next, which reads the same.
func quoted(s string, quote byte, escapes bool) int {
	for i := 1; i < len(s); i++ {
		switch {
		case s[i] == '\\' && escapes:
			i++
		case s[i] == quote:
			return i + 1
		}
	}
	return len(s)
}

// dollarQuoted is the length of the $tag$...$tag$ s starts with, or 1 when
// the $ opens none.
func dollarQuoted(s string) int {
	n := 1
	for n < len(s) && identifier(s[n]) {
		n++
	}
	if n == len(s) || s[n] != '$' {
		return 1
	}
	tag := s[:n+1]
	return len(tag) + until(s[len(tag):], tag)
}
