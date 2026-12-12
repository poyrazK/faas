package main

// `gregale sandbox session watch` (ADR-20261124075005 amendment 27): the
// person a desktop agent asked for help opens the desktop's live view. The
// link is the view port's preview URL with a fresh preview token, read from
// GET /v1/sandboxes/{id}/ports/{port}; notifications never carry one.

import (
	"context"
	"flag"
	"fmt"
	"net/url"
	"os"

	"github.com/onebox-faas/faas/pkg/api"
)

const sandboxWatchUsage = "usage: gregale sandbox session watch <id> [--view-only]"

func cmdSandboxSessionWatch(args []string) int {
	flags, positional := splitArgsForFlags(args, "view-only")
	fs := newFlagSet("sandbox session watch", flag.ContinueOnError)
	viewOnly := fs.Bool("view-only", false, "the view without mouse and keyboard")
	if err := fs.Parse(flags); err != nil {
		return 1
	}
	if rejectUnexpectedFlagArgs(fs) || len(positional) != 1 {
		PrintUsage(os.Stderr, sandboxWatchUsage, "sandbox-sessions")
		return 1
	}
	client, err := authedClient()
	if err != nil {
		return printErr("Not logged in", err)
	}
	port := api.SandboxDesktopViewPort
	if *viewOnly {
		port = api.SandboxDesktopViewOnlyPort
	}
	p, err := client.GetSandboxPort(context.Background(), positional[0], port)
	if err != nil {
		return printErr("Could not read the desktop's live view (is it a desktop session?)", err)
	}
	link := sandboxWatchLink(p)
	if jsonOutput {
		return jsonOut(writeJSON(map[string]any{"sandbox_id": positional[0], "url": link, "view_only": *viewOnly,
			"expires_at": p.PreviewTokenExpiresAt}))
	}
	_, _ = fmt.Fprintln(osStdout, link)
	if p.PreviewTokenExpiresAt != nil {
		_, _ = fmt.Fprintf(os.Stderr, "Open it once before %s; it signs this browser in to the view. Do not share it.\n",
			p.PreviewTokenExpiresAt.Local().Format("15:04"))
	}
	return 0
}

// sandboxWatchLink is the view's URL with its preview token, when the port
// is private.
func sandboxWatchLink(p api.SandboxPort) string {
	if p.PreviewToken == "" {
		return p.URL
	}
	u, err := url.Parse(p.URL)
	if err != nil {
		return p.URL
	}
	q := u.Query()
	q.Set(api.SandboxPreviewTokenParam, p.PreviewToken)
	u.RawQuery = q.Encode()
	return u.String()
}
