package api

import (
	"fmt"
	"slices"
	"strings"
	"unicode/utf8"
)

// Sandbox browser JavaScript dialogs (ADR-20261206152828).

// SandboxBrowserDialogPolicies are the dialog policies a browser session
// may be created with (§2); unset is auto: alerts and "Leave site?" are
// accepted, confirm and prompt dismissed.
var SandboxBrowserDialogPolicies = []string{"accept", "dismiss", "leave"}

// ValidSandboxBrowserDialogs reports whether p is a dialog policy, "" (auto)
// included.
func ValidSandboxBrowserDialogs(p string) bool {
	return p == "" || slices.Contains(SandboxBrowserDialogPolicies, p)
}

// SandboxBrowserDialogAnswer is an action's answer to a JavaScript dialog
// (§3): OK (Accept) or Cancel, and a prompt's answer text with OK.
type SandboxBrowserDialogAnswer struct {
	Accept bool   `json:"accept"`
	Text   string `json:"text,omitempty"`
}

// SandboxBrowserDialog is a JavaScript dialog as a page action's result
// reports it (§4): in dialogs, those that opened during the action, and in
// dialog_open, one still open on the action's tab.
type SandboxBrowserDialog struct {
	Type          string `json:"type"`
	Message       string `json:"message"`
	URL           string `json:"url,omitempty"`
	DefaultPrompt string `json:"default_prompt,omitempty"`
	// Answer is accepted, dismissed or open; By is who answered: policy,
	// action, person or client.
	Answer string `json:"answer"`
	By     string `json:"by,omitempty"`
	Tab    int    `json:"tab,omitempty"`
}

// SandboxBrowserDialogReport is the dialog part of a page action's result.
type SandboxBrowserDialogReport struct {
	Dialogs    []SandboxBrowserDialog `json:"dialogs,omitempty"`
	DialogOpen *SandboxBrowserDialog  `json:"dialog_open,omitempty"`
}

// SandboxBrowserDialogKind reports whether kind takes a dialog answer: every
// browser action but the capture reads, the storage state kinds, pdf,
// extract and mcp, whose dialogs the session's policy answers.
func SandboxBrowserDialogKind(kind string) bool {
	return kind != SandboxBrowserActionMCP && kind != SandboxBrowserActionPDF && kind != SandboxBrowserActionExtract &&
		!IsSandboxBrowserCaptureKind(kind) &&
		!IsSandboxBrowserStorageStateKind(kind) && slices.Contains(SandboxBrowserActionKinds, kind)
}

// ValidateSandboxBrowserDialogAnswer says why d is not an answer kind's
// action takes, or "". Store, apid and vmmd apply the same rules.
func ValidateSandboxBrowserDialogAnswer(kind string, d *SandboxBrowserDialogAnswer) string {
	if d == nil {
		return ""
	}
	if !SandboxBrowserDialogKind(kind) {
		return kind + " takes no dialog answer; the session's dialog policy answers its dialogs"
	}
	if d.Text == "" {
		return ""
	}
	switch {
	case !d.Accept:
		return "dialog.text goes with dialog.accept: true"
	case !utf8.ValidString(d.Text) || strings.ContainsRune(d.Text, 0):
		return "dialog.text is not text"
	case utf8.RuneCountInString(d.Text) > SandboxBrowserDialogTextMaxChars:
		return fmt.Sprintf("dialog.text is at most %d characters, got %d; see %s",
			SandboxBrowserDialogTextMaxChars, utf8.RuneCountInString(d.Text), SandboxBrowserDocsURL)
	}
	return ""
}
