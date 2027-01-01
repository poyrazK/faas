package main

// Limits on what a web sandbox session sends to the internet, and when the
// account hears of refused connections (ADR-20270101090000).

import (
	"context"
	"flag"
	"fmt"
	"os"
	"strconv"
	"strings"

	"github.com/onebox-faas/faas/pkg/api"
)

const (
	sandboxNetworkAlertsUsage = "usage: gregale sandbox network alerts <get|set --refusals N|disable>"
	sandboxUploadLimitShort   = "the most a session may send to the internet, such as 500MB or 2GB; past it the session runs on without internet access"
)

// sandboxUploadLimitFlag reads an --upload-limit value, such as 500MB or 2GB,
// as MiB.
func sandboxUploadLimitFlag(v string) (int, error) {
	digits, unit := strings.ToUpper(strings.TrimSpace(v)), 1
	switch {
	case strings.HasSuffix(digits, "GB"):
		digits, unit = strings.TrimSuffix(digits, "GB"), 1024
	case strings.HasSuffix(digits, "MB"):
		digits = strings.TrimSuffix(digits, "MB")
	default:
		return 0, fmt.Errorf("--upload-limit needs a size such as 500MB or 2GB")
	}
	n, err := strconv.Atoi(strings.TrimSpace(digits))
	if err != nil || n <= 0 || n > api.SandboxUploadLimitMBMax/unit {
		return 0, fmt.Errorf("--upload-limit needs a whole size from 1MB to %dGB, such as 500MB or 2GB", api.SandboxUploadLimitMBMax/1024)
	}
	return n * unit, nil
}

// sandboxUploadText is what a session sent and its limit, or "" when neither
// is known.
func sandboxUploadText(n api.SandboxNetwork) string {
	if n.Upload == nil && n.UploadLimitMB == 0 {
		return ""
	}
	sent := "0 MiB"
	if n.Upload != nil && n.Upload.SentBytes > 0 {
		sent = sandboxSessionBytes(n.Upload.SentBytes)
	}
	if n.UploadLimitMB == 0 {
		return sent + " sent"
	}
	text := sent + " of " + sandboxUploadLimitText(n.UploadLimitMB) + " sent"
	if n.Upload != nil && n.Upload.LimitReachedAt != nil {
		text += "; limit reached, internet access is cut"
	}
	return text
}

func sandboxUploadLimitText(mb int) string { return sandboxSessionBytes(int64(mb) << 20) }

func cmdSandboxNetworkAlerts(args []string) int {
	usage := func() int {
		PrintUsage(os.Stderr, sandboxNetworkAlertsUsage, "sandbox-network-alerts")
		return 1
	}
	if len(args) == 0 {
		return usage()
	}
	var refusals *int
	switch args[0] {
	case subGet:
	case "disable":
		refusals = new(int)
	case "set":
		fs := newFlagSet("sandbox network alerts set", flag.ContinueOnError)
		n := fs.Int("refusals", 0, "refused connections of one session within 10 minutes that send the event")
		if err := fs.Parse(args[1:]); err != nil {
			return 1
		}
		if fs.NArg() != 0 {
			return usage()
		}
		if *n < 1 || *n > api.SandboxRefusalAlertMax {
			printCommandValidation(os.Stderr, "--refusals must be from 1 to %d; `gregale sandbox network alerts disable` turns the event off\n", api.SandboxRefusalAlertMax)
			return 1
		}
		refusals, args = n, args[:1]
	default:
		return usage()
	}
	if len(args) != 1 {
		return usage()
	}
	return sandboxNetworkAlerts(refusals)
}

// sandboxNetworkAlerts reads the setting, or first saves refusals.
func sandboxNetworkAlerts(refusals *int) int {
	client, err := authedClient()
	if err != nil {
		return printErr("Not logged in", err)
	}
	var a api.SandboxNetworkAlerts
	if refusals == nil {
		a, err = client.SandboxNetworkAlerts(context.Background())
	} else {
		a, err = client.PutSandboxNetworkAlerts(context.Background(), api.SandboxNetworkAlerts{Refusals: *refusals})
	}
	if err != nil {
		return printErr("Could not read or change the sandbox network alerts", err)
	}
	if jsonOutput {
		return jsonOut(writeJSON(a))
	}
	if a.Refusals == 0 {
		_, _ = fmt.Fprintln(osStdout, "sandbox.connections_refused is off. Turn it on with: gregale sandbox network alerts set --refusals 20")
		return 0
	}
	_, _ = fmt.Fprintf(osStdout, "sandbox.connections_refused is sent when a session is refused %d connections within %d minutes, at most once an hour for each session\n",
		a.Refusals, api.SandboxRefusalAlertWindowSec/60)
	return 0
}
