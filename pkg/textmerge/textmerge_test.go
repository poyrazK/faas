package textmerge

import (
	"bytes"
	"fmt"
	"math/rand/v2"
	"strings"
	"testing"
)

func TestMerge(t *testing.T) {
	const base = "a\nb\nc\nd\ne\n"
	for _, tt := range []struct{ name, base, local, remote, want string }{
		{"different lines", base, "A\nb\nc\nd\ne\n", "a\nb\nc\nd\nE\n", "A\nb\nc\nd\nE\n"},
		{"one line between", base, "a\nB\nc\nd\ne\n", "a\nb\nc\nD\ne\n", "a\nB\nc\nD\ne\n"},
		{"insert and delete", base, "x\na\nb\nc\nd\ne\n", "a\nb\nc\nd\n", "x\na\nb\nc\nd\n"},
		{"append here, edit there", base, base + "f\n", "A\nb\nc\nd\ne\n", "A\nb\nc\nd\ne\nf\n"},
		{"the same change", base, "a\nb\nC\nd\ne\n", "a\nb\nC\nd\ne\n", "a\nb\nC\nd\ne\n"},
		{"the same change and another", base, "a\nB\nc\nd\ne\n", "a\nB\nc\nd\nE\n", "a\nB\nc\nd\nE\n"},
		{"one side unchanged", base, base, "a\n", "a\n"},
		{"no last newline", "a\nb\nc", "A\nb\nc", "a\nb\nC", "A\nb\nC"},
		{"line endings", "a\r\nb\r\nc\r\n", "A\r\nb\r\nc\r\n", "a\r\nb\r\nC\r\n", "A\r\nb\r\nC\r\n"},
	} {
		t.Run(tt.name, func(t *testing.T) {
			for _, swap := range []bool{false, true} {
				l, r := tt.local, tt.remote
				if swap {
					l, r = r, l
				}
				got, ok := Merge([]byte(tt.base), []byte(l), []byte(r))
				if !ok || string(got) != tt.want {
					t.Fatalf("Merge(swap %t) = %q %t, want %q", swap, got, ok, tt.want)
				}
			}
		})
	}
}

func TestMergeRefuses(t *testing.T) {
	const base = "a\nb\nc\n"
	far := strings.Repeat("x\n", maxEdits+1)
	for name, sides := range map[string][3]string{
		"the same line":          {base, "a\nL\nc\n", "a\nR\nc\n"},
		"lines next to another":  {base, "a\nL\nc\n", "a\nb\nR\n"},
		"edit and delete":        {base, "a\nL\nc\n", "a\nc\n"},
		"appends in one place":   {base, base + "l\n", base + "r\n"},
		"inserts in one place":   {base, "a\nl\nb\nc\n", "a\nr\nb\nc\n"},
		"both written from none": {"", "l\n", "r\n"},
		"too far apart":          {base, far, "a\nb\nR\n"},
	} {
		if got, ok := Merge([]byte(sides[0]), []byte(sides[1]), []byte(sides[2])); ok {
			t.Errorf("%s merged to %q", name, got)
		}
	}
}

// TestDiffRebuilds: a diff's hunks turn a into b, over random texts of few
// distinct lines, where alignments are ambiguous.
func TestDiffRebuilds(t *testing.T) {
	rng := rand.New(rand.NewPCG(1, 2))
	text := func() []byte {
		var b bytes.Buffer
		for range rng.IntN(30) {
			_, _ = fmt.Fprintf(&b, "%d\n", rng.IntN(4))
		}
		return b.Bytes()
	}
	for range 5000 {
		a, b := text(), text()
		al, bl := splitLines(a), splitLines(b)
		hunks, ok := diff(al, bl)
		if !ok {
			t.Fatal("refused a short text")
		}
		var out bytes.Buffer
		at := 0
		for i, h := range hunks {
			if h.a0 < at || (i > 0 && h.a0 == at) {
				t.Fatalf("hunks touch: %v", hunks)
			}
			writeLines(&out, al[at:h.a0])
			writeLines(&out, bl[h.b0:h.b1])
			at = h.a1
		}
		writeLines(&out, al[at:])
		if !bytes.Equal(out.Bytes(), b) {
			t.Fatalf("diff(%q, %q) rebuilds %q", a, b, out.Bytes())
		}
		// Merging with an unchanged side answers the changed one.
		if got, ok := Merge(a, a, b); !ok || !bytes.Equal(got, b) {
			t.Fatalf("Merge(%q, same, %q) = %q %t", a, b, got, ok)
		}
	}
}
