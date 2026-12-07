// Package rediscli reads and prints Redis replies the way redis-cli does on a
// terminal (ADR-20261116192126): `gregale redis exec` in guest-init and the
// `gregale redis connect` prompt share it. It encodes requests, reads replies
// with a byte bound, and formats them.
package rediscli

import (
	"bufio"
	"errors"
	"fmt"
	"io"
	"strconv"
	"strings"
)

const (
	maxDepth    = 32
	maxElements = 1 << 20
)

var ErrReplyTooLarge = errors.New("the reply is larger than the command can print")

// Request encodes args as one RESP array of bulk strings.
func Request(args []string) []byte {
	var b strings.Builder
	fmt.Fprintf(&b, "*%d\r\n", len(args))
	for _, arg := range args {
		fmt.Fprintf(&b, "$%d\r\n%s\r\n", len(arg), arg)
	}
	return []byte(b.String())
}

// Reply is one parsed reply.
type Reply struct {
	kind     byte // '+', '-', ':', '$', '*', and the RESP3 types
	text     string
	nil      bool
	elements []Reply
}

// limitedReader fails once more than limit bytes are read.
type limitedReader struct {
	r     *bufio.Reader
	limit int
}

func (l *limitedReader) take(n int) error {
	l.limit -= n
	if l.limit < 0 {
		return ErrReplyTooLarge
	}
	return nil
}

func (l *limitedReader) line() (string, error) {
	s, err := l.r.ReadString('\n')
	if err != nil {
		return "", err
	}
	if err := l.take(len(s)); err != nil {
		return "", err
	}
	return strings.TrimSuffix(strings.TrimSuffix(s, "\n"), "\r"), nil
}

// ReadReply reads one reply of at most maxBytes.
func ReadReply(r io.Reader, maxBytes int) (Reply, error) {
	return (&limitedReader{r: bufio.NewReader(r), limit: maxBytes}).reply(0)
}

// Reader reads successive replies from one connection, each of at most
// maxBytes, keeping bytes buffered between them.
type Reader struct {
	r        *bufio.Reader
	maxBytes int
}

// NewReader reads replies from r.
func NewReader(r io.Reader, maxBytes int) *Reader {
	return &Reader{r: bufio.NewReader(r), maxBytes: maxBytes}
}

// Read reads the next reply.
func (r *Reader) Read() (Reply, error) {
	return (&limitedReader{r: r.r, limit: r.maxBytes}).reply(0)
}

func (l *limitedReader) reply(depth int) (Reply, error) {
	if depth > maxDepth {
		return Reply{}, errors.New("the reply is nested too deeply")
	}
	header, err := l.line()
	if err != nil {
		return Reply{}, err
	}
	if header == "" {
		return Reply{}, errors.New("malformed reply")
	}
	kind, rest := header[0], header[1:]
	switch kind {
	case '+', '-', ':', ',', '(', '#':
		return Reply{kind: kind, text: rest}, nil
	case '_':
		return Reply{kind: kind, nil: true}, nil
	case '$', '=', '!':
		n, err := strconv.Atoi(rest)
		if err != nil || n < -1 {
			return Reply{}, errors.New("malformed bulk reply length")
		}
		if n == -1 {
			return Reply{kind: kind, nil: true}, nil
		}
		if err := l.take(n + 2); err != nil {
			return Reply{}, err
		}
		buf := make([]byte, n+2)
		if _, err := io.ReadFull(l.r, buf); err != nil {
			return Reply{}, err
		}
		return Reply{kind: kind, text: string(buf[:n])}, nil
	case '*', '~', '>', '%', '|':
		n, err := strconv.Atoi(rest)
		if err != nil || n < -1 || n > maxElements {
			return Reply{}, errors.New("malformed aggregate reply length")
		}
		if n == -1 {
			return Reply{kind: kind, nil: true}, nil
		}
		if kind == '%' || kind == '|' {
			n *= 2
		}
		out := Reply{kind: kind, elements: make([]Reply, 0, min(n, 1024))}
		for range n {
			element, err := l.reply(depth + 1)
			if err != nil {
				return Reply{}, err
			}
			out.elements = append(out.elements, element)
		}
		if kind == '|' {
			// Attributes come before the reply they describe.
			return l.reply(depth)
		}
		return out, nil
	}
	return Reply{}, fmt.Errorf("unknown reply type %q", kind)
}

// Format prints a reply as redis-cli does on a terminal.
func Format(reply Reply) string {
	var b strings.Builder
	writeReply(&b, reply, "")
	return b.String()
}

func writeReply(b *strings.Builder, reply Reply, indent string) {
	switch {
	case reply.nil:
		b.WriteString("(nil)\n")
		return
	case reply.kind == '+':
		b.WriteString(reply.text + "\n")
	case reply.kind == '-' || reply.kind == '!':
		b.WriteString("(error) " + reply.text + "\n")
	case reply.kind == ':' || reply.kind == '(':
		b.WriteString("(integer) " + reply.text + "\n")
	case reply.kind == ',':
		b.WriteString("(double) " + reply.text + "\n")
	case reply.kind == '#':
		if reply.text == "t" {
			b.WriteString("(true)\n")
		} else {
			b.WriteString("(false)\n")
		}
	case reply.kind == '=':
		// Verbatim strings carry a three-letter format before a colon.
		text := reply.text
		if len(text) >= 4 && text[3] == ':' {
			text = text[4:]
		}
		b.WriteString(text + "\n")
	case reply.kind == '$':
		b.WriteString(strconv.Quote(reply.text) + "\n")
	default:
		if len(reply.elements) == 0 {
			b.WriteString("(empty array)\n")
			return
		}
		width := len(strconv.Itoa(len(reply.elements)))
		for i, element := range reply.elements {
			label := fmt.Sprintf("%*d) ", width, i+1)
			if i > 0 {
				b.WriteString(indent)
			}
			b.WriteString(label)
			writeReply(b, element, indent+strings.Repeat(" ", len(label)))
		}
	}
}

// IsError reports whether the reply is a Redis error.
func (r Reply) IsError() bool { return r.kind == '-' || r.kind == '!' }

// IsPush reports whether the reply is a RESP3 push (a pub/sub message or a
// tracking invalidation) rather than the answer to a command.
func (r Reply) IsPush() bool { return r.kind == '>' }

// Text is a simple, error or bulk reply's text.
func (r Reply) Text() string { return r.text }

// IsNil reports a nil reply.
func (r Reply) IsNil() bool { return r.nil }

// Elements are an aggregate reply's elements.
func (r Reply) Elements() []Reply { return r.elements }

// Int is an integer reply's value.
func (r Reply) Int() (int64, error) {
	if r.kind != ':' {
		return 0, fmt.Errorf("not an integer reply: %q", r.text)
	}
	return strconv.ParseInt(r.text, 10, 64)
}

// RequestBytes encodes args, which may hold binary data, as one RESP array.
func RequestBytes(args ...[]byte) []byte {
	out := fmt.Appendf(nil, "*%d\r\n", len(args))
	for _, arg := range args {
		out = fmt.Appendf(out, "$%d\r\n", len(arg))
		out = append(out, arg...)
		out = append(out, '\r', '\n')
	}
	return out
}
