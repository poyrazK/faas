package textmerge

import (
	"bytes"
	"fmt"
	"math/rand/v2"
	"testing"
)

func TestConflicts(t *testing.T) {
	const base = "a\nb\nc\nd\ne\nf\n"
	show := func(cs []Conflict) (s string) {
		for _, c := range cs {
			s += fmt.Sprintf("%d,%d %q %q %q;", c.LocalLine, c.RemoteLine, c.Base, c.Local, c.Remote)
		}
		return s
	}
	for _, tt := range []struct{ name, local, remote, want string }{
		{"no conflict", "A\nb\nc\nd\ne\nf\n", "a\nb\nc\nd\ne\nF\n", ""},
		{"the same line", "a\nL\nc\nd\ne\nf\n", "a\nR\nc\nd\ne\nf\n", `2,2 "b\n" "L\n" "R\n";`},
		{"after lines added here", "x\ny\na\nb\nc\nL\ne\nf\n", "a\nb\nc\nR\ne\nf\n", `6,4 "d\n" "L\n" "R\n";`},
		{"a deletion", "a\nb\nd\ne\nf\n", "a\nb\nR\nd\ne\nf\n", `3,3 "c\n" "" "R\n";`},
		{"one change over two", "a\nL\nd\ne\nf\n", "a\nR\nc\nd\nS\nf\n", `2,2 "b\nc\n" "L\n" "R\nc\n";`},
		{"two places", "a\nL\nc\nd\nL\nf\n", "a\nR\nc\nd\nR\nf\n", `2,2 "b\n" "L\n" "R\n";5,5 "e\n" "L\n" "R\n";`},
		{"both appended", base + "l\n", base + "r\n", `7,7 "" "l\n" "r\n";`},
	} {
		t.Run(tt.name, func(t *testing.T) {
			got, ok := Conflicts([]byte(base), []byte(tt.local), []byte(tt.remote))
			if !ok || show(got) != tt.want {
				t.Fatalf("got %s %t, want %s", show(got), ok, tt.want)
			}
		})
	}
	if got, ok := Differences([]byte("a\nl\nz\n"), []byte("a\nr\nz\n")); !ok || show(got) != `2,2 "" "l\n" "r\n";` {
		t.Errorf("differences: %s", show(got))
	}
}

// TestConflictsAgreeWithMerge: over random texts, Conflicts is empty exactly
// when Merge succeeds, and each place is at the line it says in each version.
func TestConflictsAgreeWithMerge(t *testing.T) {
	rng := rand.New(rand.NewPCG(3, 4))
	text := func() []byte {
		var b bytes.Buffer
		for range rng.IntN(20) {
			_, _ = fmt.Fprintf(&b, "%d\n", rng.IntN(4))
		}
		return b.Bytes()
	}
	at := func(v []byte, line int, want []byte) bool {
		return bytes.HasPrefix(joinLines(splitLines(v)[line-1:]), want)
	}
	for range 20000 {
		b, l, r := text(), text(), text()
		cs, ok := Conflicts(b, l, r)
		if _, merged := Merge(b, l, r); !ok || merged != (len(cs) == 0) {
			t.Fatalf("Merge(%q, %q, %q) merged %t with conflicts %v", b, l, r, merged, cs)
		}
		for _, c := range cs {
			if !at(l, c.LocalLine, c.Local) || !at(r, c.RemoteLine, c.Remote) {
				t.Fatalf("Conflicts(%q, %q, %q): %+v is not where it says", b, l, r, c)
			}
		}
	}
}
