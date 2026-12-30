package main

// Browser actions from the CLI (ADR-20261211201414 §7): `gregale sandbox
// browser action run` posts any browser action kind with its fields, waits
// for it to end and prints the page it left.

import (
	"context"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"os"
	"slices"
	"strings"

	"github.com/onebox-faas/faas/pkg/api"
)

const sandboxBrowserActUsage = "usage: gregale sandbox browser action run <sandbox-id> <kind> [--ref N | --selector CSS] [--url URL] " +
	"[--text TEXT] [--submit] [--key KEY] [--direction up|down] [--value V]... [--path P]... [--wait-for C] [--wait-ms N] [--tab N] " +
	"[--button left|middle|right] [--clicks N] [--to-ref N | --to-selector CSS] [--checked | --unchecked] [--reason R] [--name CREDENTIAL] [--screenshot FILE]"

// sandboxBrowserActFlags are an action's fields as flags.
type sandboxBrowserActFlags struct {
	req        api.SandboxActionRequest
	text       string
	values     repeatedFlag
	paths      repeatedFlag
	checked    bool
	unchecked  bool
	screenshot string
}

func newSandboxBrowserActFlagSet(f *sandboxBrowserActFlags) *flag.FlagSet {
	fs := newFlagSet("sandbox browser action run", flag.ContinueOnError)
	fs.IntVar(&f.req.Ref, "ref", 0, "the element's ref, from the last snapshot")
	fs.StringVar(&f.req.Selector, "selector", "", "a CSS selector naming the element in place of --ref (its first rendered match); "+
		"or what --wait-for selector waits for")
	fs.StringVar(&f.req.URL, "url", "", "navigate's and tab_open's URL")
	fs.StringVar(&f.text, "text", "", "what type enters, or what wait --wait-for text|url_contains looks for")
	fs.BoolVar(&f.req.Submit, "submit", false, "type presses Enter after the text")
	fs.StringVar(&f.req.Key, "key", "", "press's key: "+strings.Join(api.SandboxBrowserKeys, ", "))
	fs.StringVar(&f.req.Direction, "direction", "", "scroll's direction: up or down")
	fs.Var(&f.values, "value", "a select option, by value or visible label (repeat for several)")
	fs.Var(&f.paths, "path", "a file under /workspace to upload (repeat for several)")
	fs.StringVar(&f.req.WaitFor, "wait-for", "", "wait's condition: "+strings.Join(api.SandboxBrowserWaitFor, ", "))
	fs.Int64Var(&f.req.WaitMS, "wait-ms", 0, "wait --wait-for ms's milliseconds")
	fs.IntVar(&f.req.Tab, "tab", 0, "tab_switch's and tab_close's tab, from the snapshot's tabs")
	fs.StringVar(&f.req.Button, "button", "", "click's mouse button: left, middle or right")
	fs.IntVar(&f.req.ClickCount, "clicks", 0, fmt.Sprintf("click's count, 1 to %d: 2 double-clicks", api.SandboxBrowserClickCountMax))
	fs.IntVar(&f.req.ToRef, "to-ref", 0, "drag's target element, from the last snapshot")
	fs.StringVar(&f.req.ToSelector, "to-selector", "", "drag's target element as a CSS selector")
	fs.BoolVar(&f.checked, "checked", false, "check ticks the element")
	fs.BoolVar(&f.unchecked, "unchecked", false, "check unticks the element")
	fs.StringVar(&f.req.Reason, "reason", "", "request_help's reason: "+strings.Join(api.SandboxBrowserHelpReasons, ", "))
	fs.StringVar(&f.req.Name, "name", "", "type_secret's typed credential, by name (sandbox session create --type-credential)")
	fs.StringVar(&f.screenshot, "screenshot", "", "also capture the viewport and write the JPEG to this file")
	return fs
}

func cmdSandboxBrowserAct(args []string) int {
	var f sandboxBrowserActFlags
	flags, positional := splitArgsForFlags(args, "submit", "checked", "unchecked")
	fs := newSandboxBrowserActFlagSet(&f)
	if err := fs.Parse(flags); err != nil {
		return 1
	}
	if rejectUnexpectedFlagArgs(fs) || len(positional) != 2 {
		PrintUsage(os.Stderr, sandboxBrowserActUsage, "sandbox-browser")
		return 1
	}
	req, problem := f.request(positional[1], fs)
	if problem != "" {
		printCommandValidation(os.Stderr, "%s\n", problem)
		return 1
	}
	if refuseJSONWithStdoutFile(f.screenshot) {
		return 1
	}
	client, err := authedClient()
	if err != nil {
		return printErr("Not logged in", err)
	}
	return runSandboxBrowserAct(context.Background(), client, positional[0], req, f.screenshot)
}

// request is the action the flags name, or why it is refused.
func (f *sandboxBrowserActFlags) request(kind string, fs *flag.FlagSet) (api.SandboxActionRequest, string) {
	req := f.req
	req.Kind = kind
	req.Values, req.Paths = f.values, f.paths
	set := map[string]bool{}
	fs.Visit(func(fl *flag.Flag) { set[fl.Name] = true })
	if set["text"] {
		req.Text = &f.text
	}
	switch {
	case f.checked && f.unchecked:
		return req, "--checked and --unchecked are each a state; give one"
	case f.checked || f.unchecked:
		state := f.checked
		req.Checked = &state
	}
	req.Screenshot = f.screenshot != ""
	if !slices.Contains(api.SandboxBrowserActionKinds, kind) || kind == api.SandboxBrowserActionMCP || api.IsSandboxBrowserCaptureKind(kind) ||
		api.IsSandboxBrowserStorageStateKind(kind) || kind == api.SandboxBrowserActionPDF || kind == api.SandboxBrowserActionExtract {
		return req, "kind must be a page action: navigate, click, type, press, scroll, back, snapshot, select, hover, wait, upload, " +
			"tab_open, tab_switch, tab_close, drag, check, request_help or type_secret (gregale sandbox browser pdf generate, data extract and state import " +
			"have their own commands)"
	}
	if kind == api.SandboxBrowserActionRequestHelp {
		if problem := api.ValidateSandboxBrowserHelp(req.Reason); problem != "" {
			return req, problem
		}
	} else if req.Reason != "" {
		return req, "--reason goes with request_help"
	}
	if kind == api.SandboxBrowserActionTypeSecret {
		if problem := api.ValidateSandboxBrowserTypeSecret(req.Name); problem != "" {
			return req, problem
		}
		if req.Text != nil {
			return req, "type_secret takes --name, never the value"
		}
	} else if req.Name != "" {
		return req, "--name goes with type_secret"
	}
	return req, api.ValidateSandboxBrowserForm(kind, req.Ref, req.Button, req.WaitFor, req.SandboxBrowserForm)
}

// runSandboxBrowserAct runs the action and prints the page it left, or the
// whole action with --json.
func runSandboxBrowserAct(ctx context.Context, client *api.Client, id string, req api.SandboxActionRequest, screenshot string) int {
	res, err := sandboxActionEnd(ctx, client, id, req)
	if err != nil {
		if p := pageLoadProblem("The page did not load", res.Output); p != nil && res.ExitCode != nil {
			return printErr("The page did not load", p)
		}
		if p := humanControlProblem("A person holds the browser", res.Output, res.ExitCode); p != nil {
			return printErr("A person holds the browser", p)
		}
		return printErr("The browser action failed", err)
	}
	if screenshot != "" {
		if res.ScreenshotURL == "" {
			return printErr("Could not keep the screenshot", errors.New("the page could not be captured"))
		}
		data, err := client.SandboxActionScreenshot(ctx, id, res.Seq)
		if err == nil {
			err = downloadToFile(screenshot, func(w io.Writer) error { _, err := w.Write(data); return err })
		}
		if err != nil {
			return printErr("Could not write the screenshot", err)
		}
	}
	if jsonOutput {
		if code := jsonOut(writeJSON(res)); code != 0 {
			return code
		}
	} else {
		printSandboxBrowserPage(res)
		if req.Kind == api.SandboxBrowserActionRequestHelp {
			_, _ = fmt.Fprintf(osStdout, "Asked for help with %s (at most one message per session every %d minutes).\n"+
				"They open the live view with: gregale sandbox browser watch %s --control\n",
				api.SandboxDesktopHelpReasonText(req.Reason), api.SandboxBrowserChallengeNotifyIntervalSec/60, id)
		}
	}
	return sandboxBrowserWaitExit(res)
}

// sandboxBrowserWaitExit is 1 for a wait whose condition never held before
// its timeout, so a script sees it without reading wait_met; 0 otherwise.
func sandboxBrowserWaitExit(res api.SandboxActionResult) int {
	var page struct {
		WaitMet *bool `json:"wait_met"`
	}
	if res.Kind == "wait" && json.Unmarshal(res.Result, &page) == nil && page.WaitMet != nil && !*page.WaitMet {
		return 1
	}
	return 0
}

// sandboxBrowserPage is the part of an action's snapshot the CLI prints.
// more_elements is a bool on the wire (the guest and apid send one): as an
// int it failed the whole decode, and every action printed a blank line.
type sandboxBrowserPage struct {
	URL      string `json:"url"`
	Title    string `json:"title"`
	Status   int    `json:"status"`
	WaitMet  *bool  `json:"wait_met"`
	Elements []struct {
		Ref  int    `json:"ref"`
		Role string `json:"role"`
		Name string `json:"name"`
		// Frame is the origin of the cross-origin frame the element is in
		// (ADR-20261128180713 §4); "" for the page's.
		Frame string `json:"frame"`
	} `json:"elements"`
	MoreElements bool `json:"more_elements"`
	Downloads    []struct {
		State string `json:"state"`
		Bytes int64  `json:"bytes"`
		Path  string `json:"path"`
	} `json:"downloads"`
	Dialogs []struct {
		Type    string `json:"type"`
		Message string `json:"message"`
		Answer  string `json:"answer"`
		By      string `json:"by"`
	} `json:"dialogs"`
}

func printSandboxBrowserPage(res api.SandboxActionResult) {
	var page sandboxBrowserPage
	if json.Unmarshal(res.Result, &page) != nil {
		_, _ = fmt.Fprintln(osStdout, strings.TrimSpace(res.Output))
		return
	}
	_, _ = fmt.Fprintf(osStdout, "%s %s\n", page.URL, page.Title)
	if page.WaitMet != nil && !*page.WaitMet {
		_, _ = fmt.Fprintln(osStdout, "The wait ended at the action's timeout without its condition.")
	}
	for _, e := range page.Elements {
		if e.Frame != "" {
			_, _ = fmt.Fprintf(osStdout, "  [%d] %s %s (in frame %s)\n", e.Ref, e.Role, e.Name, e.Frame)
			continue
		}
		_, _ = fmt.Fprintf(osStdout, "  [%d] %s %s\n", e.Ref, e.Role, e.Name)
	}
	if page.MoreElements {
		_, _ = fmt.Fprintln(osStdout, "  ... more elements; name one with --selector")
	}
	for _, d := range page.Dialogs {
		_, _ = fmt.Fprintf(osStdout, "Dialog: %s %q %s by %s\n", d.Type, d.Message, d.Answer, d.By)
	}
	for _, d := range page.Downloads {
		_, _ = fmt.Fprintf(osStdout, "Download: /workspace/%s %s (%d bytes)\n", d.Path, d.State, d.Bytes)
	}
	if res.ScreenshotURL != "" {
		_, _ = fmt.Fprintf(osStdout, "Screenshot: action %d\n", res.Seq)
	}
}
