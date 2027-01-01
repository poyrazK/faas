package main

import (
	"flag"
	"fmt"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"time"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/safetext"
)

const dispatchDocsFeedback = "docs-feedback"

// cmdDocsFeedback is `gregalectl docs-feedback`: reports customers' agents
// sent about docs pages (ADR-20261223190000), newest first. The text is
// untrusted, so control characters never reach the terminal.
func cmdDocsFeedback(args []string) int {
	fs := flag.NewFlagSet(dispatchDocsFeedback, flag.ContinueOnError)
	since := fs.String("since", "720h", "window, a duration up to 4320h")
	page := fs.String("page", "", "only this docs page slug")
	limit := fs.Int("limit", 0, "maximum rows (default 100, max 500)")
	if !parseOperatorFlags(fs, args) {
		return 2
	}
	d, err := time.ParseDuration(strings.TrimSpace(*since))
	if err != nil || d <= 0 || d > api.DocsFeedbackRetention {
		_, _ = fmt.Fprintf(osStderr, "gregalectl %s: --since must be a duration like 24h, at most %.0fh\n", dispatchDocsFeedback, api.DocsFeedbackRetention.Hours())
		return 2
	}
	if *limit < 0 || *limit > api.DocsFeedbackListMaxLimit {
		_, _ = fmt.Fprintf(osStderr, "gregalectl %s: --limit must be 1..%d\n", dispatchDocsFeedback, api.DocsFeedbackListMaxLimit)
		return 2
	}
	query := url.Values{"since": {d.String()}}
	if *page != "" {
		query.Set("page", *page)
	}
	if *limit > 0 {
		query.Set("limit", strconv.Itoa(*limit))
	}
	var out api.DocsFeedbackList
	if code := operatorAPIRequest(dispatchDocsFeedback, http.MethodGet, "/v1/admin/docs-feedback?"+query.Encode(), nil, &out, "", false); code != 0 {
		return code
	}
	if jsonEnabled() {
		return emitOperatorJSON(out)
	}
	printDocsFeedback(out, d)
	return 0
}

func printDocsFeedback(list api.DocsFeedbackList, window time.Duration) {
	for _, f := range list.Items {
		_, _ = fmt.Fprintf(osStdout, "received_at=%s page=%s section=%s account_id=%s id=%s\n",
			f.ReceivedAt.UTC().Format(time.RFC3339), f.Page, dash(safetext.Terminal(f.Section)), f.AccountID, f.ID)
		_ = safetext.WriteTerminalLines(osStdout, "  ", f.Feedback)
	}
	if len(list.Items) == 0 {
		_, _ = fmt.Fprintf(osStdout, "no docs feedback in the last %s\n", window)
	}
	if list.Truncated {
		_, _ = fmt.Fprintln(osStdout, "truncated=true (narrow --since or raise --limit to see more)")
	}
}
