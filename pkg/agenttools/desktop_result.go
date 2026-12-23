package agenttools

import (
	"bytes"
	"encoding/json"
	"fmt"
	"strconv"
	"strings"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/desktopscale"
)

// DesktopResult is an ended gregale_desktop action as the model reads it,
// the same behind every door. The URLs are the RAP door's, whose caller
// holds a credential that reads them; a run in a VM holds none, and the
// capability gateway hands it the screen as a picture in the result.
type DesktopResult struct {
	SessionID string `json:"session_id"`
	Action    string `json:"action"`
	Seq       int    `json:"seq"`
	// Output is the command's text, such as windows' list.
	Output          string `json:"output,omitempty"`
	ResultURL       string `json:"result_url,omitempty"`
	ScreenshotURL   string `json:"screenshot_url,omitempty"`
	ScreenshotError string `json:"screenshot_error,omitempty"`
	// ScreenWidth and ScreenHeight are a scaled call's screen, which its
	// screenshot and tree were scaled down from (ADR-20261124075005
	// amendment 17).
	ScreenWidth  int    `json:"screen_width,omitempty"`
	ScreenHeight int    `json:"screen_height,omitempty"`
	Error        string `json:"error,omitempty"`
	// Notice tells the model a person was asked for help (amendment 27).
	Notice string `json:"notice,omitempty"`
	// A steps call's (amendment 23): how many steps ran, the one that
	// failed, and the outputs of those that printed one. OutputTruncated
	// is whether vmmd cut an output or the error, or dropped step outputs,
	// to keep the answer within its limits.
	StepsDone       *int              `json:"steps_done,omitempty"`
	FailedStep      int               `json:"failed_step,omitempty"`
	StepOutputs     []json.RawMessage `json:"step_outputs,omitempty"`
	OutputTruncated bool              `json:"output_truncated,omitempty"`
}

// DesktopOutcome reads what the action left: its output when the command
// exited 0, and otherwise why it failed. A door then adds what it knows:
// where the screenshot is, and the screen the call was scaled from.
func DesktopOutcome(end ActionEnd) DesktopResult {
	action := strings.TrimPrefix(end.Kind, "desktop_")
	if end.Seq == 1 {
		action = "open"
	}
	result := DesktopResult{SessionID: end.SessionID, Action: action, Seq: end.Seq}
	out := string(bytes.ToValidUTF8(bytes.TrimSpace(end.Output), nil))
	switch {
	case end.ExitCode == nil:
		result.Error = "the session ended before the action finished"
		if end.OutcomeCode != "" {
			result.Error += " (" + end.OutcomeCode + ")"
		}
	case *end.ExitCode != 0 && out != "":
		result.Error = strings.TrimPrefix(out, "gregale-desktop: ")
	case *end.ExitCode != 0:
		result.Error = fmt.Sprintf("the action exited %d", *end.ExitCode)
	default:
		result.Output = out
	}
	return result
}

// NoteShot says why an action that asked for a screenshot, and did not
// fail, kept none.
func (r *DesktopResult) NoteShot(end ActionEnd) {
	if end.ScreenshotBytes <= 0 && end.AskedScreenshot && r.Error == "" {
		r.ScreenshotError = fmt.Sprintf("the screenshot was not kept: the screen could not be captured, or it was over %d bytes",
			api.SandboxScreenshotMaxBytes)
	}
}

// Scale answers a scaled call (ADR-20261124075005 amendment 17) in its
// scaled screenshot's pixels: the screen it was scaled from, and its tree,
// element points and found text (amendment 25). fit is the scaled
// screenshot's size, WIDTHxHEIGHT, or empty for a call that was not
// scaled. A steps call's outputs are its door's to scale.
func (r *DesktopResult) Scale(end ActionEnd) (fit string) {
	w, h, ok := desktopscale.ParseSize(end.ScaleFrom)
	if !ok {
		return ""
	}
	iw, ih, f := desktopscale.Fit(w, h)
	if f == 1 {
		return ""
	}
	r.ScreenWidth, r.ScreenHeight = w, h
	switch end.Kind {
	case "desktop_tree":
		r.Output = desktopscale.Tree(r.Output, w, h)
	case "desktop_element":
		r.Output = desktopscale.ElementOutput(r.Output, w, h)
		r.Error = desktopscale.ElementOutput(r.Error, w, h)
	case api.SandboxDesktopActionFindText, "desktop_click":
		r.Output = desktopscale.TextOutput(r.Output, w, h)
		r.Error = desktopscale.TextError(r.Error, w, h)
	}
	return strconv.Itoa(iw) + "x" + strconv.Itoa(ih)
}

// DesktopEnd is the ended action as the capability gateway answers it,
// and the size its screenshot is scaled to, or empty.
func DesktopEnd(end ActionEnd) (result DesktopResult, fit string) {
	result = DesktopOutcome(end)
	result.NoteShot(end)
	return result, result.Scale(end)
}

// JSON is the result as the tool result's text.
func (r DesktopResult) JSON() string {
	text, _ := json.Marshal(r)
	return string(text)
}

// Shorter takes one step toward a smaller result: the output and the
// error, each cut by a quarter. It reports false when neither is left.
func (r DesktopResult) Shorter() (DesktopResult, bool) {
	if r.Output == "" && r.Error == "" {
		return r, false
	}
	r.Output, r.Error = Shorten(r.Output), Shorten(r.Error)
	return r, true
}
