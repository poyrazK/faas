package agentcontext

import (
	"errors"
	"strings"
	"testing"
)

func TestTopicKey(t *testing.T) {
	for _, tc := range []struct{ in, want string }{
		{"Refund policy", "refund policy"},
		{"  refund-POLICY?? ", "refund policy"},
		{"Ünïcode & co", "ünïcode co"},
		{"!!!", ""},
		{strings.Repeat("word ", 40), strings.TrimSpace(strings.Repeat("word ", 24))},
	} {
		if got := TopicKey(tc.in); got != tc.want {
			t.Errorf("TopicKey(%q) = %q; want %q", tc.in, got, tc.want)
		}
	}
}

func TestAppendSection(t *testing.T) {
	for _, tc := range []struct{ in, want string }{
		{"", "## Refunds\n\nWithin 30 days.\n"},
		{"# Doc\n", "# Doc\n\n## Refunds\n\nWithin 30 days.\n"},
		{"# Doc", "# Doc\n\n## Refunds\n\nWithin 30 days.\n"},
	} {
		if got := string(AppendSection([]byte(tc.in), " Refunds\n", "\nWithin 30 days.\n\n")); got != tc.want {
			t.Errorf("AppendSection(%q) = %q; want %q", tc.in, got, tc.want)
		}
	}
}

func TestEditBundle(t *testing.T) {
	m := Manifest{Name: "frontend"}
	b, err := EditBundle(m, map[string][]byte{"b.md": []byte("B\n"), "a.md": []byte("A\n")})
	if err != nil || len(b.Files) != 2 || b.Files[0].Path != "a.md" || b.Digest == "" {
		t.Fatalf("EditBundle = %+v, %v", b, err)
	}
	for name, files := range map[string]map[string][]byte{
		"manifest": {ManifestPath: []byte("name: x\n")},
		"unclean":  {"../x.md": []byte("x")},
		"binary":   {"x.md": {0, 1}},
		"empty":    {},
		"secret":   {"x.md": []byte("STRIPE_SECRET_KEY=sk_live_" + strings.Repeat("a1B2c3D4", 4) + "\n")},
	} {
		var p *Problem
		if _, err := EditBundle(m, files); !errors.As(err, &p) {
			t.Errorf("%s: err = %v; want a problem", name, err)
		}
	}
}

func TestApplyUnifiedDiff(t *testing.T) {
	files := map[string][]byte{
		"instructions/ui.md": []byte("# UI\n\nUse Dialog.\nNever use alert().\n\nKeep forms short.\n"),
	}
	diff := "Here is the edit:\n```diff\n" +
		"--- a/instructions/ui.md\n+++ b/instructions/ui.md\n" +
		"@@ -3,2 +3,3 @@\n Use Dialog.\n-Never use alert().\n+Never use alert() or confirm().\n+Prefer toasts for status.\n" +
		"--- /dev/null\n+++ b/instructions/forms.md\n@@ -0,0 +1,2 @@\n+# Forms\n+One column.\n" +
		"```\n"
	out, changed, err := ApplyUnifiedDiff(files, diff)
	if err != nil {
		t.Fatal(err)
	}
	if want := "# UI\n\nUse Dialog.\nNever use alert() or confirm().\nPrefer toasts for status.\n\nKeep forms short.\n"; string(out["instructions/ui.md"]) != want {
		t.Fatalf("ui.md = %q", out["instructions/ui.md"])
	}
	if string(out["instructions/forms.md"]) != "# Forms\nOne column.\n" || len(changed) != 2 {
		t.Fatalf("forms.md = %q, changed %v", out["instructions/forms.md"], changed)
	}
	if string(files["instructions/ui.md"]) == string(out["instructions/ui.md"]) {
		t.Fatal("the input map was changed")
	}

	// A hunk whose line numbers are off still applies where its context is.
	shifted := "--- a/instructions/ui.md\n+++ b/instructions/ui.md\n@@ -40,1 +40,1 @@\n-Keep forms short.\n+Keep forms very short.\n"
	if out, _, err := ApplyUnifiedDiff(files, shifted); err != nil || !strings.Contains(string(out["instructions/ui.md"]), "very short") {
		t.Fatalf("shifted hunk: %v", err)
	}

	for name, bad := range map[string]string{
		"no diff":  "I think you should say confirm() too.",
		"mismatch": "--- a/instructions/ui.md\n+++ b/instructions/ui.md\n@@ -1,1 +1,1 @@\n-# Not here\n+# UI2\n",
		"delete":   "--- a/instructions/ui.md\n+++ /dev/null\n@@ -1,1 +0,0 @@\n-# UI\n",
		"rename":   "--- a/instructions/ui.md\n+++ b/instructions/other.md\n@@ -1,1 +1,1 @@\n-# UI\n+# U\n",
		"missing":  "--- a/nope.md\n+++ b/nope.md\n@@ -1,1 +1,1 @@\n-x\n+y\n",
		"recreate": "--- /dev/null\n+++ b/instructions/ui.md\n@@ -0,0 +1,1 @@\n+x\n",
		"escape":   "--- /dev/null\n+++ b/../etc/passwd\n@@ -0,0 +1,1 @@\n+x\n",
		"manifest": "--- /dev/null\n+++ b/context.yaml\n@@ -0,0 +1,1 @@\n+name: x\n",
		"no hunks": "--- a/instructions/ui.md\n+++ b/instructions/ui.md\n",
		"twice":    "--- a/instructions/ui.md\n+++ b/instructions/ui.md\n@@ -1 +1 @@\n-# UI\n+# A\n--- a/instructions/ui.md\n+++ b/instructions/ui.md\n@@ -1 +1 @@\n-# A\n+# B\n",
		"bad hunk": "--- a/instructions/ui.md\n+++ b/instructions/ui.md\n@@ -1 +1 @@\n?# UI\n",
	} {
		var p *Problem
		if _, _, err := ApplyUnifiedDiff(files, bad); !errors.As(err, &p) {
			t.Errorf("%s: err = %v; want a problem", name, err)
		}
	}
}
