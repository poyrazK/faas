package agenttools

import (
	"bytes"
	"encoding/json"
	"fmt"
	"time"

	"github.com/onebox-faas/faas/pkg/api"
)

// browserResultElements is how many elements a shortened result keeps
// before it drops more.
const browserResultElements = 40

// ActionEnd is what an ended action of a session left, whichever tool
// drives the session: the command's exit code and output, and how its
// session ended. ExitCode is nil when the command never reported.
type ActionEnd struct {
	SessionID   string
	Kind        string
	Seq         int
	ExitCode    *int
	Output      []byte
	OutcomeCode string
	// A desktop action's: the screen its call was scaled from,
	// WIDTHxHEIGHT or empty, whether it asked for a screenshot, and the
	// size of the one it kept, or 0.
	ScaleFrom       string
	AskedScreenshot bool
	ScreenshotBytes int64
	// A sandbox action's: its ID and, from its arguments, an artifact
	// transfer's command, name, expiry, key and access (a dependency
	// import's is "dependency:…"), and the checkpoint a restored or forked
	// session started from, on its first action.
	ID                string
	Exec              *api.SandboxExecAction
	ArtifactName      string
	ArtifactExpiresAt *time.Time
	ArtifactKey       string
	ArtifactAccessID  string
	CheckpointID      string
	WorkspaceFork     bool
}

// BrowserResult is an ended gregale_browser action as the model reads it,
// the same behind every door: the page's snapshot, or why the action
// failed. The URLs are the RAP door's, whose caller holds a credential
// that reads them; a run in a VM holds none.
type BrowserResult struct {
	SessionID    string            `json:"session_id"`
	Action       string            `json:"action"`
	Seq          int               `json:"seq"`
	URL          string            `json:"url,omitempty"`
	Title        string            `json:"title,omitempty"`
	Status       int               `json:"status,omitempty"`
	Elements     []json.RawMessage `json:"elements,omitempty"`
	MoreElements bool              `json:"more_elements,omitempty"`
	Text         string            `json:"text,omitempty"`
	Truncated    bool              `json:"truncated,omitempty"`
	// Tabs, WaitMet and PopupsBlocked come from ADR-20261128180713 §3.
	Tabs          []json.RawMessage `json:"tabs,omitempty"`
	WaitMet       *bool             `json:"wait_met,omitempty"`
	PopupsBlocked int               `json:"popups_blocked,omitempty"`
	// Downloads are the files the action downloaded into the workspace
	// (ADR-20261201180101 §2).
	Downloads []json.RawMessage `json:"downloads,omitempty"`
	// Challenge is the CAPTCHA the page shows, and Notice tells the model a
	// person was asked to solve it (ADR-20261202083459 §3).
	Challenge json.RawMessage `json:"challenge,omitempty"`
	Notice    string          `json:"notice,omitempty"`
	// TypedSecret is the credential's name, the site and the field a
	// type_secret typed into, never the value (ADR-20261202083459
	// amendment 2).
	TypedSecret json.RawMessage `json:"typed_secret,omitempty"`
	ResultURL   string          `json:"result_url,omitempty"`
	// ScreenshotURL serves the action's screenshot; ScreenshotError says
	// why an asked-for one was not kept.
	ScreenshotURL   string `json:"screenshot_url,omitempty"`
	ScreenshotError string `json:"screenshot_error,omitempty"`
	// ScreenshotClipped: the full-page screenshot is the page's top-left
	// part (ADR-20261208072512 §1).
	ScreenshotClipped bool `json:"screenshot_clipped,omitempty"`
	// PDF is a pdf action's {path, bytes}; PDFURL serves the PDF, and
	// PDFError says why it was not kept (ADR-20261208072512 §3).
	PDF      json.RawMessage `json:"pdf,omitempty"`
	PDFURL   string          `json:"pdf_url,omitempty"`
	PDFError string          `json:"pdf_error,omitempty"`
	// Extract is an extract action's answer: its data and where it came
	// from (ADR-20261210083758 §4).
	Extract json.RawMessage `json:"extract,omitempty"`
	// Capture is a capture read's answer (ADR-20261206083500 §4).
	Capture json.RawMessage `json:"capture,omitempty"`
	// Dialogs are the JavaScript dialogs the action saw, and DialogOpen
	// one still open on its tab (ADR-20261206152828 §4).
	Dialogs    []json.RawMessage `json:"dialogs,omitempty"`
	DialogOpen json.RawMessage   `json:"dialog_open,omitempty"`
	Error      string            `json:"error,omitempty"`
}

// browserSnapshot is gregale-browser act's output.
type browserSnapshot struct {
	URL           string            `json:"url"`
	Title         string            `json:"title"`
	Status        int               `json:"status"`
	Elements      []json.RawMessage `json:"elements"`
	MoreElements  bool              `json:"more_elements"`
	Text          string            `json:"text"`
	Truncated     bool              `json:"truncated"`
	Tabs          []json.RawMessage `json:"tabs"`
	WaitMet       *bool             `json:"wait_met"`
	PopupsBlocked int               `json:"popups_blocked"`
	Downloads     []json.RawMessage `json:"downloads"`
	Challenge     json.RawMessage   `json:"challenge"`
	TypedSecret   json.RawMessage   `json:"typed_secret"`
	Dialogs       []json.RawMessage `json:"dialogs"`
	DialogOpen    json.RawMessage   `json:"dialog_open"`
	// ADR-20261208072512 §1: a full-page screenshot cut to its largest
	// size, or not kept for being over the size cap.
	ScreenshotClipped  bool `json:"screenshot_clipped"`
	ScreenshotTooLarge bool `json:"screenshot_too_large"`
	// ScreenshotWithheld: card details on the page could not be covered, so
	// no screenshot was taken (ADR-20261128180713 §4).
	ScreenshotWithheld bool `json:"screenshot_withheld"`
}

// BrowserScreenshotWithheld is why a screenshot was withheld.
const BrowserScreenshotWithheld = "card details on the page could not be covered, so no screenshot was taken; try again once the page has settled"

// BrowserDialogNotice is what the model reads when its tab has a dialog
// open (ADR-20261206152828 §4).
const BrowserDialogNotice = "A JavaScript dialog is open on the tab, so the page shows no snapshot. Answer it with dialog " +
	"({accept, text}) on your next action; a snapshot with dialog only answers it."

// BrowserChallengeNotice is what the model reads when its page shows a
// CAPTCHA. Agents get no live link (ADR-20261128180713 §1).
const BrowserChallengeNotice = "A CAPTCHA is on the page. Gregale does not solve CAPTCHAs; it needs a person in the live view, " +
	"and the account is alerted. Do not try to solve it. Take a snapshot later to continue, or tell the user it is waiting."

// BrowserHelpNotice is what the model reads once its request_help ended
// well (ADR-20261202083459 amendment 1).
const BrowserHelpNotice = "The person who runs you has been asked to help in the browser's live view (they get at most one message per " +
	"session every 15 minutes). Leave the page as it is. While they hold control your actions are refused; take a snapshot later to see " +
	"whether they are done, or tell the user it is waiting."

// BrowserEnd reads what the action left: the snapshot when the command
// exited 0 with its JSON, and otherwise why it failed.
func BrowserEnd(end ActionEnd) BrowserResult {
	action := end.Kind
	if end.Seq == 1 {
		action = "open"
	}
	result := BrowserResult{SessionID: end.SessionID, Action: action, Seq: end.Seq}
	var snap browserSnapshot
	switch {
	case end.ExitCode != nil && *end.ExitCode == 0 && api.IsSandboxBrowserCaptureKind(end.Kind) && json.Valid(end.Output):
		result.Capture = json.RawMessage(bytes.TrimSpace(end.Output))
	case end.ExitCode != nil && *end.ExitCode == 0 && end.Kind == api.SandboxBrowserActionPDF && json.Valid(end.Output):
		result.PDF = json.RawMessage(bytes.TrimSpace(end.Output))
	case end.ExitCode != nil && *end.ExitCode == 0 && end.Kind == api.SandboxBrowserActionExtract && json.Valid(end.Output):
		result.Extract = json.RawMessage(bytes.TrimSpace(end.Output))
	case end.ExitCode != nil && *end.ExitCode == 0 && json.Unmarshal(end.Output, &snap) == nil:
		result.URL, result.Title, result.Status, result.Elements = snap.URL, snap.Title, snap.Status, snap.Elements
		result.MoreElements, result.Text, result.Truncated = snap.MoreElements, snap.Text, snap.Truncated
		result.Tabs, result.WaitMet, result.PopupsBlocked, result.Downloads = snap.Tabs, snap.WaitMet, snap.PopupsBlocked, snap.Downloads
		result.TypedSecret = snap.TypedSecret
		result.Dialogs, result.ScreenshotClipped = snap.Dialogs, snap.ScreenshotClipped
		if snap.ScreenshotWithheld {
			result.ScreenshotError = BrowserScreenshotWithheld
		}
		if len(snap.Challenge) > 0 && string(snap.Challenge) != "null" {
			result.Challenge, result.Notice = snap.Challenge, BrowserChallengeNotice
		}
		if len(snap.DialogOpen) > 0 && string(snap.DialogOpen) != "null" {
			result.DialogOpen, result.Notice = snap.DialogOpen, BrowserDialogNotice
		}
		if end.Kind == api.SandboxBrowserActionRequestHelp {
			result.Notice = BrowserHelpNotice
		}
	case end.ExitCode == nil:
		result.Error = "the session ended before the action finished"
		if end.OutcomeCode != "" {
			result.Error += " (" + end.OutcomeCode + ")"
		}
	case len(end.Output) > 0:
		result.Error = string(bytes.ToValidUTF8(bytes.TrimSpace(end.Output), nil))
	default:
		result.Error = fmt.Sprintf("the action exited %d", *end.ExitCode)
	}
	return result
}

// JSON is the result as the tool result's text.
func (r BrowserResult) JSON() string {
	text, _ := json.Marshal(r)
	return string(text)
}

// Shorter takes one step toward a smaller result: an extract or a capture
// read first, then the text, the elements, the tabs, downloads and
// dialogs, then the title and error, and last an overlong URL. It reports
// false when nothing is left to drop. What a step drops, result_url still
// reads whole, where the result has one.
func (r BrowserResult) Shorter() (BrowserResult, bool) {
	switch {
	case len(r.Extract) > 0:
		r.Extract = nil
		r.Error = "the extracted data is too large for one message" + r.readWhole("; read it whole at result_url")
	case len(r.Capture) > 0:
		if r.Capture = shortenCapture(r.Capture); r.Capture == nil {
			r.Error = "the read's answer is too large for one message; " + r.readWhole("read it whole at result_url, or ") +
				"ask for a smaller limit"
		}
	case r.Text != "":
		r.Text, r.Truncated = Shorten(r.Text), true
	case len(r.Elements) > browserResultElements:
		r.Elements, r.MoreElements = r.Elements[:browserResultElements], true
	case len(r.Elements) > 0:
		r.Elements, r.MoreElements = r.Elements[:len(r.Elements)/2], true
	case len(r.Tabs) > 0:
		r.Tabs = nil
	case len(r.Downloads) > 0:
		r.Downloads = r.Downloads[:len(r.Downloads)/2]
	case len(r.Dialogs) > 0:
		r.Dialogs = r.Dialogs[:len(r.Dialogs)/2]
	case r.Title != "" || r.Error != "":
		r.Title, r.Error = Shorten(r.Title), Shorten(r.Error)
	case len(r.URL) > 256:
		// A page can make its own URL as long as it likes.
		r.URL = ShortenTo(r.URL, 256)
	default:
		return r, false
	}
	return r, true
}

// readWhole is hint where the result has a result_url to read it at.
func (r BrowserResult) readWhole(hint string) string {
	if r.ResultURL == "" {
		return ""
	}
	return hint
}

// shortenCapture halves a capture read's answer: it keeps the first half
// of its entries, so next_after continues from the last one kept, or the
// first half of a body. An answer it cannot halve is dropped, and the
// result says so.
func shortenCapture(raw json.RawMessage) json.RawMessage {
	var page map[string]json.RawMessage
	if json.Unmarshal(raw, &page) != nil {
		return nil
	}
	var entries []json.RawMessage
	if json.Unmarshal(page["entries"], &entries) == nil && len(entries) > 1 {
		kept := entries[:len(entries)/2]
		var last struct {
			Seq int64 `json:"seq"`
		}
		_ = json.Unmarshal(kept[len(kept)-1], &last)
		page["entries"], _ = json.Marshal(kept)
		page["next_after"], _ = json.Marshal(last.Seq)
		page["shortened"] = json.RawMessage("true")
		out, _ := json.Marshal(page)
		return out
	}
	var body string
	if json.Unmarshal(page["body"], &body) == nil && len(body) > 64 {
		n := len(body) / 2
		if string(page["encoding"]) == `"base64"` {
			n -= n % 4
		}
		page["body"], _ = json.Marshal(ShortenTo(body, n))
		page["truncated"] = json.RawMessage("true")
		out, _ := json.Marshal(page)
		return out
	}
	return nil
}
