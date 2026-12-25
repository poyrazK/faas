package textmerge

import (
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

func TestUnified(t *testing.T) {
	long := func(edit map[int]string) string {
		var b strings.Builder
		for i := range 30 {
			line := "line " + string(rune('a'+i%26)) + "\n"
			if e, ok := edit[i]; ok {
				line = e
			}
			b.WriteString(line)
		}
		return b.String()
	}
	for _, tc := range []struct{ name, a, b, want string }{
		{name: "same", a: "x\n", b: "x\n"},
		{name: "one line", a: "a\nb\nc\n", b: "a\nB\nc\n", want: "@@ -1,3 +1,3 @@\n a\n-b\n+B\n c\n"},
		{name: "new file", b: "a\nb\n", want: "@@ -0,0 +1,2 @@\n+a\n+b\n"},
		{name: "emptied", a: "a\n", want: "@@ -1 +0,0 @@\n-a\n"},
		{name: "last newline", a: "a\nb", b: "a\nb\n", want: "@@ -1,2 +1,2 @@\n a\n-b\n\\ No newline at end of file\n+b\n"},
		{name: "near changes share a hunk", a: long(nil), b: long(map[int]string{5: "five\n", 12: "twelve\n"})},
		{name: "far changes do not", a: long(nil), b: long(map[int]string{5: "five\n", 13: "", 25: "x\ny\n"})},
	} {
		t.Run(tc.name, func(t *testing.T) {
			got, ok := Unified([]byte(tc.a), []byte(tc.b))
			if !ok || (tc.want != "" && string(got) != tc.want) || (tc.a == tc.b) != (len(got) == 0) {
				t.Fatalf("ok=%v\n%s", ok, got)
			}
			if tc.a == tc.b {
				return
			}
			// patch(1) turns a into b with it.
			patch, err := exec.LookPath("patch")
			if err != nil {
				t.Skip("no patch command")
			}
			dir := t.TempDir()
			file := filepath.Join(dir, "f")
			if err := os.WriteFile(file, []byte(tc.a), 0o600); err != nil {
				t.Fatal(err)
			}
			cmd := exec.Command(patch, "-s", "f")
			cmd.Dir, cmd.Stdin = dir, strings.NewReader("--- f\n+++ f\n"+string(got))
			if out, err := cmd.CombinedOutput(); err != nil {
				t.Fatalf("patch: %v %s\n%s", err, out, got)
			}
			if now, _ := os.ReadFile(file); string(now) != tc.b { // patch removes a file it empties
				t.Fatalf("patched to %q, want %q", now, tc.b)
			}
		})
	}
	if _, ok := Unified([]byte(strings.Repeat("a\n", 3000)), []byte(strings.Repeat("b\n", 3000))); ok {
		t.Fatal("a rewrite past the limit was compared")
	}
}
