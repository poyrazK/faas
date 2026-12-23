package main

// `gregale sandbox browser requests|logs|read|export` (ADR-20261206083500 §5):
// read a browser session's network and console capture, one capture read
// action each.

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"flag"
	"fmt"
	"os"
	"os/signal"
	"slices"
	"strings"
	"time"

	"github.com/onebox-faas/faas/pkg/api"
)

const (
	sandboxBrowserNetworkUsage = "usage: gregale sandbox browser requests <sandbox-id> [--limit N] [--after CURSOR] [--url-contains TEXT] [--errors] [--follow]"
	sandboxBrowserConsoleUsage = "usage: gregale sandbox browser logs <sandbox-id> [--limit N] [--after CURSOR] [--level all|warning|error] [--follow]"
	sandboxBrowserBodyUsage    = "usage: gregale sandbox browser read <sandbox-id> --entry SEQ [--output FILE]"
	sandboxBrowserHARUsage     = "usage: gregale sandbox browser export <sandbox-id> [--path /workspace/NAME.har]"
	// sandboxCaptureActionPoll is each long poll for a read's end.
	sandboxCaptureActionPoll = 20 * time.Second
)

// sandboxCaptureFollow is how soon --follow reads again after a read that
// found something; each empty read doubles the wait up to
// sandboxCaptureFollowMax, since every read counts against the session's
// capture reads (ADR-20261206083500 amendment 1). Tests shorten them.
var (
	sandboxCaptureFollow    = 2 * time.Second
	sandboxCaptureFollowMax = 30 * time.Second
)

// sandboxCaptureRead runs one capture read and returns its result JSON.
func sandboxCaptureRead(ctx context.Context, client *api.Client, id, kind string, c api.SandboxBrowserCapture) (json.RawMessage, error) {
	return sandboxActionResult(ctx, client, id, api.SandboxActionRequest{Kind: kind, SandboxBrowserCapture: c})
}

// sandboxCaptureNewestPages bounds the reads sandboxCaptureNewest makes: the
// capture keeps at most SandboxBrowserCaptureRequestsMax entries, so a full
// one is a handful of pages at the largest read.
const sandboxCaptureNewestPages = 40

// sandboxCaptureNewestMinPage is the smallest page sandboxCaptureNewest
// shrinks a read to when an agent-base that predates its stdout flush cut
// a large answer at 64 KiB (an empty result).
const sandboxCaptureNewestMinPage = 10

// sandboxCaptureNewest reads the capture from c.After to its end and answers
// one page of its newest c.Limit entries (the default when unset), each in
// its latest version: a request read while pending is listed again once it
// ends. next_after is where the last read ended, so --after continues there.
func sandboxCaptureNewest(ctx context.Context, client *api.Client, id, kind string, c api.SandboxBrowserCapture) (json.RawMessage, error) {
	keep := c.Limit
	if keep <= 0 {
		keep = api.SandboxBrowserCaptureReadDefault
	}
	c.Limit = api.SandboxBrowserCaptureReadMax
	var page map[string]json.RawMessage
	var entries []json.RawMessage
	at := map[int64]int{}
	for range sandboxCaptureNewestPages {
		raw, err := sandboxCaptureRead(ctx, client, id, kind, c)
		if err != nil {
			return nil, err
		}
		var read map[string]json.RawMessage
		if err := json.Unmarshal(raw, &read); err != nil {
			if c.Limit > sandboxCaptureNewestMinPage {
				c.Limit /= 2
				continue
			}
			return nil, fmt.Errorf("decode %s page: %w", kind, err)
		}
		var got []json.RawMessage
		var next int64
		_ = json.Unmarshal(read["entries"], &got)
		_ = json.Unmarshal(read["next_after"], &next)
		for _, e := range got {
			var key struct {
				Seq int64 `json:"seq"`
			}
			_ = json.Unmarshal(e, &key)
			if i, ok := at[key.Seq]; ok {
				entries[i] = nil
			}
			at[key.Seq] = len(entries)
			entries = append(entries, e)
		}
		page = read
		if len(got) == 0 || next <= c.After {
			break
		}
		c.After = next
	}
	entries = slices.DeleteFunc(entries, func(e json.RawMessage) bool { return e == nil })
	if len(entries) > keep {
		entries = entries[len(entries)-keep:]
	}
	if page == nil {
		page = map[string]json.RawMessage{}
	}
	list, err := json.Marshal(entries)
	if err != nil {
		return nil, err
	}
	page["entries"] = list
	return json.Marshal(page)
}

// sandboxActionResult runs one browser action, waits for it and returns its
// result JSON, or what it printed as the error.
func sandboxActionResult(ctx context.Context, client *api.Client, id string, req api.SandboxActionRequest) (json.RawMessage, error) {
	res, err := sandboxActionEnd(ctx, client, id, req)
	if err != nil {
		return nil, err
	}
	return res.Result, nil
}

func nonEmptyText(s, fallback string) string {
	if s == "" {
		return fallback
	}
	return s
}

// cmdSandboxBrowserLog is network or console: one page, or with --follow
// every new entry until interrupted.
func cmdSandboxBrowserLog(args []string, kind string) int {
	usage := sandboxBrowserNetworkUsage
	if kind == api.SandboxBrowserActionConsole {
		usage = sandboxBrowserConsoleUsage
	}
	flags, positional := splitArgsForFlags(args, "errors", "follow")
	fs := newFlagSet("sandbox browser "+kind, flag.ContinueOnError)
	limit := fs.Int("limit", 0, fmt.Sprintf("most entries a read lists, 1-%d (default %d)", api.SandboxBrowserCaptureReadMax, api.SandboxBrowserCaptureReadDefault))
	after := fs.Int64("after", 0, "continue from a previous read's next_after")
	follow := fs.Bool("follow", false, "keep reading new entries until interrupted")
	var urlContains, level *string
	var errorsOnly *bool
	if kind == api.SandboxBrowserActionNetwork {
		urlContains = fs.String("url-contains", "", "only requests whose URL contains this")
		errorsOnly = fs.Bool("errors", false, "only failed requests and statuses of 400 or more")
	} else {
		level = fs.String("level", "", "least level: all (default), warning or error")
	}
	if err := fs.Parse(flags); err != nil {
		return 1
	}
	if rejectUnexpectedFlagArgs(fs) || len(positional) != 1 {
		PrintUsage(os.Stderr, usage, "sandbox-browser")
		return 1
	}
	c := api.SandboxBrowserCapture{Limit: *limit, After: *after}
	if urlContains != nil {
		c.URLContains, c.ErrorsOnly = *urlContains, *errorsOnly
	}
	if level != nil {
		c.Level = *level
	}
	if problem := api.ValidateSandboxBrowserCapture(kind, c); problem != "" {
		printCommandValidation(os.Stderr, "%s\n", problem)
		return 1
	}
	client, err := authedClient()
	if err != nil {
		return printErr("Not logged in", err)
	}
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt)
	defer stop()
	var printed map[int64]bool
	if *follow {
		printed = map[int64]bool{}
	}
	// Without --after or --follow a read lists the newest entries, as
	// "recent" says: the capture pages oldest first, so page to its end.
	afterSet := false
	fs.Visit(func(f *flag.Flag) { afterSet = afterSet || f.Name == "after" })
	if !*follow && !afterSet {
		raw, err := sandboxCaptureNewest(ctx, client, positional[0], kind, c)
		if err != nil {
			return printErr("Could not read the browser's "+kind, err)
		}
		if _, err := printCapturePage(raw, kind, nil); err != nil {
			return printErr("Could not read the browser's "+kind, err)
		}
		return 0
	}
	wait := sandboxCaptureFollow
	for first := true; ; first = false {
		raw, err := sandboxCaptureRead(ctx, client, positional[0], kind, c)
		if err != nil {
			if !first && ctx.Err() != nil {
				return 0
			}
			return printErr("Could not read the browser's "+kind, err)
		}
		next, err := printCapturePage(raw, kind, printed)
		if err != nil {
			return printErr("Could not read the browser's "+kind, err)
		}
		if !*follow {
			return 0
		}
		if next != c.After {
			wait = sandboxCaptureFollow
		} else {
			wait = min(2*wait, sandboxCaptureFollowMax)
		}
		c.After = next
		select {
		case <-ctx.Done():
			return 0
		case <-time.After(wait):
		}
	}
}

// printCapturePage prints one read and returns where the next continues.
// JSON output is the page, or with follow one entry per line. A follow
// (printed not nil) prints a request once, when it has ended: a read lists
// one again when it changes (ADR-20261206083500 amendment 1).
func printCapturePage(raw json.RawMessage, kind string, printed map[int64]bool) (int64, error) {
	follow := printed != nil
	if kind == api.SandboxBrowserActionNetwork {
		var page api.SandboxBrowserNetworkPage
		if err := json.Unmarshal(raw, &page); err != nil {
			return 0, fmt.Errorf("decode network page: %w", err)
		}
		if follow {
			page.Entries = slices.DeleteFunc(page.Entries, func(e api.SandboxBrowserNetworkEntry) bool {
				return e.State == "pending" || printed[e.Seq]
			})
			for _, e := range page.Entries {
				printed[e.Seq] = true
			}
		}
		switch {
		case jsonOutput && follow:
			_ = writeNDJSON(page.Entries)
		case jsonOutput:
			_ = writeJSON(page)
		default:
			for _, e := range page.Entries {
				_, _ = fmt.Fprintln(osStdout, networkLine(e))
			}
			if page.Dropped > 0 && !follow {
				_, _ = fmt.Fprintf(os.Stderr, "%d older requests rolled off; a session keeps its last %d.\n", page.Dropped, api.SandboxBrowserCaptureRequestsMax)
			}
		}
		return page.NextAfter, nil
	}
	var page api.SandboxBrowserConsolePage
	if err := json.Unmarshal(raw, &page); err != nil {
		return 0, fmt.Errorf("decode console page: %w", err)
	}
	switch {
	case jsonOutput && follow:
		_ = writeNDJSON(page.Entries)
	case jsonOutput:
		_ = writeJSON(page)
	default:
		for _, e := range page.Entries {
			_, _ = fmt.Fprintln(osStdout, consoleLine(e))
		}
	}
	return page.NextAfter, nil
}

func networkLine(e api.SandboxBrowserNetworkEntry) string {
	status := fmt.Sprint(e.Status)
	switch e.State {
	case "pending":
		status = "..."
	case "failed":
		status = "ERR"
	}
	line := fmt.Sprintf("%6d  %-4s %-7s %-10s %8s  %s", e.Seq, status, e.Method, strings.ToLower(e.Type), durationText(e.DurationMS), e.URL)
	if e.Error != "" {
		line += "  (" + e.Error + ")"
	}
	return line
}

func durationText(ms float64) string {
	if ms <= 0 {
		return "-"
	}
	if ms < 1000 {
		return fmt.Sprintf("%.0fms", ms)
	}
	return fmt.Sprintf("%.2fs", ms/1000)
}

func consoleLine(e api.SandboxBrowserConsoleEntry) string {
	at := e.Time
	if t, err := time.Parse(time.RFC3339Nano, e.Time); err == nil {
		at = t.Local().Format("15:04:05.000")
	}
	line := fmt.Sprintf("%6d  %s  %-7s %-9s %s", e.Seq, at, e.Level, e.Source, e.Text)
	if e.URL != "" {
		line += fmt.Sprintf("  (%s:%d)", e.URL, e.Line)
	}
	return line
}

// cmdSandboxBrowserBody prints one request's kept body: as it is to stdout
// or to --output, a base64 one decoded.
func cmdSandboxBrowserBody(args []string) int {
	flags, positional := splitArgsForFlags(args)
	fs := newFlagSet("sandbox browser read", flag.ContinueOnError)
	entry := fs.Int64("entry", 0, "the request's seq, from network")
	out := fs.String("output", "", "write the body to this file instead of stdout")
	if err := fs.Parse(flags); err != nil {
		return 1
	}
	if rejectUnexpectedFlagArgs(fs) || len(positional) != 1 || *entry < 1 {
		PrintUsage(os.Stderr, sandboxBrowserBodyUsage, "sandbox-browser")
		return 1
	}
	client, err := authedClient()
	if err != nil {
		return printErr("Not logged in", err)
	}
	raw, err := sandboxCaptureRead(context.Background(), client, positional[0], api.SandboxBrowserActionNetworkBody,
		api.SandboxBrowserCapture{Entry: *entry})
	if err != nil {
		return printErr("Could not read the body", err)
	}
	var body api.SandboxBrowserNetworkBody
	if err := json.Unmarshal(raw, &body); err != nil {
		return printErr("Could not read the body", err)
	}
	if jsonOutput {
		return jsonOut(writeJSON(body))
	}
	data := []byte(body.Body)
	if body.Encoding == "base64" {
		if data, err = base64.StdEncoding.DecodeString(body.Body); err != nil {
			return printErr("Could not decode the body", err)
		}
	}
	if *out != "" {
		if err := os.WriteFile(*out, data, 0o600); err != nil {
			return printErr("Could not write the body", err)
		}
	} else {
		_, _ = osStdout.Write(data)
	}
	if body.Truncated {
		_, _ = fmt.Fprintf(os.Stderr, "Cut at %d bytes; a read returns at most that much of a body.\n", api.SandboxBrowserCaptureBodyReadMaxBytes)
	}
	return 0
}

// cmdSandboxBrowserHAR writes the session's captured requests as a HAR file
// in its workspace.
func cmdSandboxBrowserHAR(args []string) int {
	flags, positional := splitArgsForFlags(args)
	fs := newFlagSet("sandbox browser export", flag.ContinueOnError)
	path := fs.String("path", "", "where to write it, under /workspace, ending .har (default /workspace/gregale-<ms>.har)")
	if err := fs.Parse(flags); err != nil {
		return 1
	}
	if rejectUnexpectedFlagArgs(fs) || len(positional) != 1 {
		PrintUsage(os.Stderr, sandboxBrowserHARUsage, "sandbox-browser")
		return 1
	}
	c := api.SandboxBrowserCapture{Path: *path}
	if problem := api.ValidateSandboxBrowserCapture(api.SandboxBrowserActionHAR, c); problem != "" {
		printCommandValidation(os.Stderr, "%s\n", problem)
		return 1
	}
	client, err := authedClient()
	if err != nil {
		return printErr("Not logged in", err)
	}
	raw, err := sandboxCaptureRead(context.Background(), client, positional[0], api.SandboxBrowserActionHAR, c)
	if err != nil {
		return printErr("Could not write the HAR file", err)
	}
	var har api.SandboxBrowserHAR
	if err := json.Unmarshal(raw, &har); err != nil {
		return printErr("Could not write the HAR file", err)
	}
	if jsonOutput {
		return jsonOut(writeJSON(har))
	}
	_, _ = fmt.Fprintf(osStdout, "%s\n", har.Path)
	_, _ = fmt.Fprintf(os.Stderr, "Wrote %d requests (%d bytes); read the file with the sandbox files API or an SDK.\n", har.Entries, har.Bytes)
	return 0
}
