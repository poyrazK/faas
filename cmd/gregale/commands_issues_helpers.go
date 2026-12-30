package main

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"os"
	"strconv"
	"strings"
	"text/tabwriter"
	"time"

	"github.com/onebox-faas/faas/pkg/api"
)

// listIssuePages follows next cursors until limit issues are collected, or
// every page with all (r128: list had no way past the first page but a
// copied cursor). With neither it returns one page, as before.
func listIssuePages(ctx context.Context, c *api.Client, app string, opts api.IssueListOptions, limit int, all bool) (api.ListIssuesResponse, error) {
	var out api.ListIssuesResponse
	for {
		page, err := c.ListIssuesWithOptions(ctx, app, opts)
		if err != nil {
			return out, err
		}
		out.Items = append(out.Items, page.Items...)
		out.NextCursor = page.NextCursor
		if out.AutomaticCapture == nil {
			out.AutomaticCapture = page.AutomaticCapture
		} else if page.AutomaticCapture != nil {
			out.AutomaticCapture.Suggested = out.AutomaticCapture.Suggested || page.AutomaticCapture.Suggested
		}
		if limit > 0 && len(out.Items) >= limit {
			if len(out.Items) > limit {
				// The page's cursor points past items cut here; resuming
				// from it would skip them.
				out.Items = out.Items[:limit]
				out.NextCursor = ""
			}
			return out, nil
		}
		if page.NextCursor == "" || (!all && limit == 0) {
			return out, nil
		}
		opts.Cursor = page.NextCursor
	}
}

// issueTimeArg accepts an RFC3339 time or a duration ("36h", "7d") and
// returns RFC3339. sign is -1 for a time in the past (--since) and +1 for
// one ahead (--until). An empty value stays empty.
func issueTimeArg(value string, sign int) (string, error) {
	value = strings.TrimSpace(value)
	if value == "" {
		return "", nil
	}
	if t, err := time.Parse(time.RFC3339, value); err == nil {
		return t.UTC().Format(time.RFC3339), nil
	}
	var d time.Duration
	if days, ok := strings.CutSuffix(value, "d"); ok {
		n, err := strconv.Atoi(days)
		if err != nil || n <= 0 {
			return "", fmt.Errorf("%q is not an RFC3339 time or a duration such as 7d or 36h", value)
		}
		d = time.Duration(n) * 24 * time.Hour
	} else {
		var err error
		if d, err = time.ParseDuration(value); err != nil || d <= 0 {
			return "", fmt.Errorf("%q is not an RFC3339 time or a duration such as 7d or 36h", value)
		}
	}
	return time.Now().UTC().Add(time.Duration(sign) * d).Format(time.RFC3339), nil
}

// issueFrequencyAlerts reads the frequency alert policy, or replaces it from
// a JSON file ({"rules": [...]}) at the current revision (r126: the policy
// had an API but no CLI).
func issueFrequencyAlerts(ctx context.Context, c *api.Client, app, rulesFile string) int {
	policy, err := c.GetIssueFrequencyAlertPolicy(ctx, app)
	if err != nil {
		return printErr("Could not read frequency alerts", err)
	}
	if rulesFile != "" {
		var raw []byte
		if rulesFile == "-" {
			raw, err = io.ReadAll(os.Stdin)
		} else {
			raw, err = os.ReadFile(rulesFile)
		}
		if err != nil {
			return printErr("Could not read frequency-alerts file", err)
		}
		var in api.UpdateIssueFrequencyAlertPolicyRequest
		if err := json.Unmarshal(raw, &in); err != nil {
			return printErr("Invalid frequency-alerts JSON", err)
		}
		if in.ExpectedRevision == nil {
			in.ExpectedRevision = &policy.Revision
		}
		if policy, err = c.SetIssueFrequencyAlertPolicy(ctx, app, in); err != nil {
			return printErr("Could not save frequency alerts", err)
		}
	}
	if jsonOutput {
		return jsonOut(writeJSON(policy))
	}
	if len(policy.Rules) == 0 {
		PrintOK(osStdout, "No frequency alerts (revision %d).", policy.Revision)
		return 0
	}
	w := tabwriter.NewWriter(osStdout, 0, 4, 2, ' ', 0)
	_, _ = fmt.Fprintln(w, "KEY\tENABLED\tENVIRONMENT\tEVENTS\tWINDOW\tCOOLDOWN")
	for _, r := range policy.Rules {
		_, _ = fmt.Fprintf(w, "%s\t%t\t%s\t%d\t%s\t%s\n", r.Key, r.Enabled, r.Environment, r.MinimumEvents,
			time.Duration(r.WindowSeconds)*time.Second, time.Duration(r.CooldownSeconds)*time.Second)
	}
	if err := w.Flush(); err != nil {
		return printErr("Could not write frequency alerts", err)
	}
	_, _ = fmt.Fprintf(osStdout, "Revision %d\n", policy.Revision)
	return 0
}
