package api

import (
	"encoding/json"
	"fmt"
	"os"
	"strings"
	"testing"
)

func TestValidateSandboxBrowserDialogAnswer(t *testing.T) {
	long := strings.Repeat("é", SandboxBrowserDialogTextMaxChars)
	for _, tc := range []struct {
		name string
		kind string
		d    *SandboxBrowserDialogAnswer
		want string
	}{
		{"none", "click", nil, ""},
		{"dismiss", "click", &SandboxBrowserDialogAnswer{}, ""},
		{"accept with text", "snapshot", &SandboxBrowserDialogAnswer{Accept: true, Text: long}, ""},
		{"mcp", SandboxBrowserActionMCP, &SandboxBrowserDialogAnswer{Accept: true}, "mcp takes no dialog answer"},
		{"capture read", SandboxBrowserActionNetwork, &SandboxBrowserDialogAnswer{}, "network takes no dialog answer"},
		{"desktop", "desktop_click", &SandboxBrowserDialogAnswer{}, "desktop_click takes no dialog answer"},
		{"text without accept", "click", &SandboxBrowserDialogAnswer{Text: "x"}, "goes with dialog.accept"},
		{"too long", "click", &SandboxBrowserDialogAnswer{Accept: true, Text: long + "x"}, fmt.Sprintf("at most %d characters, got %d; see %s", SandboxBrowserDialogTextMaxChars, SandboxBrowserDialogTextMaxChars+1, SandboxBrowserDocsURL)},
		{"NUL", "click", &SandboxBrowserDialogAnswer{Accept: true, Text: "a\x00"}, "not text"},
		{"invalid UTF-8", "click", &SandboxBrowserDialogAnswer{Accept: true, Text: "\xff"}, "not text"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			got := ValidateSandboxBrowserDialogAnswer(tc.kind, tc.d)
			if (tc.want == "") != (got == "") || !strings.Contains(got, tc.want) {
				t.Fatalf("got %q, want %q", got, tc.want)
			}
		})
	}
}

func TestValidSandboxBrowserDialogs(t *testing.T) {
	for p, want := range map[string]bool{"": true, "accept": true, "dismiss": true, "leave": true, "auto": false, "ACCEPT": false} {
		if got := ValidSandboxBrowserDialogs(p); got != want {
			t.Errorf("ValidSandboxBrowserDialogs(%q) = %v, want %v", p, got, want)
		}
	}
}

func TestSandboxActionRequestDialogField(t *testing.T) {
	var r SandboxActionRequest
	if err := json.Unmarshal([]byte(`{"kind":"click","ref":3,"dialog":{"accept":true,"text":"Ada"}}`), &r); err != nil {
		t.Fatal(err)
	}
	if r.Dialog == nil || !r.Dialog.Accept || r.Dialog.Text != "Ada" {
		t.Fatalf("dialog = %+v", r.Dialog)
	}
	out, err := json.Marshal(SandboxActionRequest{Kind: "click"})
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(string(out), "dialog") {
		t.Fatalf("an action without a dialog answer sends none: %s", out)
	}
}

// TestGuestDialogBoundsMatchLimits pins the guest's copies of the dialog
// limits and policies to pkg/api's.
func TestGuestDialogBoundsMatchLimits(t *testing.T) {
	src, err := os.ReadFile("../../images/agent-base/gregale-browser.mjs")
	if err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{
		fmt.Sprintf("export const DIALOG_POLICIES = ['auto', '%s'];", strings.Join(SandboxBrowserDialogPolicies, "', '")),
		fmt.Sprintf("export const DIALOG_LOG_MAX = %d;", SandboxBrowserDialogLogMax),
		fmt.Sprintf("export const DIALOG_TEXT_MAX = %d;", SandboxBrowserDialogTextMaxChars),
		fmt.Sprintf("export const DIALOG_CLIENT_GRACE_MS = %d_%03d;", SandboxBrowserDialogClientGraceMs/1000, SandboxBrowserDialogClientGraceMs%1000),
	} {
		if !strings.Contains(string(src), want) {
			t.Errorf("gregale-browser.mjs does not hold %q", want)
		}
	}
}
