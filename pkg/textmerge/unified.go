package textmerge

import (
	"bytes"
	"fmt"
)

// unifiedContext is the unchanged lines shown around a change.
const unifiedContext = 3

// Unified answers the change from a to b as the hunks of a unified diff,
// without file headers: empty when they are the same, and false when they
// are too far apart to compare.
func Unified(a, b []byte) ([]byte, bool) {
	was, now := splitLines(a), splitLines(b)
	hunks, ok := diff(was, now)
	if !ok {
		return nil, false
	}
	var out bytes.Buffer
	for len(hunks) > 0 {
		// Changes whose context would touch share one hunk.
		n := 1
		for n < len(hunks) && hunks[n].a0-hunks[n-1].a1 <= 2*unifiedContext {
			n++
		}
		writeUnified(&out, was, now, hunks[:n])
		hunks = hunks[n:]
	}
	return out.Bytes(), true
}

func writeUnified(out *bytes.Buffer, was, now [][]byte, hunks []hunk) {
	first, last := hunks[0], hunks[len(hunks)-1]
	before := min(unifiedContext, first.a0)
	after := min(unifiedContext, len(was)-last.a1)
	a0, a1 := first.a0-before, last.a1+after
	b0, b1 := first.b0-before, last.b1+after
	_, _ = fmt.Fprintf(out, "@@ -%s +%s @@\n", unifiedRange(a0, a1), unifiedRange(b0, b1))
	at := a0
	for _, h := range hunks {
		writePrefixed(out, ' ', was[at:h.a0])
		writePrefixed(out, '-', was[h.a0:h.a1])
		writePrefixed(out, '+', now[h.b0:h.b1])
		at = h.a1
	}
	writePrefixed(out, ' ', was[at:a1])
}

// unifiedRange is a hunk's start line and length; an empty range names the
// line before it.
func unifiedRange(from, to int) string {
	switch to - from {
	case 0:
		return fmt.Sprintf("%d,0", from)
	case 1:
		return fmt.Sprint(from + 1)
	}
	return fmt.Sprintf("%d,%d", from+1, to-from)
}

func writePrefixed(out *bytes.Buffer, prefix byte, lines [][]byte) {
	for _, line := range lines {
		out.WriteByte(prefix)
		out.Write(line)
		if !bytes.HasSuffix(line, []byte("\n")) {
			out.WriteString("\n\\ No newline at end of file\n")
		}
	}
}
